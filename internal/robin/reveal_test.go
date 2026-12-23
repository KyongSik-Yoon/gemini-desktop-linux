package robin

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
)

func answerTurn(id, text string) []byte {
	dt := proto.NewBuilder()
	dt.AppendString(1, text)
	mr := proto.NewBuilder()
	mr.AppendString(1, id)
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendString(4, text)
	mr.AppendInt32(19, proto.CompletenessComplete)
	saved := proto.NewBuilder()
	saved.AppendMessage(1, mr.Bytes())
	ids := proto.NewBuilder()
	ids.AppendString(1, "c_1")
	ids.AppendString(2, "r_"+id)
	turn := proto.NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(4, saved.Bytes())
	list := proto.NewBuilder()
	list.AppendMessage(1, turn.Bytes())
	return list.Bytes()
}

func TestListConversationTurnsReadsHiddenAnswersOnce(t *testing.T) {
	const hidden = "가\n\nhttp://googleusercontent.com/lmdx_content/Ab1\n\n나"
	const full = "가\n\n<TemplateWidget header_title=\"표\">x</TemplateWidget>\n\n나"
	list := append(answerTurn("rc_card", hidden), answerTurn("rc_plain", "그냥 글")...)
	var reads atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	cli := &Client{
		cfg:     &config.Config{DeviceID: "DEV-1", Locale: "ko-KR"},
		authMgr: newTestAuthManager(t),
		h2Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			header := http.Header{"Content-Type": []string{"application/grpc"}, "Grpc-Status": []string{"0"}}
			body := list
			if strings.HasSuffix(req.URL.Path, "/GetConversationTurn") {
				reads.Add(1)
				body = answerTurn("rc_card", full)
				if fail.Load() {
					header.Set("Grpc-Status", "3")
				}
			}
			return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(bytes.NewReader(FrameGRPC(body)))}, nil
		})},
	}
	read := func() string {
		t.Helper()
		res, err := cli.ListConversationTurns(context.Background(), "c_1", 10, "")
		if err != nil || len(res.Turns) != 2 || res.Turns[1].ModelText != "그냥 글" {
			t.Fatalf("턴 = %+v, 오류 = %v", res, err)
		}
		return res.Turns[0].ModelText
	}

	if got := read(); strings.Contains(got, "표") || !strings.Contains(got, "나") {
		t.Fatalf("다시 읽지 못하면 가려진 답을 그대로 보여야 함: %q", got)
	}
	fail.Store(false)
	reads.Store(0)
	for range 3 {
		if got := read(); !strings.Contains(got, "**표**") {
			t.Fatalf("카드 자리가 채워지지 않음: %q", got)
		}
	}
	if reads.Load() != 1 {
		t.Fatalf("가려진 답 하나를 %d번 읽음", reads.Load())
	}
}
