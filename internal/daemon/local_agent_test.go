package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/localapi"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

func newTestLocalAgentDaemon(t *testing.T, cfg *config.Config) *Daemon {
	t.Helper()
	if cfg == nil {
		tmp := t.TempDir()
		t.Setenv("HOME", tmp)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
		cfg = &config.Config{
			DeviceID:   "TEST-DEV",
			DeviceName: "TestHost",
		}
	}
	d := New(cfg, nil)
	serveCtx, cancel := context.WithCancel(context.Background())
	d.setServeCtx(serveCtx)
	d.localAgentPollInterval = 10 * time.Millisecond
	d.localAgentSettleDelay = -1
	d.sessionRunner = func(ctx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
		<-ctx.Done()
		return ctx.Err()
	}
	t.Cleanup(func() {
		cancel()
		d.Close()
	})
	return d
}

func TestRunLocalAgentTaskRecoversAfterEmptyStreamEnd(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)

	d.streamQueryFn = func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		_ = onChunk(proto.ChatStreamChunk{ConversationID: "c_sub_recover", StatusText: "running command"})
		return &proto.ChatStreamChunk{ConversationID: "c_sub_recover", StatusText: "running command"}, nil
	}

	var polls atomic.Int32
	d.listTurnsFn = func(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
		if polls.Add(1) < 2 {
			return &proto.ListConversationTurnsResult{
				Turns: []proto.ConversationTurn{{RequestID: "req_1", StatusText: "still working"}},
			}, nil
		}
		return &proto.ListConversationTurnsResult{
			Turns: []proto.ConversationTurn{{
				RequestID:         "req_1",
				ResponseID:        "resp_1",
				ModelText:         "recovered result",
				CompletenessState: proto.CompletenessComplete,
			}},
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	res, err := d.runLocalAgentTask(ctx, tools.LocalAgentRequest{
		ParentSessionID: "c_parent",
		Prompt:          "run long command",
		Title:           "Worker",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ConversationID != "c_sub_recover" || res.Text != "recovered result" || res.TimedOut || res.StillRunning {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestRunLocalAgentTaskRecoversAfterPartialChunkWithZeroFinalState(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	d.streamQueryFn = func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		_ = onChunk(proto.ChatStreamChunk{ConversationID: "c_sub_partial", Text: "I am starting.", CompletenessState: proto.CompletenessPartial})
		_ = onChunk(proto.ChatStreamChunk{ConversationID: "c_sub_partial", Text: "I am starting. Still working."})
		return &proto.ChatStreamChunk{ConversationID: "c_sub_partial", Text: "I am starting. Still working."}, nil
	}
	var polls atomic.Int32
	d.listTurnsFn = func(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
		polls.Add(1)
		return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{{CompletenessState: proto.CompletenessComplete, ModelText: "final recovered answer"}}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	res, err := d.runLocalAgentTask(ctx, tools.LocalAgentRequest{ParentSessionID: "c_parent", Prompt: "start"})
	if err != nil || polls.Load() == 0 || res.Text != "final recovered answer" || res.TimedOut || res.StillRunning {
		t.Fatalf("unexpected result: %+v, err=%v, polls=%d", res, err, polls.Load())
	}
}

func TestRecoverLocalAgentTurnFailsFastOnPermanentError(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	d.executor.MarkDelegatedSession("c_sub_permanent")
	var polls atomic.Int32
	d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
		polls.Add(1)
		return nil, fmt.Errorf("gRPC 오류 (status=5, msg=conversation not found)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	res, err := d.runLocalAgentTask(ctx, tools.LocalAgentRequest{ConversationID: "c_sub_permanent"})
	if err == nil || polls.Load() != 1 || res.StillRunning {
		t.Fatalf("expected fast permanent failure, got result=%+v err=%v polls=%d", res, err, polls.Load())
	}
}

func TestRecoverLocalAgentTurnRetriesTransientError(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	d.executor.MarkDelegatedSession("c_sub_transient")
	var polls atomic.Int32
	d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
		if polls.Add(1) == 1 {
			return nil, fmt.Errorf("gRPC 오류 (status=14, msg=unavailable)")
		}
		return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{{CompletenessState: proto.CompletenessComplete, ModelText: "recovered after blip"}}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	res, err := d.runLocalAgentTask(ctx, tools.LocalAgentRequest{ConversationID: "c_sub_transient"})
	if err != nil || polls.Load() != 2 || res.Text != "recovered after blip" {
		t.Fatalf("unexpected result: %+v, err=%v, polls=%d", res, err, polls.Load())
	}
}

func TestRunLocalAgentTaskEmptyStreamEndTimesOutAsStillRunning(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)

	d.streamQueryFn = func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		_ = onChunk(proto.ChatStreamChunk{ConversationID: "c_sub_slow", StatusText: "running shell"})
		return &proto.ChatStreamChunk{ConversationID: "c_sub_slow"}, nil
	}
	d.listTurnsFn = func(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
		return &proto.ListConversationTurnsResult{
			Turns: []proto.ConversationTurn{{RequestID: "req_1", StatusText: "still running"}},
		}, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	res, err := d.runLocalAgentTask(ctx, tools.LocalAgentRequest{
		ParentSessionID: "c_parent",
		Prompt:          "sleep 55",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.ConversationID != "c_sub_slow" || !res.TimedOut || !res.StillRunning {
		t.Fatalf("expected timed_out and still_running, got %+v", res)
	}

	streamCalled := false
	d.streamQueryFn = func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		streamCalled = true
		return nil, nil
	}
	d.listTurnsFn = func(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
		return &proto.ListConversationTurnsResult{
			Turns: []proto.ConversationTurn{{
				RequestID:         "req_1",
				ResponseID:        "resp_1",
				ModelText:         "done after timeout",
				CompletenessState: proto.CompletenessComplete,
			}},
		}, nil
	}

	collectCtx, collectCancel := context.WithTimeout(context.Background(), time.Second)
	defer collectCancel()
	collected, err := d.runLocalAgentTask(collectCtx, tools.LocalAgentRequest{
		ParentSessionID: "c_parent",
		ConversationID:  "c_sub_slow",
	})
	if err != nil {
		t.Fatalf("collect error: %v", err)
	}
	if streamCalled {
		t.Fatal("collect-only call must not start a new StreamQuery")
	}
	if collected.Text != "done after timeout" || collected.TimedOut || collected.StillRunning {
		t.Fatalf("unexpected collected result: %+v", collected)
	}
}

func TestRunLocalAgentTaskFollowUpSetsParentTurnIDs(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	d.executor.MarkDelegatedSession("c_sub_followup")

	d.listTurnsFn = func(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
		if conversationID != "c_sub_followup" || pageSize != 1 {
			t.Fatalf("unexpected ListConversationTurns args: id=%q pageSize=%d", conversationID, pageSize)
		}
		return &proto.ListConversationTurnsResult{
			Turns: []proto.ConversationTurn{{
				RequestID:  "req_prev",
				ResponseID: "resp_prev",
			}},
		}, nil
	}

	var gotParams proto.ChatQueryParams
	d.streamQueryFn = func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		gotParams = params
		return &proto.ChatStreamChunk{
			ConversationID:    "c_sub_followup",
			Text:              "second turn answer",
			CompletenessState: proto.CompletenessComplete,
		}, nil
	}

	res, err := d.runLocalAgentTask(context.Background(), tools.LocalAgentRequest{
		ParentSessionID: "c_parent",
		ConversationID:  "c_sub_followup",
		Prompt:          "follow up",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotParams.ParentRequestID != "req_prev" || gotParams.ParentResponseID != "resp_prev" {
		t.Fatalf("expected parent IDs req_prev/resp_prev, got %q/%q", gotParams.ParentRequestID, gotParams.ParentResponseID)
	}
	if res.Text != "second turn answer" {
		t.Fatalf("unexpected response: %+v", res)
	}
}

func TestRunLocalAgentTaskRejectsUnknownConversationIDWithoutMutatingState(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)

	recorded := false
	d.setSubagentRecorder(func(parentConvID, childConvID, title string) {
		recorded = true
	})
	streamCalled := false
	d.streamQueryFn = func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		streamCalled = true
		return &proto.ChatStreamChunk{ConversationID: params.ConversationID, Text: "ok"}, nil
	}

	_, err := d.runLocalAgentTask(context.Background(), tools.LocalAgentRequest{
		ParentSessionID: "c_parent",
		ConversationID:  "c_ordinary_chat",
		Prompt:          "hijack",
	})
	if err == nil || !strings.Contains(err.Error(), "not a known delegated subagent") {
		t.Fatalf("expected unknown conversation_id error, got: %v", err)
	}
	if streamCalled {
		t.Fatal("StreamQuery must not be called for unknown conversation_id")
	}
	if recorded {
		t.Fatal("ordinary chat must not be recorded as a subagent")
	}
	if d.executor.IsDelegatedSession("c_ordinary_chat") {
		t.Fatal("ordinary chat must not be marked as a delegated session")
	}
}

func TestRunLocalAgentTaskAcceptsPersistedSubagentAfterRestart(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	cfg := &config.Config{
		DeviceID:   "TEST-DEV",
		DeviceName: "TestHost",
	}

	srv1 := localapi.NewServer(cfg, nil, "")
	srv1.RecordSubagent("c_parent", "c_persisted_sub", "Saved Worker")

	srv2 := localapi.NewServer(cfg, nil, "")
	d := newTestLocalAgentDaemon(t, cfg)
	d.setSubagentRecorder(srv2.RecordSubagent)
	d.setSubagentChecker(srv2.IsSubagentConversation)

	d.listTurnsFn = func(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
		return &proto.ListConversationTurnsResult{
			Turns: []proto.ConversationTurn{{RequestID: "req_saved", ResponseID: "resp_saved"}},
		}, nil
	}
	d.streamQueryFn = func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		return &proto.ChatStreamChunk{
			ConversationID:    params.ConversationID,
			Text:              "resumed after restart",
			CompletenessState: proto.CompletenessComplete,
		}, nil
	}

	res, err := d.runLocalAgentTask(context.Background(), tools.LocalAgentRequest{
		ParentSessionID: "c_parent",
		ConversationID:  "c_persisted_sub",
		Prompt:          "continue",
	})
	if err != nil {
		t.Fatalf("expected persisted subagent to be accepted after restart, got: %v", err)
	}
	if res.Text != "resumed after restart" {
		t.Fatalf("unexpected response: %+v", res)
	}
	if srv2.IsSubagentConversation("c_ordinary_chat") {
		t.Fatal("ordinary chat must not exist in subagents store")
	}
}
