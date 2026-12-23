package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/localapi"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

// fakeCards는 카드에 적힌 일을 차례대로 모은다.
type fakeCards struct {
	mu     sync.Mutex
	log    []string
	temp   string
	onDone func() // 카드가 끝나기 직전에 부른다
}

func (f *fakeCards) add(line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, line)
}

func (f *fakeCards) lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}

func (f *fakeCards) OpenSubagentCard(parent, child, title string, restart bool) {
	f.add(fmt.Sprintf("open %s>%s %q restart=%v", parent, child, title, restart))
}

func (f *fakeCards) UpdateSubagentCard(act proto.SubagentActivity) {
	if act.Completed && f.onDone != nil {
		f.onDone()
	}
	f.add(fmt.Sprintf("%s done=%v outcome=%q status=%q summary=%q tools=%d", act.ConversationID, act.Completed, act.Outcome, act.StatusText, act.Summary, len(act.ToolActivities)))
}

func (f *fakeCards) IsTemporaryConversation(convID string) bool { return convID == f.temp }

func newCardTestDaemon(t *testing.T) (*Daemon, *fakeWorkers, *fakeCards) {
	t.Helper()
	d := newTestLocalAgentDaemon(t, nil)
	cards := &fakeCards{temp: "c_temporary"}
	d.agentCards = cards
	return d, newFakeWorkers(d), cards
}

func wantCards(t *testing.T, cards *fakeCards, want ...string) {
	t.Helper()
	if got := cards.lines(); !slices.Equal(got, want) {
		t.Fatalf("카드에 적힌 일이 다름\n got: %s\nwant: %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
}

func TestLocalAgentCardFollowsTheWork(t *testing.T) {
	d, f, cards := newCardTestDaemon(t)
	close(f.finishCh("quick"))
	if _, err := delegate(d, time.Second, tools.LocalAgentRequest{Prompt: "quick", Title: "빠른 일"}); err != nil {
		t.Fatal(err)
	}
	// 부모가 답을 받았을 때는 카드도 이미 끝나 있어야 한다.
	wantCards(t, cards,
		`open c_parent>c_quick "빠른 일" restart=false`,
		`c_quick done=false outcome="" status="working" summary="" tools=0`,
		`c_quick done=false outcome="" status="working" summary="" tools=0`,
		`c_quick done=true outcome="" status="working" summary="answer of quick" tools=0`,
	)
}

func TestLocalAgentCardShowsStopAndFailure(t *testing.T) {
	d, _, cards := newCardTestDaemon(t)
	if _, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "long"}); err != nil {
		t.Fatal(err)
	}
	if err := d.StopLocalAgents(t.Context(), "c_parent"); err != nil {
		t.Fatal(err)
	}
	if got := cards.lines(); got[len(got)-1] != `c_long done=true outcome="stopped" status="" summary="" tools=0` {
		t.Fatalf("멈추기가 끝나면 카드도 멈춤이어야 함: %v", got)
	}

	d.streamQueryFn = func(_ context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		_ = onChunk(proto.ChatStreamChunk{ConversationID: "c_bad", RequestID: "r_bad"})
		return nil, errors.New("서버가 거절함")
	}
	if _, err := delegate(d, time.Second, tools.LocalAgentRequest{Prompt: "bad"}); err == nil {
		t.Fatal("오류가 와야 함")
	}
	if got := cards.lines(); got[len(got)-1] != `c_bad done=true outcome="failed" status="서버가 거절함" summary="" tools=0` {
		t.Fatalf("실패한 까닭이 카드에 있어야 함: %v", got)
	}
}

func TestLocalAgentCardAfterADaemonRestart(t *testing.T) {
	d, f, cards := newCardTestDaemon(t)
	serveCtx, stopDaemon := context.WithCancel(context.Background())
	d.setServeCtx(serveCtx)
	broken := make(chan struct{})
	stream := d.streamQueryFn
	d.streamQueryFn = func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		defer close(broken)
		_, err := stream(ctx, params, onChunk)
		return nil, fmt.Errorf("프레임 수신 오류: %v", err) // 진짜 오류처럼 취소였다는 표시를 잃는다
	}
	if _, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "night"}); err != nil {
		t.Fatal(err)
	}
	stopDaemon()
	<-broken
	waitUntil(t, "따라가기 끝", func() bool { return d.runningLocalAgents() == 0 })
	for _, line := range cards.lines() {
		if strings.Contains(line, "done=true") {
			t.Fatalf("데몬이 꺼진 것이지 도우미가 끝난 것이 아님: %v", cards.lines())
		}
	}
	if len(f.abortedList()) != 0 {
		t.Fatal("데몬이 꺼진다고 도우미를 멈추면 안 됨")
	}

	d, _, cards = newCardTestDaemon(t)
	d.listTurnsFn = func(_ context.Context, id string, _ int32, _ string) (*proto.ListConversationTurnsResult, error) {
		return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{{
			RequestID: "r_night", ModelText: "answer for " + id, CompletenessState: proto.CompletenessComplete,
			ToolActivities: []proto.RemoteToolActivity{{ID: "t", Name: "Running command"}},
		}}}, nil
	}
	d.resumeLocalAgents([]localapi.UnfinishedSubagent{{Parent: "c_parent", Child: "c_night"}})
	waitUntil(t, "다시 따라가기", func() bool { return d.runningLocalAgents() == 0 && len(cards.lines()) == 2 })
	wantCards(t, cards,
		`c_night done=false outcome="" status="" summary="" tools=1`,
		`c_night done=true outcome="" status="" summary="answer for c_night" tools=0`,
	)
}

