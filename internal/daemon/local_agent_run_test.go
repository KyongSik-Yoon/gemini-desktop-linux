package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

// fakeWorkers는 도우미 대화를 만들어 주는 가짜 서버다. 시킨 말이 그대로 대화 이름이 된다.
type fakeWorkers struct {
	mu       sync.Mutex
	finish   map[string]chan struct{} // 닫으면 그 도우미가 답을 마친다
	hold     map[string]chan struct{} // 있으면 닫을 때까지 대화 번호를 주지 않는다
	streams  int
	polls    int
	aborted  []string
	abortErr error
}

func newFakeWorkers(d *Daemon) *fakeWorkers {
	f := &fakeWorkers{finish: map[string]chan struct{}{}, hold: map[string]chan struct{}{}}
	d.streamQueryFn = f.stream
	d.abortTurnFn = f.abort
	d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.polls++
		return nil, errors.New("이 시험에서는 대화를 다시 읽으면 안 됨")
	}
	return f
}

func (f *fakeWorkers) finishCh(name string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finish[name] == nil {
		f.finish[name] = make(chan struct{})
	}
	return f.finish[name]
}

func (f *fakeWorkers) stream(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
	name := params.Text
	done := f.finishCh(name)
	f.mu.Lock()
	f.streams++
	hold := f.hold[name]
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	chunk := proto.ChatStreamChunk{ConversationID: "c_" + name, RequestID: "r_" + name, StatusText: "working"}
	_ = onChunk(chunk)
	select {
	case <-done:
		chunk.Text, chunk.CompletenessState = "answer of "+name, proto.CompletenessComplete
		return &chunk, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f *fakeWorkers) abort(_ context.Context, conversationID, requestID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborted = append(f.aborted, conversationID+"/"+requestID)
	return f.abortErr
}

func (f *fakeWorkers) abortedList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.aborted)
	slices.Sort(out)
	return out
}

func (f *fakeWorkers) streamCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streams
}

func delegate(d *Daemon, wait time.Duration, req tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
	if req.ParentSessionID == "" {
		req.ParentSessionID = "c_parent"
	}
	if req.RequestedAt.IsZero() {
		req.RequestedAt = time.Now()
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	return d.runLocalAgentTask(ctx, req)
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("기다렸지만 오지 않음: %s", what)
}

func (d *Daemon) runningLocalAgents() int {
	d.localAgentMu.Lock()
	defer d.localAgentMu.Unlock()
	return len(d.localAgents)
}

func TestLocalAgentKeepsWorkingAfterTheCallReturns(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	f := newFakeWorkers(d)

	res, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "slow"})
	if err != nil || !res.StillRunning || res.ConversationID != "c_slow" || res.StatusText != "working" {
		t.Fatalf("아직 도는 중이라고 답해야 함: %+v, err=%v", res, err)
	}
	if _, err := delegate(d, time.Second, tools.LocalAgentRequest{ConversationID: "c_slow", Prompt: "another task"}); err == nil || !strings.Contains(err.Error(), "still busy") {
		t.Fatalf("일하는 도우미에게 다른 일을 겹쳐 시키면 안 됨: %v", err)
	}
	time.AfterFunc(30*time.Millisecond, func() { close(f.finishCh("slow")) })
	res, err = delegate(d, 3*time.Second, tools.LocalAgentRequest{ConversationID: "c_slow"})
	if err != nil || res.Text != "answer of slow" || res.StillRunning {
		t.Fatalf("하던 일의 답을 받아야 함: %+v, err=%v", res, err)
	}
	if f.streams != 1 || f.polls != 0 || d.runningLocalAgents() != 0 {
		t.Fatalf("같은 일을 함께 기다려야 함: streams=%d polls=%d running=%d", f.streams, f.polls, d.runningLocalAgents())
	}
}

