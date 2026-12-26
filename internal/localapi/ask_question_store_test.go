package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

const (
	askIntroText    = "교토 소개\n\n1. 수도였다\n- 794년부터\n- 1868년까지" // 질문처럼 생긴 목록
	askQuestionText = "\n\n1. 언제 가나요?\n- 봄\n- 가을\n\n2. 무엇을 좋아하나요?\n- 절, 신사\n- 음식"
)

func askMessage(fields func(b *proto.Builder)) []byte {
	b := proto.NewBuilder()
	fields(b)
	return b.Bytes()
}

// askStatus는 remy 상태(13) 하나다. waiting이 아니면 ask_question 호출을 싣는다.
func askStatus(waiting bool) []byte {
	return askMessage(func(status *proto.Builder) {
		status.AppendMessage(13, askMessage(func(remy *proto.Builder) {
			if waiting {
				remy.AppendMessage(5, askMessage(func(b *proto.Builder) { b.AppendInt32(1, 2) }))
				return
			}
			remy.AppendMessage(1, askMessage(func(b *proto.Builder) {
				b.AppendString(1, "여행 취향 확인")
				b.AppendString(5, "ask_question")
				b.AppendString(10, "call_ask_1")
			}))
		}))
	})
}

func askAnswer(num uint32, text string) []byte { return askAnswerState(num, text, 0) }

func askAnswerState(num uint32, text string, state int32) []byte {
	return askMessage(func(b *proto.Builder) {
		b.AppendString(1, "rc_1")
		b.AppendInt32(19, state)
		b.AppendMessage(num, askMessage(func(dt *proto.Builder) { dt.AppendString(1, text) }))
	})
}

// askServer는 실서버처럼 답한다: 앞의 글 → 도구 호출 → 대기 → 질문이 붙은 글. 저장된 턴에는 앞의 글만 남는다.
func askServer(t *testing.T, name, question string) *Server {
	return askServerWith(t, name, askAnswer(2, askIntroText), askAnswer(2, askIntroText+question))
}

func askServerWith(t *testing.T, name string, before, after []byte) *Server {
	ids := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_1"); b.AppendString(2, "r_1") })
	var stream []byte
	for _, part := range []struct {
		num  uint32
		body []byte
	}{{2, ids}, {1, before}, {6, askStatus(false)}, {6, askStatus(true)}, {1, after}} {
		stream = append(stream, robin.FrameGRPC(askMessage(func(b *proto.Builder) {
			b.AppendMessage(1003, askMessage(func(s *proto.Builder) {
				s.AppendMessage(1, askMessage(func(c *proto.Builder) { c.AppendMessage(part.num, part.body) }))
			}))
		}))...)
	}
	turns := robin.FrameGRPC(askMessage(func(b *proto.Builder) {
		b.AppendMessage(1, askMessage(func(turn *proto.Builder) {
			turn.AppendMessage(1, ids)
			turn.AppendMessage(4, askMessage(func(saved *proto.Builder) {
				saved.AppendMessage(1, askAnswer(2, askIntroText))
				saved.AppendMessage(5, askStatus(false))
				saved.AppendMessage(5, askStatus(true))
			}))
		}))
	}))
	dir := os.Getenv("XDG_CONFIG_HOME") // 아래 시험용 클라이언트가 바꿔 놓으므로 되돌린다
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := robin.FrameGRPC(nil)
		switch req.URL.Path {
		case robin.PathProcessQuery:
			body = stream
		case robin.PathListConversationTurns:
			body = turns
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	}), nil)
	t.Setenv("XDG_CONFIG_HOME", dir)
	return NewServer(&config.Config{DeviceID: name}, cli, filepath.Join(t.TempDir(), "s.sock"))
}

func askStream(srv *Server, body string) string {
	rec := httptest.NewRecorder()
	srv.handleChatStream(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(body)))
	return rec.Body.String()
}