func TestLocalAgentRefusesATemporaryChat(t *testing.T) {
	d, f, cards := newCardTestDaemon(t)
	_, err := delegate(d, time.Second, tools.LocalAgentRequest{ParentSessionID: "c_temporary", Prompt: "secret"})
	if err == nil || !strings.Contains(err.Error(), "temporary chat") {
		t.Fatalf("임시 대화의 일을 저장되는 대화로 넘기면 안 됨: %v", err)
	}
	if f.streams != 0 || len(cards.lines()) != 0 {
		t.Fatalf("아무것도 시작하지 않아야 함: streams=%d cards=%v", f.streams, cards.lines())
	}
}

func TestLocalAgentCardIsOpenedForEveryCall(t *testing.T) {
	d, f, cards := newCardTestDaemon(t)
	if _, err := delegate(d, 30*time.Millisecond, tools.LocalAgentRequest{Prompt: "job", Title: "일"}); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(20*time.Millisecond, func() { close(f.finishCh("job")) })
	if _, err := delegate(d, time.Second, tools.LocalAgentRequest{ConversationID: "c_job"}); err != nil {
		t.Fatal(err)
	}
	d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
		return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{{RequestID: "r_job"}}}, nil
	}
	d.streamQueryFn = func(_ context.Context, p proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		return &proto.ChatStreamChunk{ConversationID: p.ConversationID, RequestID: "r_job2", Text: "again", CompletenessState: proto.CompletenessComplete}, nil
	}
	if _, err := delegate(d, time.Second, tools.LocalAgentRequest{ConversationID: "c_job", Prompt: "more"}); err != nil {
		t.Fatal(err)
	}
	var opens []string
	for _, line := range cards.lines() {
		if strings.HasPrefix(line, "open ") {
			opens = append(opens, line)
		}
	}
	if want := []string{
		`open c_parent>c_job "일" restart=false`,
		`open c_parent>c_job "" restart=false`,
		`open c_parent>c_job "" restart=true`,
	}; !slices.Equal(opens, want) {
		t.Fatalf("부를 때마다 이번 턴의 카드를 열어야 함: %v", opens)
	}
}

func TestLocalAgentNewTaskAtTheMomentTheOldOneEnds(t *testing.T) {
	d, f, cards := newCardTestDaemon(t)
	second := make(chan error, 1)
	var once sync.Once
	cards.onDone = func() {
		once.Do(func() {
			d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
				return &proto.ListConversationTurnsResult{}, nil
			}
			go func() {
				_, err := delegate(d, time.Second, tools.LocalAgentRequest{ConversationID: "c_job", Prompt: "job"})
				second <- err
			}()
			time.Sleep(30 * time.Millisecond) // 새 일이 끼어들 틈을 준다
		})
	}
	close(f.finishCh("job"))
	if _, err := delegate(d, time.Second, tools.LocalAgentRequest{Prompt: "job"}); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	lines := cards.lines()
	ended := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "done=true") })
	restarted := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "restart=true") })
	if ended < 0 || restarted < ended {
		t.Fatalf("지난 일의 카드를 끝낸 뒤에 새 일의 카드를 열어야 함: %v", lines)
	}
}