func TestLocalAgentBrokenStream(t *testing.T) {
	broken := fmt.Errorf("ProcessQuery 프레임 수신 오류: %w", io.ErrUnexpectedEOF)
	for _, tc := range []struct {
		name     string
		accepted bool
	}{{"일을 받은 뒤에 끊김", true}, {"일을 받기 전에 끊김", false}} {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestLocalAgentDaemon(t, nil)
			d.streamQueryFn = func(_ context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
				if tc.accepted {
					_ = onChunk(proto.ChatStreamChunk{ConversationID: "c_new", RequestID: "r_new"})
				}
				return nil, broken
			}
			// 방금 만든 대화는 처음 몇 번은 "없음"으로 답한다.
			polls := 0
			d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
				if polls++; polls < 3 {
					return nil, errors.New("gRPC 오류 (status=5, msg=conversation not found)")
				}
				return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{{
					RequestID: "r_new", ModelText: "finished", CompletenessState: proto.CompletenessComplete,
				}}}, nil
			}
			res, err := delegate(d, 3*time.Second, tools.LocalAgentRequest{Prompt: "work"})
			if tc.accepted && (err != nil || res.Text != "finished" || polls != 3) {
				t.Fatalf("끊겨도 결과를 찾아와야 함: %+v, err=%v, polls=%d", res, err, polls)
			}
			if !tc.accepted && (!errors.Is(err, io.ErrUnexpectedEOF) || polls != 0) {
				t.Fatalf("시작도 못 한 일은 바로 실패해야 함: %+v, err=%v, polls=%d", res, err, polls)
			}
		})
	}
	t.Run("빈 대화 번호와 함께 끊김", func(t *testing.T) {
		d := newTestLocalAgentDaemon(t, nil)
		d.streamQueryFn = func(_ context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			_ = onChunk(proto.ChatStreamChunk{RequestID: "r_new"})
			return nil, broken
		}
		polls := 0
		d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
			polls++
			return &proto.ListConversationTurnsResult{}, nil
		}
		res, err := delegate(d, 3*time.Second, tools.LocalAgentRequest{Prompt: "work"})
		if !errors.Is(err, io.ErrUnexpectedEOF) || polls != 0 {
			t.Fatalf("빈 대화 번호로는 결과를 찾아가지 않아야 함: %+v, err=%v, polls=%d", res, err, polls)
		}
	})
}

func TestLocalAgentBusyWhenAllWorkersAreTaken(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	f := newFakeWorkers(d)
	for _, name := range []string{"w1", "w2", "w3", "w4"} {
		res, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: name})
		if err != nil || !res.StillRunning {
			t.Fatalf("%s 시작 실패: %+v, err=%v", name, res, err)
		}
	}
	waitUntil(t, "4개 스트림 시작", func() bool { return f.streamCount() == 4 })
	waitUntil(t, "4개 실행", func() bool { return d.runningLocalAgents() == 4 })
	waitUntil(t, "c_w1 인식", func() bool { return d.isKnownSubagent("c_w1") })

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	res, err := d.runLocalAgentTask(ctx, tools.LocalAgentRequest{ParentSessionID: "c_parent", Prompt: "w5"})
	if err != nil || !res.Busy || res.StatusText != "All local workers are busy and nothing was started. Call delegate_task again with the same prompt." {
		t.Fatalf("자리가 없으면 busy여야 함: %+v, err=%v", res, err)
	}
	if got := f.streamCount(); got != 4 {
		t.Fatalf("busy 응답은 새 스트림을 시작하지 않아야 함: streams=%d", got)
	}

	callCtx, callCancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer callCancel()
	callRes := d.executor.ExecuteCall(callCtx, tools.CallRequest{
		Name:      "client:execute_mcp",
		SessionID: "c_parent",
		Args: map[string]any{
			"ServerName": "local_agent",
			"ToolName":   "delegate_task",
			"Arguments":  map[string]any{"prompt": "w6", "title": "Sixth"},
		},
	}, true)
	if callRes.Response["busy"] != true || callRes.Response["title"] != "Sixth" || callRes.Response["status"] != "All local workers are busy and nothing was started. Call delegate_task again with the same prompt." {
		t.Fatalf("ExecuteCall busy 응답이 다름: %+v", callRes.Response)
	}
	if got := f.streamCount(); got != 4 {
		t.Fatalf("busy ExecuteCall도 새 스트림을 시작하지 않아야 함: streams=%d", got)
	}

	collect, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{ConversationID: "c_w1"})
	if err != nil || collect.Busy || !collect.StillRunning {
		t.Fatalf("결과만 찾는 호출은 자리가 없어도 되어야 함: %+v, err=%v", collect, err)
	}
	if got := f.streamCount(); got != 4 {
		t.Fatalf("결과만 찾는 호출은 새 스트림을 시작하지 않아야 함: streams=%d", got)
	}

	close(f.finishCh("w1"))
	waitUntil(t, "w1 종료", func() bool { return d.runningLocalAgents() == 3 })
	res, err = delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "w5"})
	if err != nil || res.Busy || !res.StillRunning {
		t.Fatalf("자리가 나면 새 일을 시작해야 함: %+v, err=%v", res, err)
	}
	waitUntil(t, "w5 스트림 시작", func() bool { return f.streamCount() == 5 })
}