func askReload(t *testing.T, srv *Server) proto.ConversationTurn {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/conversations/c_1/turns", nil)
	req.SetPathValue("id", "c_1")
	rec := httptest.NewRecorder()
	srv.handleListTurns(rec, req)
	var res proto.ListConversationTurnsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Turns) != 1 {
		t.Fatalf("턴 하나를 기대: err=%v body=%s", err, rec.Body.String())
	}
	return res.Turns[0]
}

func TestAskQuestionSurvivesReloadAndRestartUntilDeleted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir, _ := config.ConfigDir()
	file := filepath.Join(dir, askQuestionsFile)

	srv := askServer(t, "DEV-1", askQuestionText)
	if turn := askReload(t, srv); turn.AskQuestion != nil || turn.ModelText != askIntroText || !turn.AwaitingInput {
		t.Fatalf("받아 본 적 없는 질문은 카드가 아니고, 앞의 글을 질문으로 읽으면 안 됨: %+v", turn)
	}
	events := askStream(srv, `{"text":"물어봐 줘"}`)
	if n := strings.Count(events, `"ask_question":{`); n != 1 || !strings.Contains(events[strings.LastIndex(events, "event: "):], `"ask_question":{`) {
		t.Fatalf("질문은 마지막 이벤트에 한 번만 실어야 함: %d번\n%s", n, events)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("질문 파일은 나만 읽을 수 있어야 함: %v %v", info, err)
	}
	for _, s := range []*Server{srv, askServer(t, "DEV-2", askQuestionText)} {
		turn := askReload(t, s)
		q := turn.AskQuestion
		if q == nil || q.CallID != "call_ask_1" || q.Text != askQuestionText || len(q.Questions) != 2 || q.Questions[1].Options[0] != "절, 신사" {
			t.Fatalf("질문이 되돌아와야 함: %+v", q)
		}
		if turn.ModelText != askIntroText+askQuestionText {
			t.Fatalf("글이 처음 받은 것과 같아야 함: %q", turn.ModelText)
		}
	}

	srv = askServer(t, "DEV-3", askQuestionText)
	req := httptest.NewRequest(http.MethodDelete, "/v1/conversations/c_1", nil)
	req.SetPathValue("id", "c_1")
	srv.handleDeleteConversation(httptest.NewRecorder(), req)
	if left, _ := os.ReadFile(file); bytes.Contains(left, []byte("c_1")) {
		t.Fatalf("지운 대화의 질문이 남음: %s", left)
	}
}

func TestAskQuestionNeedsTextAfterTheCall(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	events := askStream(askServer(t, "DEV-1", ""), `{"text":"물어봐 줘"}`)
	if strings.Contains(events, `"ask_question":{`) || !strings.Contains(events, `"awaiting_input":true`) {
		t.Fatalf("질문이 오기 전에 끊기면 앞의 목록을 질문으로 읽지 말고 기다린다고만 알려야 함: %s", events)
	}
}

// 카드 주소를 지우면 앞의 빈 줄도 줄어든다. 도구를 부를 때 주소가 덜 와 있었으면 그 글이 마지막 글보다 길 수 있다.
func TestAskQuestionAfterARemovedActionCard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const url = "http://googleusercontent.com/action_card_content/card"
	const intro = "교토 소개\n\n\n\n\n\n1. 수도였다\n- 794년부터\n- 1868년까지\n\n"
	events := askStream(askServerWith(t, "DEV-1",
		askAnswerState(2, intro+url, proto.CompletenessPartial),
		askAnswerState(2, intro+url+"_123"+askQuestionText, proto.CompletenessComplete)), `{"text":"물어봐 줘"}`)
	var done proto.ChatStreamChunk
	last := events[strings.LastIndex(events, "data: ")+len("data: "):]
	if err := json.Unmarshal([]byte(last), &done); err != nil {
		t.Fatal(err)
	}
	if done.Text != askIntroText+askQuestionText || len(done.ActionCards) != 1 {
		t.Fatalf("카드 주소만 빠져야 함: %q %+v", done.Text, done.ActionCards)
	}
	q := done.AskQuestion
	if q == nil || q.Text != askQuestionText || len(q.Questions) != 2 || q.Questions[0].Prompt != "언제 가나요?" {
		t.Fatalf("질문이 온전해야 함: %+v", q)
	}
}

