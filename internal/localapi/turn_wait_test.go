package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

// savedTurn은 ListConversationTurns가 돌려주는 저장된 턴 하나다.
type savedTurn struct {
	req     string
	text    string
	state   int32
	aborted bool
	waiting bool
	tool    string
}

func (s savedTurn) frame() []byte {
	if s.req == "" {
		s.req = "r_long"
	}
	return robin.FrameGRPC(askMessage(func(b *proto.Builder) {
		b.AppendMessage(1, askMessage(func(turn *proto.Builder) {
			turn.AppendMessage(1, askMessage(func(ids *proto.Builder) { ids.AppendString(1, "c_long"); ids.AppendString(2, s.req) }))
			turn.AppendMessage(4, askMessage(func(saved *proto.Builder) {
				saved.AppendMessage(1, askAnswerState(2, s.text, s.state))
				saved.AppendMessage(5, askMessage(func(status *proto.Builder) {
					status.AppendMessage(13, askMessage(func(remy *proto.Builder) {
						if s.tool != "" {
							remy.AppendMessage(1, askMessage(func(call *proto.Builder) {
								call.AppendString(1, "도는 중")
								call.AppendString(5, s.tool)
								call.AppendString(10, "call_"+s.tool)
							}))
						}
						if s.waiting {
							remy.AppendMessage(5, askMessage(func(b *proto.Builder) { b.AppendInt32(1, 2) }))
						}
					}))
				}))
				saved.AppendBool(11, s.aborted)
			}))
		}))
	}))
}

// longTurnServer는 도는 중인 턴의 스트림을 먼저 닫는 서버다. 저장된 턴은 물을 때마다 turns의 다음 것이 되고, 마지막 것에 머문다.
func longTurnServer(t *testing.T, cut bool, turns ...savedTurn) (srv *Server, queries, polls *atomic.Int32) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	queries, polls = new(atomic.Int32), new(atomic.Int32)
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := robin.FrameGRPC(nil)
		switch req.URL.Path {
		case robin.PathProcessQuery:
			queries.Add(1)
			body = buildProcessQueryGRPCFrame("c_long", "r_long", "rc_1", "", "", false)
			if cut {
				body = append(body, 0, 0, 0, 0, 32, 1)
			}
		case robin.PathListConversationTurns:
			n := int(polls.Add(1))
			body = turns[min(n, len(turns))-1].frame()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	}), nil)
	srv = NewServer(&config.Config{DeviceID: "DEV-LONG"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	srv.eofRecoverDelay = time.Millisecond
	srv.turnWait = turnWaitTiming{poll: time.Millisecond, settle: 40 * time.Millisecond}
	return srv, queries, polls
}

func sseChunks(t *testing.T, body, event string) (out []proto.ChatStreamChunk) {
	t.Helper()
	for _, block := range strings.Split(body, "\n\n") {
		data, ok := strings.CutPrefix(block, "event: "+event+"\ndata: ")
		if !ok {
			continue
		}
		var ch proto.ChatStreamChunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			t.Fatalf("%s 이벤트를 읽지 못함: %v", event, err)
		}
		out = append(out, ch)
	}
	return out
}