func TestLocalAgentWaiterFailsWhenStopRunsBeforeSlotFrees(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	f := newFakeWorkers(d)
	for _, name := range []string{"o1", "o2", "o3", "o4"} {
		res, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{ParentSessionID: "c_other", Prompt: name})
		if err != nil || !res.StillRunning {
			t.Fatalf("%s 시작 실패: %+v, err=%v", name, res, err)
		}
	}
	waitUntil(t, "4개 스트림 시작", func() bool { return f.streamCount() == 4 })
	waitUntil(t, "4개 실행", func() bool { return d.runningLocalAgents() == 4 })

	type answer struct {
		res tools.LocalAgentResult
		err error
	}
	waiting := make(chan answer, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		res, err := delegate(d, 5*time.Second, tools.LocalAgentRequest{Prompt: "waiter"})
		waiting <- answer{res, err}
	}()
	<-started
	time.Sleep(30 * time.Millisecond)
	if err := d.StopLocalAgents(t.Context(), "c_parent"); err != nil {
		t.Fatalf("멈추기 실패: %v", err)
	}
	close(f.finishCh("o1"))
	select {
	case a := <-waiting:
		if !errors.Is(a.err, errLocalAgentStopped) {
			t.Fatalf("기다리던 호출은 멈췄다고 답해야 함: %+v", a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("자리가 나도 기다리던 호출이 끝나지 않음")
	}
	if got := f.streamCount(); got != 4 {
		t.Fatalf("멈춘 뒤 자리를 얻은 호출이 새 스트림을 시작하면 안 됨: streams=%d", got)
	}
}

func TestStopLocalAgentsStopsOnlyThisParentsWork(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	f := newFakeWorkers(d)
	beforeStop := time.Now()

	type answer struct {
		res tools.LocalAgentResult
		err error
	}
	waiting := make(chan answer, 1)
	go func() {
		res, err := delegate(d, 5*time.Second, tools.LocalAgentRequest{Prompt: "a"})
		waiting <- answer{res, err}
	}()
	// b는 이미 "아직 하는 중"이라고 답한 뒤에도 뒤에서 돌고 있다.
	if res, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "b"}); err != nil || !res.StillRunning {
		t.Fatalf("b 시작 실패: %+v, err=%v", res, err)
	}
	if res, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{ParentSessionID: "c_other", Prompt: "other"}); err != nil || !res.StillRunning {
		t.Fatalf("other 시작 실패: %+v, err=%v", res, err)
	}
	waitUntil(t, "a의 번호", func() bool {
		d.localAgentMu.Lock()
		defer d.localAgentMu.Unlock()
		for run := range d.localAgents {
			if run.child == "c_a" && run.requestID != "" {
				return true
			}
		}
		return false
	})

	if err := d.StopLocalAgents(t.Context(), "c_parent"); err != nil {
		t.Fatalf("멈추기 실패: %v", err)
	}
	if got := f.abortedList(); !slices.Equal(got, []string{"c_a/r_a", "c_b/r_b"}) {
		t.Fatalf("이 부모의 도우미만 멈춰야 함: %v", got)
	}
	if a := <-waiting; !errors.Is(a.err, errLocalAgentStopped) {
		t.Fatalf("기다리던 호출도 멈췄다고 답해야 함: %+v", a)
	}
	if n := d.runningLocalAgents(); n != 1 {
		t.Fatalf("다른 부모의 도우미는 계속 돌아야 함: running=%d", n)
	}
	// 한 번 더 눌러도 이미 멈춘 것을 또 멈추지 않는다.
	if err := d.StopLocalAgents(t.Context(), "c_parent"); err != nil || len(f.abortedList()) != 2 {
		t.Fatalf("두 번째 멈추기: err=%v aborted=%v", err, f.abortedList())
	}

	if _, err := delegate(d, time.Second, tools.LocalAgentRequest{Prompt: "late", RequestedAt: beforeStop}); !errors.Is(err, errLocalAgentStopped) {
		t.Fatalf("멈추기 전에 부탁한 일은 시작하지 않아야 함: %v", err)
	}
	close(f.finishCh("next"))
	if res, err := delegate(d, time.Second, tools.LocalAgentRequest{Prompt: "next"}); err != nil || res.Text != "answer of next" {
		t.Fatalf("멈춘 뒤에 새로 시킨 일은 되어야 함: %+v, err=%v", res, err)
	}
}