func TestLocalAgentCardStoppedWhenStreamExitsDuringAbort(t *testing.T) {
	broken := fmt.Errorf("gRPC 오류 (status=1, msg=canceled)")
	for _, tc := range []struct {
		name   string
		final  *proto.ChatStreamChunk
		stream error
	}{
		{"cancel error", nil, broken},
		{"partial text", &proto.ChatStreamChunk{ConversationID: "c_race", RequestID: "r_race", Text: "partial answer"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _, cards := newCardTestDaemon(t)
			abortStarted := make(chan struct{})
			streamExited := make(chan struct{})
			d.streamQueryFn = func(_ context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
				_ = onChunk(proto.ChatStreamChunk{ConversationID: "c_race", RequestID: "r_race", StatusText: "working"})
				<-abortStarted
				defer close(streamExited)
				return tc.final, tc.stream
			}
			d.abortTurnFn = func(context.Context, string, string) error {
				close(abortStarted)
				<-streamExited
				return nil
			}
			type answer struct {
				res tools.LocalAgentResult
				err error
			}
			waiting := make(chan answer, 1)
			go func() {
				res, err := delegate(d, 5*time.Second, tools.LocalAgentRequest{Prompt: "race"})
				waiting <- answer{res, err}
			}()
			waitUntil(t, "번호 기록", func() bool {
				d.localAgentMu.Lock()
				defer d.localAgentMu.Unlock()
				for run := range d.localAgents {
					if run.child == "c_race" && run.requestID == "r_race" {
						return true
					}
				}
				return false
			})
			if err := d.StopLocalAgents(t.Context(), "c_parent"); err != nil {
				t.Fatalf("StopLocalAgents 실패: %v", err)
			}
			select {
			case a := <-waiting:
				if !errors.Is(a.err, errLocalAgentStopped) {
					t.Fatalf("기다리던 호출 오류=%v, want %v", a.err, errLocalAgentStopped)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("기다리던 호출이 끝나지 않음")
			}
			lines := cards.lines()
			if len(lines) == 0 || lines[len(lines)-1] != `c_race done=true outcome="stopped" status="" summary="" tools=0` {
				t.Fatalf("카드가 멈춤으로 끝나야 함: %v", lines)
			}
		})
	}
}

func TestLocalAgentThatEndsWithoutAnAnswerFails(t *testing.T) {
	d, _, cards := newCardTestDaemon(t)
	d.streamQueryFn = func(_ context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
		last := proto.ChatStreamChunk{ConversationID: "c_silent", RequestID: "r_silent"}
		_ = onChunk(last)
		return &last, nil
	}
	polls := 0
	d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
		turn := proto.ConversationTurn{RequestID: "r_silent", CompletenessState: proto.CompletenessPartial}
		if polls++; polls > 3 { // 도는 동안의 빈 글은 끝난 것이 아니다
			turn.CompletenessState = proto.CompletenessComplete
		}
		return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{turn}}, nil
	}
	_, err := delegate(d, 3*time.Second, tools.LocalAgentRequest{Prompt: "job"})
	if !errors.Is(err, errLocalAgentSilent) || polls <= 3 {
		t.Fatalf("글 없이 끝난 일은 실패로 끝나야 함: err=%v polls=%d", err, polls)
	}
	if d.runningLocalAgents() != 0 || len(d.getLocalAgentSem()) != 0 {
		t.Fatal("끝난 도우미가 자리를 잡고 있음")
	}
	if got := cards.lines(); !strings.HasPrefix(got[len(got)-1], `c_silent done=true outcome="failed"`) {
		t.Fatalf("카드도 끝나야 함: %v", got)
	}
}

// 도우미가 질문을 하면 거기서 멈춘다. 자리를 내주고, 부모와 그 카드에 질문이 보여야 한다.
func TestLocalAgentThatAsksGivesItsSeatBack(t *testing.T) {
	const question = "어느 폴더인가요?\n1. work\n2. home"
	broken := fmt.Errorf("ProcessQuery 프레임 수신 오류: %w", io.ErrUnexpectedEOF)
	for _, tc := range []struct {
		name, text, saved string
		err               error
		want              string
	}{
		{"스트림으로 질문을 받음", "먼저 여쭐게요.\n\n" + question, "먼저 여쭐게요.", nil, question},
		{"질문을 받은 뒤 끊김", "먼저 여쭐게요.\n\n" + question, "먼저 여쭐게요.", broken, question},
		{"질문이 오기 전에 끊김", "", "", broken, "waiting for an answer to a question: 폴더 확인"},
	} {
		d, _, cards := newCardTestDaemon(t)
		d.streamQueryFn = func(_ context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			last := proto.ChatStreamChunk{ConversationID: "c_ask", RequestID: "r_ask", Text: tc.text, AwaitingInput: true, CompletenessState: proto.CompletenessPartial}
			_ = onChunk(last)
			return &last, tc.err
		}
		d.listTurnsFn = func(context.Context, string, int32, string) (*proto.ListConversationTurnsResult, error) {
			return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{{
				RequestID: "r_ask", ModelText: tc.saved, AwaitingInput: true, CompletenessState: proto.CompletenessPartial,
				ToolActivities: []proto.RemoteToolActivity{{ID: "call", ToolName: "ask_question", Explanation: "폴더 확인"}},
			}}}, nil
		}
		res, err := delegate(d, time.Second, tools.LocalAgentRequest{Prompt: "job"})
		if err != nil || res.StillRunning || !res.AwaitingInput || !strings.Contains(res.Text, tc.want) {
			t.Fatalf("%s: 질문이 부모에게 가야 함: %+v err=%v", tc.name, res, err)
		}
		if d.runningLocalAgents() != 0 || len(d.getLocalAgentSem()) != 0 {
			t.Fatalf("%s: 답을 기다리는 도우미가 자리를 잡고 있음", tc.name)
		}
		if got := cards.lines(); !strings.HasPrefix(got[len(got)-1], "c_ask done=true") || !strings.Contains(got[len(got)-1], "폴더") {
			t.Fatalf("%s: 끝난 카드에 질문이 보여야 함: %v", tc.name, got)
		}
	}
}
