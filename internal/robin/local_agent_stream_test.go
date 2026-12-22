package robin

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

func encodeDelegateCall(prompt string) []byte {
	return encodeToolCall("client:execute_mcp", "", map[string]any{
		"ServerName": "local_agent",
		"ToolName":   "delegate_task",
		"Arguments":  map[string]any{"prompt": prompt},
	})
}

// readReply는 클라이언트가 보낸 도구 결과 한 프레임에서 어느 호출의 답인지 읽는다.
func readReply(r *http.Request) (string, error) {
	frame, err := ReadGRPCFrame(r.Body)
	if err != nil {
		return "", err
	}
	find := func(data []byte, num uint32) []byte {
		fields, _ := proto.ParseFields(data)
		for _, f := range fields {
			if f.Num == num && f.WireType == proto.WireBytes {
				return f.Bytes
			}
		}
		return nil
	}
	res := find(find(frame, 2), 1)
	if name := string(find(res, 1)); name != "client:execute_mcp" {
		return name, nil
	}
	answer := proto.DecodeStruct(find(res, 3))
	return fmt.Sprint(answer["response"]), nil
}

// serveToolStream은 도구 스트림이 열리면 script대로 움직이는 가짜 서버를 띄운다.
func serveToolStream(t *testing.T, script func(r *http.Request, send func([]byte))) *Client {
	t.Helper()
	cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		if _, err := ReadGRPCFrame(r.Body); err != nil {
			return
		}
		send := func(b []byte) { _ = writeGRPCResponseFrame(w, flusher, b) }
		send(encodeConnectAck(true, "c_parent"))
		script(r, send)
		w.Header().Set("Grpc-Status", "0")
	})
	return cli
}

func TestLocalAgentCallsRunTogetherAndReplyInOrder(t *testing.T) {
	got := make(chan []string, 1)
	cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
		send(encodeDelegateCall("slow"))
		send(encodeDelegateCall("fast"))
		send(encodeToolCall("list_mcp", "", nil))
		var order []string
		for range 3 {
			name, err := readReply(r)
			if err != nil {
				t.Errorf("답을 읽지 못함: %v (지금까지 %v)", err, order)
				break
			}
			order = append(order, name)
		}
		send(encodeSessionComplete("c_parent"))
		got <- order
	})

	var mu sync.Mutex
	var log []string
	note := func(s string) {
		mu.Lock()
		log = append(log, s)
		mu.Unlock()
	}
	fastDone, toolDone := make(chan struct{}), make(chan struct{})
	cli.executor.SetLocalAgentRunner(func(ctx context.Context, req tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
		if req.Prompt == "slow" {
			// 둘째 도우미와 보통 도구가 모두 끝나야 끝난다. 하나씩 차례로 돌면 여기서 시간이 끝난다.
			for _, ch := range []chan struct{}{fastDone, toolDone} {
				select {
				case <-ch:
				case <-ctx.Done():
					return tools.LocalAgentResult{Text: "slow 혼자 돌았음"}, nil
				case <-time.After(3 * time.Second):
					return tools.LocalAgentResult{Text: "slow 혼자 돌았음"}, nil
				}
			}
			return tools.LocalAgentResult{Text: "slow"}, nil
		}
		close(fastDone)
		return tools.LocalAgentResult{Text: req.Prompt}, nil
	})
	var early atomic.Bool
	res := cli.runSingleRemoteToolStream(t.Context(), "c_parent", "", SessionHooks{
		OnToolCallStart:  func() { note("start") },
		OnToolCallEnd:    func() { note("end") },
		OnTurnEndedEarly: func() { early.Store(true) },
		OnToolEvent: func(ev ToolExecEvent) {
			if ev.ToolName == "list_mcp" && ev.Phase == "finished" {
				close(toolDone)
			}
		},
	})
	if res.outcome != streamRenewAcrossTurns || res.err != nil {
		t.Fatalf("스트림이 정상으로 끝나야 함: %+v", res)
	}
	if order := <-got; !slices.Equal(order, []string{"slow", "fast", "list_mcp"}) {
		t.Fatalf("답은 호출이 온 순서대로 나가야 함: %v", order)
	}
	if early.Load() {
		t.Fatal("모두 답한 뒤에 끝난 턴을 멈춘 것으로 보면 안 됨")
	}
	// 도구 실행 중 표시는 마지막 답이 나간 뒤에 한 번만 꺼져야 한다.
	if !slices.Equal(log, []string{"start", "start", "start", "end"}) {
		t.Fatalf("도구 실행 중 표시가 어긋남: %v", log)
	}
}