func TestAskQuestionInTemporaryChatNeverTouchesDisk(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv := askServer(t, "DEV-1", askQuestionText)
	if events := askStream(srv, `{"text":"물어봐 줘","temporary":true}`); !strings.Contains(events, `"ask_question":{`) {
		t.Fatalf("임시 대화에도 카드는 떠야 함: %s", events)
	}
	dir, _ := config.ConfigDir()
	if _, err := os.Stat(filepath.Join(dir, askQuestionsFile)); !os.IsNotExist(err) {
		t.Fatalf("임시 대화의 질문이 디스크에 남음: %v", err)
	}
}

// 질문 파일이 깨져도 데몬은 뜨고, 대화는 열리고, 다음 질문부터 다시 남는다.
func TestBrokenAskQuestionFileDoesNotBlockChats(t *testing.T) {
	for _, broken := range []string{"", "\x00\xff", "null", "{}", `"x"`, `[null, 3, {"conversation_id":7}]`,
		`[{"conversation_id":"c_1","request_id":"r_1","question":"x"}]`,
		`[{"conversation_id":"c_1","request_id":"r_1","question":null}]`,
		`[{"conversation_id":"c_1","request_id":"r_1","question":{"questions":3}}`} {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		dir, _ := config.ConfigDir()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, askQuestionsFile), []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		srv := askServer(t, "DEV-1", askQuestionText)
		if turn := askReload(t, srv); turn.ModelText != askIntroText {
			t.Errorf("%q: 대화가 그대로 열려야 함: %+v", broken, turn)
		}
		askStream(srv, `{"text":"물어봐 줘"}`)
		if turn := askReload(t, askServer(t, "DEV-2", askQuestionText)); turn.AskQuestion == nil || len(turn.AskQuestion.Questions) != 2 {
			t.Errorf("%q: 새 질문은 다시 남아야 함: %+v", broken, turn.AskQuestion)
		}
	}
}

func TestStoredAskQuestionsKeepNewestAndTolerateBrokenFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, askQuestionsFile), []byte(`[{"conversation_id":"c_0","request_id":"r_0"},{"conv`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &WorkspaceStore{dir: dir}
	st.load()
	attached := func(conv, req string, aborted bool) bool {
		turns := []proto.ConversationTurn{{RequestID: req, Aborted: aborted}}
		st.AttachAskQuestions(conv, turns)
		return turns[0].AskQuestion != nil
	}
	if attached("c_0", "r_0", false) {
		t.Fatal("깨진 파일에서 질문을 만들면 안 됨")
	}
	for i := range maxStoredAskQuestions + 5 {
		st.SaveAskQuestion(fmt.Sprintf("c_%d", i), fmt.Sprintf("r_%d", i), &proto.AskQuestionPrompt{Text: "질문"})
	}
	last := maxStoredAskQuestions + 4
	st.SaveAskQuestion(fmt.Sprintf("c_%d", last), fmt.Sprintf("r_%d", last), &proto.AskQuestionPrompt{Text: "같은 턴"})
	if n := len(st.askQuestions); n != maxStoredAskQuestions {
		t.Fatalf("같은 턴은 하나로, 모두 %d개까지: %d", maxStoredAskQuestions, n)
	}
	if attached("c_4", "r_4", false) || !attached("c_5", "r_5", false) {
		t.Fatal("오래된 것부터 버려야 함")
	}
	if attached("c_5", "r_6", false) || attached("c_6", "r_5", false) || attached("c_5", "r_5", true) {
		t.Fatal("다른 턴·다른 대화·멈춘 턴에는 붙이면 안 됨")
	}
}