func TestLocalAgentIsStoppedAsSoonAsItsChatExists(t *testing.T) {
	for _, tc := range []struct {
		name string
		wait time.Duration
		stop bool
		want string
	}{
		{"번호를 기다리는 중에 사용자가 멈춤", 5 * time.Second, true, errLocalAgentStopped.Error()},
		{"번호가 오기 전에 호출 시간이 끝남", 30 * time.Millisecond, false, "did not start in time"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestLocalAgentDaemon(t, nil)
			f := newFakeWorkers(d)
			hold := make(chan struct{})
			f.hold["late"] = hold
			answered := make(chan error, 1)
			go func() {
				_, err := delegate(d, tc.wait, tools.LocalAgentRequest{Prompt: "late"})
				answered <- err
			}()
			waitUntil(t, "도우미 시작", func() bool { return d.runningLocalAgents() == 1 })
			var err error
			if tc.stop {
				if err := d.StopLocalAgents(t.Context(), "c_parent"); err != nil {
					t.Fatalf("멈추기 실패: %v", err)
				}
			} else {
				err = <-answered
			}
			if got := f.abortedList(); len(got) != 0 {
				t.Fatalf("번호를 모르는데 멈추려고 함: %v", got)
			}
			close(hold)
			if tc.stop {
				err = <-answered
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			waitUntil(t, "도우미 멈춤", func() bool { return d.runningLocalAgents() == 0 })
			if got := f.abortedList(); !slices.Equal(got, []string{"c_late/r_late"}) {
				t.Fatalf("대화가 생기자마자 멈춰야 함: %v", got)
			}
			if open := d.RemoteStatus().ActiveSessions; len(open) != 0 {
				t.Fatalf("멈출 도우미에게 PC 도구를 열어 주면 안 됨: %v", open)
			}
		})
	}
}

