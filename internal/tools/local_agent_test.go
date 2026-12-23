package tools

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/mcp"
)

func newLocalAgentTestExecutor(t *testing.T) *Executor {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))
	cfg := &config.Config{
		DeviceID:   "TEST-LOCAL-AGENT",
		DeviceName: "TestHost",
	}
	mcpReg := mcp.NewRegistry(cfg)
	t.Cleanup(mcpReg.Close)
	ex := NewExecutor(cfg, nil, nil, mcpReg)
	t.Cleanup(ex.Close)
	return ex
}

func hasMCPServer(res map[string]any, serverID string) bool {
	servers, _ := res["mcp_servers"].([]map[string]any)
	for _, s := range servers {
		if id, _ := s["server_id"].(string); id == serverID {
			return true
		}
	}
	return false
}

func hasSkillEntry(res map[string]any, name string) bool {
	skills, _ := res["skills"].([]map[string]any)
	for _, s := range skills {
		if n, _ := s["name"].(string); n == name {
			return true
		}
	}
	return false
}

func TestLocalAgentListMCPOnlyWhenRunnerSet(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)

	res := ex.ExecuteCall(context.Background(), CallRequest{Name: "list_mcp"}, true)
	if hasMCPServer(res.Response, localAgentServerID) {
		t.Fatal("expected local_agent not to be listed without runner")
	}

	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		return LocalAgentResult{ConversationID: "c_1", Text: "ok"}, nil
	})
	res = ex.ExecuteCall(context.Background(), CallRequest{Name: "list_mcp"}, true)
	if !hasMCPServer(res.Response, localAgentServerID) {
		t.Fatal("expected local_agent to be listed when runner is set")
	}
}

func TestLocalAgentSkillsWhenRunnerSet(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)

	if len(ex.CollectSkillDeclarations()) != 0 {
		t.Fatal("expected no builtin local-subagents declaration without runner")
	}
	listRes, err := ex.toolListSkills()
	if err != nil {
		t.Fatalf("toolListSkills error: %v", err)
	}
	if hasSkillEntry(listRes, localAgentSkillName) {
		t.Fatal("expected local-subagents not to be listed without runner")
	}
	if _, err := ex.toolReadSkill(map[string]any{"name": localAgentSkillName}); err == nil {
		t.Fatal("expected ReadSkill to fail without runner")
	}

	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		return LocalAgentResult{}, nil
	})

	decls := ex.CollectSkillDeclarations()
	foundDecl := false
	for _, d := range decls {
		if d.Name == localAgentSkillName && d.SkillNamespace == "builtin" {
			foundDecl = true
			if len(d.Description) == 0 || len(d.Description) >= maxSkillDescBytes {
				t.Fatalf("unexpected description length: %d", len(d.Description))
			}
		}
	}
	if !foundDecl {
		t.Fatal("expected local-subagents skill declaration when runner is set")
	}

	listRes, err = ex.toolListSkills()
	if err != nil {
		t.Fatalf("toolListSkills error: %v", err)
	}
	if !hasSkillEntry(listRes, localAgentSkillName) {
		t.Fatal("expected local-subagents in list_skills when runner is set")
	}

	readRes, err := ex.toolReadSkill(map[string]any{"name": localAgentSkillName})
	if err != nil {
		t.Fatalf("toolReadSkill error: %v", err)
	}
	content, _ := readRes["content"].(string)
	if !strings.Contains(content, localAgentDelegateTool) || !strings.Contains(content, localAgentServerID) {
		t.Fatalf("unexpected skill content: %q", content)
	}
}

func TestLocalAgentExecuteCallRoutesToRunner(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)
	var got LocalAgentRequest
	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		got = req
		return LocalAgentResult{
			ConversationID: "c_child_1",
			Text:           "done",
		}, nil
	})

	res := ex.ExecuteCall(context.Background(), CallRequest{
		ID:        "call_1",
		Name:      "client:execute_mcp",
		SessionID: "c_parent",
		Args: map[string]any{
			"ServerName": localAgentServerID,
			"ToolName":   localAgentDelegateTool,
			"Arguments": map[string]any{
				"prompt":          "inspect repo",
				"title":           "Repo Inspector",
				"conversation_id": "c_prev",
			},
		},
	}, true)

	if errText, ok := res.Response["error"]; ok {
		t.Fatalf("unexpected error: %v", errText)
	}
	if got.ParentSessionID != "c_parent" || got.Prompt != "inspect repo" || got.Title != "Repo Inspector" || got.ConversationID != "c_prev" {
		t.Fatalf("unexpected runner request: %+v", got)
	}
	if res.Response["conversation_id"] != "c_child_1" || res.Response["response"] != "done" || res.Response["title"] != "Repo Inspector" {
		t.Fatalf("unexpected response: %+v", res.Response)
	}
}