func TestAskQuestionSavedAfterClientDisconnectsMidStream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	ids := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_1"); b.AppendString(2, "r_1") })
	frameOf := func(num uint32, body []byte) []byte {
		return robin.FrameGRPC(askMessage(func(b *proto.Builder) {
			b.AppendMessage(1003, askMessage(func(s *proto.Builder) {
				s.AppendMessage(1, askMessage(func(c *proto.Builder) { c.AppendMessage(num, body) }))
			}))
		}))
	}
	turns := robin.FrameGRPC(askMessage(func(b *proto.Builder) {
		b.AppendMessage(1, askMessage(func(turn *proto.Builder) {
			turn.AppendMessage(1, ids)
			turn.AppendMessage(4, askMessage(func(saved *proto.Builder) {
				saved.AppendMessage(1, askAnswer(2, askIntroText))
				saved.AppendMessage(5, askStatus(false))
				saved.AppendMessage(5, askStatus(true))
			}))
		}))
	}))

	firstSent := make(chan struct{})
	releaseTail := make(chan struct{})
	streamDone := make(chan struct{})

	dir := os.Getenv("XDG_CONFIG_HOME")
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == robin.PathListConversationTurns {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
				Body:       io.NopCloser(bytes.NewReader(turns)),
			}, nil
		}
		if req.URL.Path != robin.PathProcessQuery {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
				Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
			}, nil
		}
		pr, pw := io.Pipe()
		go func() {
			defer close(streamDone)
			defer pw.Close()
			_, _ = pw.Write(frameOf(2, ids))
			_, _ = pw.Write(frameOf(1, askAnswer(2, askIntroText)))
			close(firstSent)
			select {
			case <-releaseTail:
			case <-req.Context().Done():
				return
			}
			_, _ = pw.Write(frameOf(6, askStatus(false)))
			_, _ = pw.Write(frameOf(6, askStatus(true)))
			_, _ = pw.Write(frameOf(1, askAnswer(2, askIntroText+askQuestionText)))
		}()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
			Body:       pr,
		}, nil
	}), nil)
	t.Setenv("XDG_CONFIG_HOME", dir)

	srv := NewServer(&config.Config{DeviceID: "DEV-DETACH"}, cli, filepath.Join(t.TempDir(), "s.sock"))

	reqCtx, cancelReq := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"물어봐 줘"}`)).WithContext(reqCtx)
	rec := httptest.NewRecorder()
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		srv.handleChatStream(rec, req)
	}()

	<-firstSent
	cancelReq()

	select {
	case <-handlerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleChatStream did not return promptly after client disconnect")
	}

	close(releaseTail)

	select {
	case <-streamDone:
	case <-time.After(2 * time.Second):
		t.Fatal("background stream did not finish draining")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		turn := askReload(t, srv)
		if turn.AskQuestion != nil {
			if turn.AskQuestion.CallID != "call_ask_1" || len(turn.AskQuestion.Questions) != 2 {
				t.Fatalf("unexpected saved ask_question: %+v", turn.AskQuestion)
			}
			if turn.ModelText != askIntroText+askQuestionText {
				t.Fatalf("unexpected model text after reload: %q", turn.ModelText)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("ask_question was not saved after mid-stream client disconnect: %+v", turn)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type sseSignalRecorder struct {
	mu       sync.Mutex
	header   http.Header
	code     int
	buf      bytes.Buffer
	watch    string
	signaled bool
	hitCh    chan struct{}
}

func newSSESignalRecorder(watch string) *sseSignalRecorder {
	return &sseSignalRecorder{
		header: make(http.Header),
		watch:  watch,
		hitCh:  make(chan struct{}),
	}
}

func (r *sseSignalRecorder) Header() http.Header { return r.header }
func (r *sseSignalRecorder) WriteHeader(code int) {
	r.mu.Lock()
	r.code = code
	r.mu.Unlock()
}
func (r *sseSignalRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n, err := r.buf.Write(p)
	if !r.signaled && r.watch != "" && strings.Contains(r.buf.String(), r.watch) {
		r.signaled = true
		close(r.hitCh)
	}
	return n, err
}
func (r *sseSignalRecorder) Flush() {}
func (r *sseSignalRecorder) body() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

func askStreamFrame(num uint32, body []byte) []byte {
	return robin.FrameGRPC(askMessage(func(b *proto.Builder) {
		b.AppendMessage(1003, askMessage(func(s *proto.Builder) {
			s.AppendMessage(1, askMessage(func(c *proto.Builder) { c.AppendMessage(num, body) }))
		}))
	}))
}

func waitActiveStreamsZero(t *testing.T, srv *Server) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		srv.streamsMu.Lock()
		n := len(srv.activeStreams)
		srv.streamsMu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected activeStreams to drain to 0, still has %d", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestChatAbortCancelsDetachedStreamAndTempCancelsOnDisconnect(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	ids := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_1"); b.AppendString(2, "r_1") })
	idFrame := askStreamFrame(2, ids)

	for _, tc := range []struct {
		name      string
		body      string
		callAbort bool
	}{
		{name: "detached_abort", body: `{"text":"hi"}`, callAbort: true},
		{name: "temporary_disconnect", body: `{"text":"hi","temporary":true}`, callAbort: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstreamCanceled := make(chan struct{})

			dir := os.Getenv("XDG_CONFIG_HOME")
			cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != robin.PathProcessQuery {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
						Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
					}, nil
				}
				pr, pw := io.Pipe()
				go func() {
					_, _ = pw.Write(idFrame)
					<-req.Context().Done()
					close(upstreamCanceled)
					_ = pw.CloseWithError(req.Context().Err())
				}()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
					Body:       pr,
				}, nil
			}), nil)
			t.Setenv("XDG_CONFIG_HOME", dir)

			srv := NewServer(&config.Config{DeviceID: "DEV-ABORT"}, cli, filepath.Join(t.TempDir(), "s.sock"))

			rec := newSSESignalRecorder(`"request_id":"r_1"`)
			reqCtx, cancelReq := context.WithCancel(context.Background())
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(tc.body)).WithContext(reqCtx)
			handlerDone := make(chan struct{})
			go func() {
				defer close(handlerDone)
				srv.handleChatStream(rec, req)
			}()

			select {
			case <-rec.hitCh:
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for IDs chunk in %s", tc.name)
			}
			cancelReq()
			select {
			case <-handlerDone:
			case <-time.After(2 * time.Second):
				t.Fatalf("handleChatStream did not return after disconnect in %s", tc.name)
			}

			if tc.callAbort {
				select {
				case <-upstreamCanceled:
					t.Fatal("detached stream was canceled before /v1/chat/abort")
				case <-time.After(30 * time.Millisecond):
				}
				abortReq := httptest.NewRequest(http.MethodPost, "/v1/chat/abort", strings.NewReader(`{"conversation_id":"c_1","request_id":"r_1"}`))
				srv.handleChatAbort(httptest.NewRecorder(), abortReq)
			}

			select {
			case <-upstreamCanceled:
			case <-time.After(2 * time.Second):
				t.Fatalf("expected upstream ProcessQuery context to be canceled for %s", tc.name)
			}
			waitActiveStreamsZero(t, srv)
		})
	}
}

func TestDisconnectBeforeBothIDsCancelsUpstream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	convOnlyIDs := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_1") })
	convOnlyFrame := askStreamFrame(2, convOnlyIDs)

	for _, tc := range []struct {
		name      string
		sendFrame []byte
		watch     string
	}{
		{name: "before_any_frame"},
		{name: "only_conversation_id_without_request_id", sendFrame: convOnlyFrame, watch: `"conversation_id":"c_1"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstreamEntered := make(chan struct{})
			upstreamCanceled := make(chan struct{})

			dir := os.Getenv("XDG_CONFIG_HOME")
			cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != robin.PathProcessQuery {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
						Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
					}, nil
				}
				pr, pw := io.Pipe()
				go func() {
					close(upstreamEntered)
					if len(tc.sendFrame) > 0 {
						_, _ = pw.Write(tc.sendFrame)
					}
					<-req.Context().Done()
					close(upstreamCanceled)
					_ = pw.CloseWithError(req.Context().Err())
				}()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
					Body:       pr,
				}, nil
			}), nil)
			t.Setenv("XDG_CONFIG_HOME", dir)

			srv := NewServer(&config.Config{DeviceID: "DEV-EARLY"}, cli, filepath.Join(t.TempDir(), "s.sock"))

			rec := newSSESignalRecorder(tc.watch)
			reqCtx, cancelReq := context.WithCancel(context.Background())
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"hi"}`)).WithContext(reqCtx)
			handlerDone := make(chan struct{})
			go func() {
				defer close(handlerDone)
				srv.handleChatStream(rec, req)
			}()

			select {
			case <-upstreamEntered:
			case <-time.After(2 * time.Second):
				t.Fatal("upstream ProcessQuery did not start")
			}
			if tc.watch != "" {
				select {
				case <-rec.hitCh:
				case <-time.After(2 * time.Second):
					t.Fatal("timed out waiting for partial ID chunk")
				}
			}

			cancelReq()
			select {
			case <-handlerDone:
			case <-time.After(2 * time.Second):
				t.Fatal("handleChatStream did not return promptly on early disconnect")
			}
			select {
			case <-upstreamCanceled:
			case <-time.After(2 * time.Second):
				t.Fatalf("expected upstream context to cancel on early disconnect (%s)", tc.name)
			}
			waitActiveStreamsZero(t, srv)
		})
	}
}

type panicAfterBytesReader struct {
	data     []byte
	sent     bool
	onBefore func()
}

func (r *panicAfterBytesReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		n := copy(p, r.data)
		return n, nil
	}
	if r.onBefore != nil {
		r.onBefore()
	}
	panic("simulated stream panic")
}

func (r *panicAfterBytesReader) Close() error { return nil }

func TestChatStreamPanicRecoversAndCleansUp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	ids := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_panic"); b.AppendString(2, "r_panic") })
	idFrame := askStreamFrame(2, ids)

	var srv *Server
	dir := os.Getenv("XDG_CONFIG_HOME")
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != robin.PathProcessQuery {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
				Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
			Body: &panicAfterBytesReader{
				data: idFrame,
				onBefore: func() {
					srv.OpenSubagentCard("c_panic", "sub_panic", "helper", false)
				},
			},
		}, nil
	}), nil)
	t.Setenv("XDG_CONFIG_HOME", dir)

	srv = NewServer(&config.Config{DeviceID: "DEV-PANIC"}, cli, filepath.Join(t.TempDir(), "s.sock"))

	rec := newSSESignalRecorder("")
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"hi"}`))
	srv.handleChatStream(rec, req)

	body := rec.body()
	if !strings.Contains(body, "event: error\n") || !strings.Contains(body, `"internal error"`) {
		t.Fatalf("expected SSE error event after panic recovery, got: %q", body)
	}
	waitActiveStreamsZero(t, srv)
	srv.cards.mu.Lock()
	liveCards := len(srv.cards.live)
	srv.cards.mu.Unlock()
	if liveCards != 0 {
		t.Fatalf("expected subagent card stream to be closed after panic, live=%d", liveCards)
	}
}

