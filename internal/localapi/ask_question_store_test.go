package localapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func askAnswer(num uint32, text string) []byte {
	return askMessage(func(b *proto.Builder) {
		b.AppendString(1, "rc_1")
		b.AppendMessage(num, askMessage(func(dt *proto.Builder) { dt.AppendString(1, text) }))
	})
}

// askServer는 실서버처럼 답한다: 앞의 글 → 도구 호출 → 대기 → 질문이 붙은 글. 저장된 턴에는 앞의 글만 남는다.
func askServer(t *testing.T, name, question string) *Server {
	ids := askMessage(func(b *proto.Builder) { b.AppendString(1, "c_1"); b.AppendString(2, "r_1") })
	var stream []byte
	for _, part := range []struct {
		num  uint32
		body []byte
	}{{2, ids}, {1, askAnswer(2, askIntroText)}, {6, askStatus(false)}, {6, askStatus(true)}, {1, askAnswer(2, askIntroText+question)}} {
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