func TestStopLocalAgentsReportsFailureAndKeepsFollowing(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	f := newFakeWorkers(d)
	f.abortErr = errors.New("gRPC 오류 (status=14, msg=unavailable)")
	if _, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "stubborn"}); err != nil {
		t.Fatalf("시작 실패: %v", err)
	}
	if err := d.StopLocalAgents(t.Context(), "c_parent"); err == nil || !strings.Contains(err.Error(), "status=14") {
		t.Fatalf("멈추지 못했으면 알려야 함: %v", err)
	}
	time.AfterFunc(30*time.Millisecond, func() { close(f.finishCh("stubborn")) })
	res, err := delegate(d, 3*time.Second, tools.LocalAgentRequest{ConversationID: "c_stubborn"})
	if err != nil || res.Text != "answer of stubborn" {
		t.Fatalf("멈추지 못한 도우미는 끝까지 따라가야 함: %+v, err=%v", res, err)
	}
}

func TestParentStoppedElsewhereStopsLocalAgents(t *testing.T) {
	for _, aborted := range []bool{true, false} {
		t.Run(fmt.Sprintf("aborted=%v", aborted), func(t *testing.T) {
			d := newTestLocalAgentDaemon(t, nil)
			f := newFakeWorkers(d)
			asked := make(chan string, 4)
			d.listTurnsFn = func(_ context.Context, conversationID string, _ int32, _ string) (*proto.ListConversationTurnsResult, error) {
				asked <- conversationID
				return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{{RequestID: "r_p", Aborted: aborted}}}, nil
			}
			d.settleFinishedTurn("c_parent") // 도는 도우미가 없으면 묻지도 않는다
			if _, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "bg"}); err != nil {
				t.Fatalf("시작 실패: %v", err)
			}
			d.settleFinishedTurn("c_parent")
			if id := <-asked; id != "c_parent" {
				t.Fatalf("부모 대화를 봐야 함: %q", id)
			}
			if aborted {
				waitUntil(t, "도우미 멈춤", func() bool { return d.runningLocalAgents() == 0 })
			} else {
				time.Sleep(30 * time.Millisecond)
			}
			if got := len(f.abortedList()); (got == 1) != aborted || len(asked) != 0 {
				t.Fatalf("aborted=%v인데 멈춘 수=%d, 더 물은 수=%d", aborted, got, len(asked))
			}
		})
	}
}

func TestStopLocalAgentsEndsTheirRunningCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		abortErr error
	}{{"서버도 멈춤", nil}, {"서버를 못 멈춤", errors.New("gRPC 오류 (status=14, msg=unavailable)")}} {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestLocalAgentDaemon(t, nil)
			newFakeWorkers(d).abortErr = tc.abortErr
			if _, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "busy"}); err != nil {
				t.Fatalf("시작 실패: %v", err)
			}
			command := func(script string) string {
				res := d.executor.ExecuteCall(context.Background(), tools.CallRequest{Name: "run_command", SessionID: "c_busy", Args: map[string]any{"command": script}}, false)
				msg, _ := res.Response["error"].(string)
				return msg
			}
			marker := filepath.Join(t.TempDir(), "started")
			ended := make(chan string, 1)
			go func() { ended <- command("touch " + marker + "; sleep 30") }()
			waitUntil(t, "명령 시작", func() bool { _, err := os.Stat(marker); return err == nil })

			if err := d.StopLocalAgents(t.Context(), "c_parent"); (err == nil) != (tc.abortErr == nil) {
				t.Fatalf("멈춘 결과가 다름: %v", err)
			}
			select {
			case msg := <-ended:
				if !strings.HasPrefix(msg, "USER_STOPPED") {
					t.Fatalf("돌던 명령이 멈췄다고 답해야 함: %q", msg)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("도우미가 돌리던 명령이 끝나지 않음")
			}
			// 서버가 멈추지 않았으면 도우미가 다음 단계를 부탁할 수 있으므로 계속 거절해야 한다.
			if refused := strings.HasPrefix(command("true"), "USER_STOPPED"); refused != (tc.abortErr != nil) {
				t.Fatalf("멈춘 뒤의 호출 거절=%v", refused)
			}
		})
	}
}