func TestChatStreamStaysOpenUntilTheTurnReallyEnds(t *testing.T) {
	running := savedTurn{state: proto.CompletenessPartial}
	runningTool := savedTurn{state: proto.CompletenessPartial, tool: "command_status"}
	finished := savedTurn{state: proto.CompletenessComplete, text: "다 됐어요", tool: "command_status"}
	for _, tc := range []struct {
		name  string
		cut   bool
		turns []savedTurn
		want  func(proto.ChatStreamChunk) bool
	}{
		{"정상으로 닫힌 스트림", false, []savedTurn{running, running, runningTool, finished},
			func(c proto.ChatStreamChunk) bool { return c.Text == "다 됐어요" && !c.Aborted && !c.AwaitingInput }},
		{"도는 중에 끊긴 스트림", true, []savedTurn{running, running, runningTool, finished},
			func(c proto.ChatStreamChunk) bool { return c.Text == "다 됐어요" }},
		{"휴대폰에서 중지", false, []savedTurn{running, runningTool, {state: proto.CompletenessComplete, aborted: true}},
			func(c proto.ChatStreamChunk) bool { return c.Aborted && !c.AwaitingInput }},
		{"나중에 질문하고 멈춤", false, []savedTurn{running, runningTool, {state: proto.CompletenessComplete, waiting: true}},
			func(c proto.ChatStreamChunk) bool { return c.AwaitingInput }},
		{"글 없이 끝났다가 다시 돎", false, []savedTurn{running, {state: proto.CompletenessComplete}, runningTool, finished},
			func(c proto.ChatStreamChunk) bool { return c.Text == "다 됐어요" }},
		{"글 없이 끝남", false, []savedTurn{runningTool, {state: proto.CompletenessComplete, tool: "command_status"}},
			func(c proto.ChatStreamChunk) bool { return c.Text == "" && !c.Aborted }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, queries, polls := longTurnServer(t, tc.cut, tc.turns...)
			rec := httptest.NewRecorder()
			srv.handleChatStream(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"오래 걸리는 일"}`)))

			done := sseChunks(t, rec.Body.String(), "done")
			if len(done) != 1 || !tc.want(done[0]) || done[0].CompletenessState != proto.CompletenessComplete {
				t.Fatalf("끝난 답이 다름: %+v\n%s", done, rec.Body.String())
			}
			if int(polls.Load()) < len(tc.turns) {
				t.Fatalf("턴이 끝나기 전에 답을 닫음: %d번 물음", polls.Load())
			}
			if queries.Load() != 1 {
				t.Fatalf("질문을 %d번 보냄", queries.Load())
			}
			if slices.ContainsFunc(tc.turns, func(s savedTurn) bool { return s.tool != "" && s.state == proto.CompletenessPartial }) {
				if !slices.ContainsFunc(sseChunks(t, rec.Body.String(), "chunk"), func(c proto.ChatStreamChunk) bool { return len(c.ToolActivities) > 0 }) {
					t.Fatal("기다리는 동안 바뀐 도구 기록을 알리지 않음")
				}
			}
			waitActiveStreamsZero(t, srv)
		})
	}
}

func TestChatStreamWaitGivesUp(t *testing.T) {
	running := savedTurn{state: proto.CompletenessPartial}
	for _, tc := range []struct {
		name, body string
		turn       savedTurn
		idle       time.Duration
		polls      int32 // 0이면 몇 번이든 좋다
	}{
		{"임시 대화는 묻지 않음", `{"text":"일","temporary":true}`, running, 0, -1},
		{"턴이 사라짐", `{"text":"일"}`, savedTurn{req: "r_other", state: proto.CompletenessPartial}, 0, turnMissLimit},
		{"오래 그대로임", `{"text":"일"}`, running, 20 * time.Millisecond, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, polls := longTurnServer(t, false, tc.turn)
			srv.turnWait.idle = tc.idle
			rec := httptest.NewRecorder()
			srv.handleChatStream(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(tc.body)))
			if done := sseChunks(t, rec.Body.String(), "done"); len(done) != 1 {
				t.Fatalf("스트림을 닫지 않음: %s", rec.Body.String())
			}
			if want := max(tc.polls, 0); tc.polls != 0 && polls.Load() != want {
				t.Fatalf("%d번 물음, 기대 %d번", polls.Load(), want)
			}
		})
	}
}

// 기다리는 동안 앱에서 멈추거나 앱이 떠나면 더 묻지 않는다.
func TestChatStreamWaitStopsWithTheApp(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(srv *Server, leave context.CancelFunc)
	}{
		{"중지", func(srv *Server, _ context.CancelFunc) {
			srv.handleChatAbort(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/abort", strings.NewReader(`{"conversation_id":"c_long","request_id":"r_long"}`)))
		}},
		{"앱이 떠남", func(_ *Server, leave context.CancelFunc) { leave() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, polls := longTurnServer(t, false, savedTurn{state: proto.CompletenessPartial, tool: "command_status"})
			ctx, leave := context.WithCancel(context.Background())
			defer leave()
			rec := newSSESignalRecorder(`"call_command_status"`)
			returned := make(chan struct{})
			go func() {
				defer close(returned)
				srv.handleChatStream(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"일"}`)).WithContext(ctx))
			}()
			select {
			case <-rec.hitCh:
			case <-time.After(2 * time.Second):
				t.Fatal("기다리기 시작하지 않음")
			}
			if strings.Contains(rec.body(), "event: done\n") {
				t.Fatal("도는 중인데 끝났다고 알림")
			}
			tc.stop(srv, leave)
			select {
			case <-returned:
			case <-time.After(2 * time.Second):
				t.Fatal("스트림이 끝나지 않음")
			}
			waitActiveStreamsZero(t, srv)
			after := polls.Load()
			time.Sleep(20 * time.Millisecond)
			if polls.Load() != after {
				t.Fatal("멈춘 뒤에도 서버에 물음")
			}
		})
	}
}