func TestDeleteConversationCancelsDetachedStreamWithoutSavingAskQuestion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	ids := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_1"); b.AppendString(2, "r_1") })
	turns := robin.FrameGRPC(askMessage(func(b *proto.Builder) {
		b.AppendMessage(1, askMessage(func(turn *proto.Builder) {
			turn.AppendMessage(1, ids)
			turn.AppendMessage(4, askMessage(func(saved *proto.Builder) {
				saved.AppendMessage(1, askAnswer(2, askIntroText))
				saved.AppendMessage(5, askStatus(false))
				saved.AppendMessage(5, askStatus(true))
			}))
		}))
	}))

	questionIngested := make(chan struct{})
	upstreamCanceled := make(chan struct{})
	streamDone := make(chan struct{})

	dir := os.Getenv("XDG_CONFIG_HOME")
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == robin.PathListConversationTurns {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
				Body:       io.NopCloser(bytes.NewReader(turns)),
			}, nil
		}
		if req.URL.Path != robin.PathProcessQuery {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
				Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
			}, nil
		}
		pr, pw := io.Pipe()
		go func() {
			defer close(streamDone)
			_, _ = pw.Write(askStreamFrame(2, ids))
			_, _ = pw.Write(askStreamFrame(1, askAnswer(2, askIntroText)))
			_, _ = pw.Write(askStreamFrame(6, askStatus(false)))
			_, _ = pw.Write(askStreamFrame(6, askStatus(true)))
			_, _ = pw.Write(askStreamFrame(1, askAnswer(2, askIntroText+askQuestionText)))
			_, _ = pw.Write(askStreamFrame(2, ids))
			close(questionIngested)
			<-req.Context().Done()
			close(upstreamCanceled)
			_ = pw.CloseWithError(req.Context().Err())
		}()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
			Body:       pr,
		}, nil
	}), nil)
	t.Setenv("XDG_CONFIG_HOME", dir)

	srv := NewServer(&config.Config{DeviceID: "DEV-DEL"}, cli, filepath.Join(t.TempDir(), "s.sock"))

	rec := newSSESignalRecorder(`"request_id":"r_1"`)
	reqCtx, cancelReq := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"물어봐 줘"}`)).WithContext(reqCtx)
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		srv.handleChatStream(rec, req)
	}()

	select {
	case <-rec.hitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for IDs chunk")
	}
	cancelReq()
	select {
	case <-handlerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleChatStream did not return after disconnect")
	}

	select {
	case <-questionIngested:
	case <-time.After(2 * time.Second):
		t.Fatal("detached stream did not ingest question frame")
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/v1/conversations/c_1", nil)
	delReq.SetPathValue("id", "c_1")
	delRec := httptest.NewRecorder()
	srv.handleDeleteConversation(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from handleDeleteConversation, got %d: %s", delRec.Code, delRec.Body.String())
	}

	select {
	case <-upstreamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("deleting conversation did not cancel its detached stream")
	}
	select {
	case <-streamDone:
	case <-time.After(2 * time.Second):
		t.Fatal("detached stream goroutine did not exit")
	}
	waitActiveStreamsZero(t, srv)

	if turn := askReload(t, srv); turn.AskQuestion != nil {
		t.Fatalf("expected ask_question not to be saved for deleted conversation, got: %+v", turn.AskQuestion)
	}
}

func TestDetachedStreamTimeoutCancelsUpstream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	ids := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_timeout"); b.AppendString(2, "r_timeout") })
	idFrame := askStreamFrame(2, ids)

	upstreamCanceled := make(chan struct{})
	dir := os.Getenv("XDG_CONFIG_HOME")
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != robin.PathProcessQuery {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
				Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
			}, nil
		}
		pr, pw := io.Pipe()
		go func() {
			_, _ = pw.Write(idFrame)
			<-req.Context().Done()
			close(upstreamCanceled)
			_ = pw.CloseWithError(req.Context().Err())
		}()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
			Body:       pr,
		}, nil
	}), nil)
	t.Setenv("XDG_CONFIG_HOME", dir)

	srv := NewServer(&config.Config{DeviceID: "DEV-TIMEOUT"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	srv.detachedStreamLimit = 50 * time.Millisecond

	rec := newSSESignalRecorder(`"request_id":"r_timeout"`)
	reqCtx, cancelReq := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"slow"}`)).WithContext(reqCtx)
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		srv.handleChatStream(rec, req)
	}()

	select {
	case <-rec.hitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for IDs chunk")
	}
	cancelReq()
	select {
	case <-handlerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleChatStream did not return after disconnect")
	}

	select {
	case <-upstreamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("detached stream was not canceled after detachedStreamLimit")
	}
	waitActiveStreamsZero(t, srv)
}