func TestLocalAgentRecursionGuard(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)
	called := false
	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		called = true
		return LocalAgentResult{}, nil
	})
	ex.MarkDelegatedSession("c_worker")

	res := ex.ExecuteCall(context.Background(), CallRequest{
		Name:      "client:execute_mcp",
		SessionID: "c_worker",
		Args: map[string]any{
			"ServerName": localAgentServerID,
			"ToolName":   localAgentDelegateTool,
			"Arguments":  map[string]any{"prompt": "nested"},
		},
	}, true)

	if called {
		t.Fatal("runner must not be called for delegated session")
	}
	errText, _ := res.Response["error"].(string)
	if !strings.Contains(errText, "nested local_agent") {
		t.Fatalf("unexpected recursion guard error: %q", errText)
	}
}

func TestLocalAgentEmptyPromptRejected(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)
	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		return LocalAgentResult{}, nil
	})

	res := ex.ExecuteCall(context.Background(), CallRequest{
		Name:      "client:execute_mcp",
		SessionID: "c_parent",
		Args: map[string]any{
			"ServerName": localAgentServerID,
			"ToolName":   localAgentDelegateTool,
			"Arguments":  map[string]any{"prompt": "   "},
		},
	}, true)

	if _, ok := res.Response["error"]; !ok {
		t.Fatalf("expected error for empty prompt, got: %+v", res.Response)
	}
}

func TestLocalAgentDisplayToolName(t *testing.T) {
	got := DisplayToolName("client:execute_mcp", map[string]any{
		"ServerName": localAgentServerID,
		"ToolName":   localAgentDelegateTool,
	})
	if got != localAgentDelegateTool {
		t.Fatalf("got %q want %q", got, localAgentDelegateTool)
	}
}

func TestLocalAgentDefaultTimeoutWithinRPCBudget(t *testing.T) {
	// The server ends the parent reply after 30 seconds of silence.
	if defaultLocalAgentTimeout <= 0 || defaultLocalAgentTimeout >= 30*time.Second {
		t.Fatalf("defaultLocalAgentTimeout=%v must stay under the server's 30s silence limit", defaultLocalAgentTimeout)
	}
	ex := newLocalAgentTestExecutor(t)
	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		return LocalAgentResult{
			ConversationID: "c_slow",
			Text:           "partial",
			StatusText:     "still running",
			TimedOut:       true,
		}, nil
	})
	res := ex.ExecuteCall(context.Background(), CallRequest{
		Name:      "client:execute_mcp",
		SessionID: "c_parent",
		Args: map[string]any{
			"ServerName": localAgentServerID,
			"ToolName":   localAgentDelegateTool,
			"Arguments":  map[string]any{"prompt": "long task"},
		},
	}, true)
	if res.Response["timed_out"] != true {
		t.Fatalf("expected timed_out=true, got %+v", res.Response)
	}
	if res.Response["conversation_id"] != "c_slow" || res.Response["status"] != "still running" {
		t.Fatalf("unexpected timed_out response: %+v", res.Response)
	}
}

func TestLocalAgentConcurrentZeroValueExecutorRaceFree(t *testing.T) {
	ex := &Executor{}
	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		return LocalAgentResult{ConversationID: "c_ok", Text: "ok"}, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := ex.runLocalAgent(context.Background(), "c_parent", map[string]any{"prompt": "ping"})
			if err != nil {
				t.Errorf("runLocalAgent error: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestLocalAgentStillRunningAndCollectOnly(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)
	var got LocalAgentRequest
	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		got = req
		if req.Prompt == "" && req.ConversationID == "c_slow" {
			return LocalAgentResult{
				ConversationID: "c_slow",
				Text:           "final collected output",
			}, nil
		}
		return LocalAgentResult{
			ConversationID: "c_slow",
			StatusText:     "running command",
			TimedOut:       true,
			StillRunning:   true,
		}, nil
	})

	first := ex.ExecuteCall(context.Background(), CallRequest{
		Name:      "client:execute_mcp",
		SessionID: "c_parent",
		Args: map[string]any{
			"ServerName": localAgentServerID,
			"ToolName":   localAgentDelegateTool,
			"Arguments":  map[string]any{"prompt": "run slow job"},
		},
	}, true)
	if first.Response["still_running"] != true || first.Response["timed_out"] != true {
		t.Fatalf("expected still_running=true and timed_out=true, got %+v", first.Response)
	}

	collect := ex.ExecuteCall(context.Background(), CallRequest{
		Name:      "client:execute_mcp",
		SessionID: "c_parent",
		Args: map[string]any{
			"ServerName": localAgentServerID,
			"ToolName":   localAgentDelegateTool,
			"Arguments":  map[string]any{"conversation_id": "c_slow"},
		},
	}, true)
	if got.ConversationID != "c_slow" || got.Prompt != "" {
		t.Fatalf("expected collect-only request, got %+v", got)
	}
	if collect.Response["response"] != "final collected output" {
		t.Fatalf("unexpected collect response: %+v", collect.Response)
	}
}