func startBackgroundCommand(t *testing.T, d *Daemon, conv, callID string) string {
	t.Helper()
	res := d.executor.ExecuteCall(context.Background(), tools.CallRequest{ID: callID, Name: "run_command", SessionID: conv, Args: map[string]any{
		"command": "sleep 300 & wait", "WaitMsBeforeAsync": 50, "Cwd": t.TempDir(),
	}}, false).Response
	id, _ := res["command_id"].(string)
	if res["status"] != "running" || id == "" {
		t.Fatalf("명령이 뒤로 넘어가지 않음: %v", res)
	}
	return id
}

func commandStatus(d *Daemon, conv, id string) any {
	return d.executor.ExecuteCall(context.Background(), tools.CallRequest{Name: "command_status", SessionID: conv, Args: map[string]any{
		"command_id": id, "wait_seconds": 1,
	}}, false).Response["status"]
}

func TestStopLocalAgentsKillsTheirBackgroundCommands(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	t.Cleanup(d.executor.Close)
	newFakeWorkers(d)
	for name, parent := range map[string]string{"mine": "c_parent", "theirs": "c_other"} {
		if res, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{ParentSessionID: parent, Prompt: name}); err != nil || !res.StillRunning {
			t.Fatalf("%s 시작 실패: %+v, err=%v", name, res, err)
		}
	}
	mine, theirs := startBackgroundCommand(t, d, "c_mine", ""), startBackgroundCommand(t, d, "c_theirs", "")
	if err := d.StopLocalAgents(context.Background(), "c_parent"); err != nil {
		t.Fatal(err)
	}
	if got := commandStatus(d, "c_mine", mine); got != "completed" {
		t.Fatalf("함께 멈춘 도우미의 명령이 끝나야 함: %v", got)
	}
	if got := commandStatus(d, "c_theirs", theirs); got != "running" {
		t.Fatalf("다른 대화의 도우미 명령은 계속 돌아야 함: %v", got)
	}
}

// completeTurn은 서버가 턴 끝을 알린 것처럼 만든다.
func completeTurn(t *testing.T, d *Daemon, conv string) {
	t.Helper()
	d.sessionRunner = func(_ context.Context, _, _ string, hooks robin.SessionHooks) error {
		hooks.OnToolEvent(robin.ToolExecEvent{SessionID: conv, Phase: "turn_completed"})
		return nil
	}
	d.runSessionLoop(t.Context(), t.Context(), conv, &sessionEntry{id: 1, refreshCh: make(chan struct{}, 1)}, "", true)
}

func turnWithCall(callID string, aborted bool) proto.ConversationTurn {
	return proto.ConversationTurn{
		Aborted: aborted, CompletenessState: proto.CompletenessComplete, ToolActivities: []proto.RemoteToolActivity{{ID: callID}},
	}
}