func TestChatAbortOlderRequestIDDoesNotCancelNewerStream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	ids1 := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_1"); b.AppendString(2, "r_1") })
	ids2 := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_1"); b.AppendString(2, "r_2") })

	stream1Canceled := make(chan struct{})
	stream2Canceled := make(chan struct{})
	releaseStream2 := make(chan struct{})
	var callMu sync.Mutex
	callNum := 0

	dir := os.Getenv("XDG_CONFIG_HOME")
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != robin.PathProcessQuery {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
				Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
			}, nil
		}
		callMu.Lock()
		callNum++
		n := callNum
		callMu.Unlock()

		pr, pw := io.Pipe()
		go func() {
			if n == 1 {
				_, _ = pw.Write(askStreamFrame(2, ids1))
				<-req.Context().Done()
				close(stream1Canceled)
				_ = pw.CloseWithError(req.Context().Err())
				return
			}
			_, _ = pw.Write(askStreamFrame(2, ids2))
			select {
			case <-releaseStream2:
				_, _ = pw.Write(askStreamFrame(1, askAnswerState(2, "newer reply", proto.CompletenessComplete)))
				_ = pw.Close()
			case <-req.Context().Done():
				close(stream2Canceled)
				_ = pw.CloseWithError(req.Context().Err())
			}
		}()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
			Body:       pr,
		}, nil
	}), nil)
	t.Setenv("XDG_CONFIG_HOME", dir)

	srv := NewServer(&config.Config{DeviceID: "DEV-SCOPE"}, cli, filepath.Join(t.TempDir(), "s.sock"))

	rec1 := newSSESignalRecorder(`"request_id":"r_1"`)
	req1Ctx, cancelReq1 := context.WithCancel(context.Background())
	req1 := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"first","conversation_id":"c_1"}`)).WithContext(req1Ctx)
	handler1Done := make(chan struct{})
	go func() {
		defer close(handler1Done)
		srv.handleChatStream(rec1, req1)
	}()
	select {
	case <-rec1.hitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream 1 IDs")
	}
	cancelReq1()
	<-handler1Done

	rec2 := newSSESignalRecorder(`"request_id":"r_2"`)
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"second","conversation_id":"c_1"}`))
	handler2Done := make(chan struct{})
	go func() {
		defer close(handler2Done)
		srv.handleChatStream(rec2, req2)
	}()
	select {
	case <-rec2.hitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stream 2 IDs")
	}

	abortReq := httptest.NewRequest(http.MethodPost, "/v1/chat/abort", strings.NewReader(`{"conversation_id":"c_1","request_id":"r_1"}`))
	srv.handleChatAbort(httptest.NewRecorder(), abortReq)

	select {
	case <-stream1Canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected abort for r_1 to cancel stream 1")
	}
	select {
	case <-stream2Canceled:
		t.Fatal("abort for older r_1 canceled newer stream r_2")
	case <-time.After(40 * time.Millisecond):
	}

	close(releaseStream2)
	select {
	case <-handler2Done:
	case <-time.After(2 * time.Second):
		t.Fatal("newer stream did not finish cleanly")
	}
	if !strings.Contains(rec2.body(), "event: done\n") || !strings.Contains(rec2.body(), "newer reply") {
		t.Fatalf("expected newer stream to complete normally, got: %q", rec2.body())
	}
	waitActiveStreamsZero(t, srv)
}