func TestLocalAgentPersistedDelegatedSessionChecker(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)
	ex.SetDelegatedSessionChecker(func(id string) bool {
		return id == "c_persisted_worker"
	})
	if !ex.IsDelegatedSession("c_persisted_worker") {
		t.Fatal("expected persisted worker to be recognized as delegated session")
	}
	if ex.IsDelegatedSession("c_ordinary_chat") {
		t.Fatal("expected ordinary chat not to be recognized as delegated session")
	}
}

func TestLocalAgentQuestionTellsTheParentHowToAnswer(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)
	ex.SetLocalAgentRunner(func(context.Context, LocalAgentRequest) (LocalAgentResult, error) {
		return LocalAgentResult{ConversationID: "c_ask", Text: "Which folder?", StatusText: "Asking", AwaitingInput: true}, nil
	})
	res, err := ex.runLocalAgent(context.Background(), "c_parent", map[string]any{"prompt": "job"})
	status, _ := res["status"].(string)
	if err != nil || res["awaiting_input"] != true || res["response"] != "Which folder?" || !strings.Contains(status, "conversation_id") {
		t.Fatalf("the question and how to answer it must reach the parent: %+v err=%v", res, err)
	}
}

func TestLocalAgentBusyResultMapsToBusyResponse(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)
	var calls int
	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		calls++
		if req.Prompt == "" {
			return LocalAgentResult{ConversationID: req.ConversationID, Text: "collected"}, nil
		}
		if req.Title == "WithStatus" {
			return LocalAgentResult{Busy: true, StatusText: "custom busy"}, nil
		}
		return LocalAgentResult{Busy: true}, nil
	})

	res, err := ex.runLocalAgent(context.Background(), "c_parent", map[string]any{"prompt": "one more", "title": "Fifth"})
	if err != nil {
		t.Fatalf("busy must not be an error: %v", err)
	}
	if res["busy"] != true || res["title"] != "Fifth" || res["status"] != "All local workers are busy and nothing was started. Call delegate_task again with the same prompt." || calls != 1 {
		t.Fatalf("unexpected busy response: %+v (calls=%d)", res, calls)
	}

	res, err = ex.runLocalAgent(context.Background(), "c_parent", map[string]any{"prompt": "again", "title": "WithStatus"})
	if err != nil || res["busy"] != true || res["status"] != "custom busy" {
		t.Fatalf("unexpected busy response with status: %+v, err=%v", res, err)
	}

	res, err = ex.runLocalAgent(context.Background(), "c_parent", map[string]any{"conversation_id": "c_slow"})
	if err != nil || res["response"] != "collected" || calls != 3 {
		t.Fatalf("collect-only call must reach the runner: %+v, err=%v, calls=%d", res, err, calls)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ex.runLocalAgent(ctx, "c_parent", map[string]any{"prompt": "cancelled"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call must return context.Canceled, got %v", err)
	}
	if calls != 3 {
		t.Fatalf("cancelled call must not start a worker: calls=%d", calls)
	}
}

func TestLocalAgentRequestedAtAndTimeoutPassedToRunner(t *testing.T) {
	ex := newLocalAgentTestExecutor(t)
	ex.localAgentTimeout = 2 * time.Second
	before := time.Now()
	var got LocalAgentRequest
	var deadline time.Time
	ex.SetLocalAgentRunner(func(ctx context.Context, req LocalAgentRequest) (LocalAgentResult, error) {
		got = req
		deadline, _ = ctx.Deadline()
		return LocalAgentResult{ConversationID: "c_child", Text: "ok"}, nil
	})
	if _, err := ex.runLocalAgent(context.Background(), "c_parent", map[string]any{"prompt": "do work"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.RequestedAt.IsZero() || got.RequestedAt.Before(before) || got.RequestedAt.After(time.Now()) {
		t.Fatalf("RequestedAt=%v must be captured when the call starts", got.RequestedAt)
	}
	if deadline.IsZero() {
		t.Fatal("runner context must have a deadline")
	}
	if remaining := time.Until(deadline); remaining <= 0 || remaining > ex.localAgentTimeout {
		t.Fatalf("runner deadline remaining=%v, want within %v", remaining, ex.localAgentTimeout)
	}
}