// 휴대폰에서 멈추면 이 PC에는 턴이 끝났다는 신호만 온다.
func TestTurnCompletedSettlesBackgroundCommands(t *testing.T) {
	partial := turnWithCall("call_old", false)
	partial.CompletenessState = proto.CompletenessPartial
	type answer struct {
		turns []proto.ConversationTurn
		err   error
	}
	for _, tc := range []struct {
		name    string
		answers []answer // 물을 때마다 하나씩 쓰고, 마지막 것은 되풀이한다
		want    string
	}{
		{"멈춘 턴", []answer{{turns: []proto.ConversationTurn{turnWithCall("call_old", true)}}}, "completed"},
		{"정상으로 끝난 턴", []answer{{turns: []proto.ConversationTurn{turnWithCall("call_old", false)}}}, "running"},
		{"묻는 사이 새 턴이 시작됨", []answer{{turns: []proto.ConversationTurn{turnWithCall("call_new", false), turnWithCall("call_old", true)}}}, "completed"},
		{"묻는 사이 시작한 새 턴을 멈춤", []answer{{turns: []proto.ConversationTurn{turnWithCall("call_new", true), turnWithCall("call_old", false)}}}, "running"},
		{"처음에는 못 읽음", []answer{{err: errors.New("offline")}, {turns: []proto.ConversationTurn{partial}}, {turns: []proto.ConversationTurn{turnWithCall("call_old", true)}}}, "completed"},
		{"끝까지 못 읽음", []answer{{err: errors.New("offline")}}, "running"},
		{"그 호출이 든 턴이 없음", []answer{{turns: []proto.ConversationTurn{turnWithCall("call_new", true)}}}, "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newTestLocalAgentDaemon(t, nil)
			t.Cleanup(d.executor.Close)
			asked, release := make(chan struct{}, 10), make(chan struct{})
			n := 0
			d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
				asked <- struct{}{}
				<-release
				a := tc.answers[min(n, len(tc.answers)-1)]
				n++
				return &proto.ListConversationTurnsResult{Turns: a.turns}, a.err
			}
			old := startBackgroundCommand(t, d, "c_1", "call_old")
			completeTurn(t, d, "c_1")
			select {
			case <-asked:
			case <-time.After(3 * time.Second):
				t.Fatal("서버에 턴이 멈췄는지 묻지 않음")
			}
			newer := startBackgroundCommand(t, d, "c_1", "call_new") // 답을 기다리는 사이에 새 턴이 켠 명령
			close(release)
			if tc.want == "completed" {
				waitUntil(t, "멈춘 턴의 명령 끝남", func() bool { return commandStatus(d, "c_1", old) == "completed" })
			} else {
				time.Sleep(100 * time.Millisecond)
			}
			if got := commandStatus(d, "c_1", old); got != tc.want {
				t.Fatalf("끝난 턴의 명령 상태: got=%v want=%s", got, tc.want)
			}
			if got := commandStatus(d, "c_1", newer); got != "running" {
				t.Fatalf("새 턴의 명령을 건드리면 안 됨: %v", got)
			}
			// 살려 둔 명령은 다음 턴을 멈춰도 계속 돈다.
			d.StopConversation("c_1")
			d.ResumeConversation("c_1")
			if a, b := commandStatus(d, "c_1", old), commandStatus(d, "c_1", newer); a != tc.want || b != "completed" {
				t.Fatalf("다음 턴을 멈춘 뒤: 끝난 턴=%v(want %s) 멈춘 턴=%v", a, tc.want, b)
			}
		})
	}
}

func TestTurnCompletedAsksServerOnlyWhenCommandsRemain(t *testing.T) {
	d := newTestLocalAgentDaemon(t, nil)
	t.Cleanup(d.executor.Close)
	asked := make(chan string, 10)
	d.listTurnsFn = func(_ context.Context, conv string, _ int32, _ string) (*proto.ListConversationTurnsResult, error) {
		asked <- conv
		return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{turnWithCall("call_1", false)}}, nil
	}
	expect := func(when string, want int) {
		t.Helper()
		completeTurn(t, d, "c_1")
		time.Sleep(50 * time.Millisecond)
		if got := len(asked); got != want {
			t.Fatalf("%s: 서버에 물은 횟수 got=%d want=%d", when, got, want)
		}
	}
	d.executor.ExecuteCall(context.Background(), tools.CallRequest{ID: "call_0", Name: "run_command", SessionID: "c_1", Args: map[string]any{"command": "true", "Cwd": t.TempDir()}}, false)
	startBackgroundCommand(t, d, "c_2", "call_2")
	expect("남은 명령 없음", 0)
	startBackgroundCommand(t, d, "c_1", "call_1")
	expect("남은 명령 있음", 1)
	expect("이미 끝난 턴의 명령만 있음", 1)
}