func TestTurnEndedEarlyCancelsLocalAgentCallsWithoutReplying(t *testing.T) {
	started := make(chan struct{})
	leftover := make(chan string, 1)
	cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
		send(encodeDelegateCall("long job"))
		<-started
		send(encodeSessionComplete("c_parent"))
		name, err := readReply(r) // 클라이언트가 쓰기를 닫으면 오류로 끝난다
		if err != nil {
			name = ""
		}
		leftover <- name
	})
	canceled := make(chan struct{})
	cli.executor.SetLocalAgentRunner(func(ctx context.Context, req tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
		close(started)
		select {
		case <-ctx.Done():
			close(canceled)
		case <-time.After(5 * time.Second):
		}
		return tools.LocalAgentResult{}, ctx.Err()
	})
	var early, ended atomic.Int32
	res := cli.runSingleRemoteToolStream(t.Context(), "c_parent", "", SessionHooks{
		OnTurnEndedEarly: func() { early.Add(1) },
		OnToolCallEnd:    func() { ended.Add(1) },
	})
	if res.outcome != streamRenewAcrossTurns || res.err != nil {
		t.Fatalf("스트림이 정상으로 끝나야 함: %+v", res)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("턴이 먼저 끝났으면 기다리던 도우미 호출을 바로 놓아야 함")
	}
	if name := <-leftover; name != "" {
		t.Fatalf("끝난 턴에 답을 보내면 안 됨: %q", name)
	}
	if early.Load() != 1 || ended.Load() != 1 {
		t.Fatalf("OnTurnEndedEarly=%d OnToolCallEnd=%d, 둘 다 한 번이어야 함", early.Load(), ended.Load())
	}
}

func TestStreamReadErrorCancelsAsyncCallsAndUnblocksReplyWrite(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, ".config"))

	quickFinished := make(chan struct{})
	hangStarted := make(chan struct{})
	canceledObserved := make(chan time.Time, 1)
	var closedAt atomic.Int64
	cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		if _, err := ReadGRPCFrame(r.Body); err != nil {
			return
		}
		send := func(b []byte) { _ = writeGRPCResponseFrame(w, flusher, b) }
		send(encodeConnectAck(true, "c_parent"))
		send(encodeDelegateCall("quick"))
		select {
		case <-quickFinished:
		case <-time.After(2 * time.Second):
		}
		time.Sleep(50 * time.Millisecond)
		send(encodeDelegateCall("hang"))
		select {
		case <-hangStarted:
		case <-time.After(2 * time.Second):
		}
		w.Header().Set("Grpc-Status", "0")
		closedAt.Store(time.Now().UnixNano())
	})

	cli.executor.SetLocalAgentRunner(func(ctx context.Context, req tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
		if req.Prompt == "quick" {
			close(quickFinished)
			return tools.LocalAgentResult{ConversationID: "c_quick", Text: strings.Repeat("x", 4<<20)}, nil
		}
		close(hangStarted)
		select {
		case <-ctx.Done():
			canceledObserved <- time.Now()
		case <-time.After(5 * time.Second):
		}
		return tools.LocalAgentResult{ConversationID: "c_hang", Text: "canceled"}, ctx.Err()
	})

	done := make(chan streamResult, 1)
	go func() {
		done <- cli.runSingleRemoteToolStream(t.Context(), "c_parent", "", SessionHooks{})
	}()
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("stream must end cleanly after response close: %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runSingleRemoteToolStream hung after response stream closed")
	}
	select {
	case canceledAt := <-canceledObserved:
		closed := time.Unix(0, closedAt.Load())
		if closedAt.Load() == 0 {
			t.Fatal("response close was not observed")
		}
		if delay := canceledAt.Sub(closed); delay > 500*time.Millisecond {
			t.Fatalf("in-flight async call was canceled after %v, want well under 1s", delay)
		}
	default:
		t.Fatal("in-flight async call was not canceled after response close")
	}
	select {
	case <-quickFinished:
	default:
		t.Fatal("quick async call did not finish before response close")
	}
}

func TestLocalAgentReplyRightBeforeTurnEndIsNotEarly(t *testing.T) {
	for i := range 30 {
		cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
			send(encodeDelegateCall("quick"))
			if _, err := readReply(r); err != nil {
				t.Errorf("답을 읽지 못함: %v", err)
			}
			send(encodeSessionComplete("c_parent"))
		})
		cli.executor.SetLocalAgentRunner(func(ctx context.Context, req tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
			return tools.LocalAgentResult{Text: "quick"}, nil
		})
		var early atomic.Bool
		if res := cli.runSingleRemoteToolStream(t.Context(), "c_parent", "", SessionHooks{
			OnTurnEndedEarly: func() { early.Store(true) },
		}); res.outcome != streamRenewAcrossTurns || res.err != nil {
			t.Fatalf("스트림이 정상으로 끝나야 함: %+v", res)
		}
		if early.Load() {
			t.Fatalf("%d번째: 답을 받자마자 끝난 턴을 멈춘 것으로 봄", i)
		}
	}
}
