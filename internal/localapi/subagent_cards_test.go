package localapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

func newTestCards(t *testing.T, latestTurn func(ctx context.Context, parent string) (string, bool)) *subagentCards {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	c := newSubagentCards(newWorkspaceStore(), latestTurn)
	c.lookupDelay = time.Millisecond
	return c
}

// cardsOf는 지난 대화를 읽을 때처럼 이 턴에 붙는 카드를 돌려준다.
func (c *subagentCards) cardsOf(parent, turn string) []proto.SubagentActivity {
	turns := []proto.ConversationTurn{{RequestID: turn}}
	c.attach(parent, turns)
	return turns[0].Subagents
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("기다렸지만 오지 않음: %s", what)
}

func grpcOK(body io.ReadCloser) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"0"}},
		Body:       body,
	}
}

func TestSubagentCardsReachTheLiveAnswerAndThePastChat(t *testing.T) {
	answer, answerEnd := io.Pipe()
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == robin.PathListConversationTurns {
			return grpcOK(io.NopCloser(strings.NewReader(string(buildListTurnsResponseGRPCFrame("c_p", "r_p", "rc_p", "질문", "둘을 읽었습니다"))))), nil
		}
		return grpcOK(answer), nil
	}), nil)
	cfg := &config.Config{DeviceID: "TEST-DEV-CARDS"}
	srv := NewServer(cfg, cli, filepath.Join(t.TempDir(), "s.sock"))
	ts := httptest.NewServer(http.HandlerFunc(srv.handleChatStream))
	defer ts.Close()

	resp, err := http.Post(ts.URL, "application/json", strings.NewReader(`{"text":"a와 b를 도우미에게 읽혀줘"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := bufio.NewReader(resp.Body)
	// next는 도우미 카드가 든 다음 이벤트를 돌려준다.
	next := func() (string, []proto.SubagentActivity) {
		t.Helper()
		for {
			ev, err := readNextSSEEvent(events)
			if err != nil {
				t.Fatalf("카드가 오기 전에 끝남: %v", err)
			}
			var chunk proto.ChatStreamChunk
			if err := json.Unmarshal([]byte(ev.Data), &chunk); err != nil {
				t.Fatalf("이벤트 %q를 읽을 수 없음: %v", ev.Data, err)
			}
			if len(chunk.Subagents) > 0 {
				return ev.Event, chunk.Subagents
			}
		}
	}

	_, _ = answerEnd.Write(buildProcessQueryGRPCFrame("c_p", "r_p", "rc_p", "", "", false))
	waitFor(t, "부모 대화 번호", func() bool {
		srv.cards.mu.Lock()
		defer srv.cards.mu.Unlock()
		return srv.cards.live["c_p"] != nil
	})
	srv.OpenSubagentCard("c_p", "c_a", "a 읽기", false)
	if ev, subs := next(); ev != "chunk" || len(subs) != 1 || subs[0].Title != "a 읽기" || subs[0].State != proto.SubagentRunning || !subs[0].Local || subs[0].Completed {
		t.Fatalf("도우미를 부르자마자 도는 카드가 와야 함: %s %+v", ev, subs)
	}
	srv.UpdateSubagentCard(proto.SubagentActivity{ConversationID: "c_a", StatusText: "파일 읽는 중", ToolActivities: []proto.RemoteToolActivity{{ID: "t1", Name: "Viewing file"}}})
	if ev, subs := next(); ev != "chunk" || len(subs) != 1 || subs[0].StatusText != "파일 읽는 중" || len(subs[0].ToolActivities) != 1 {
		t.Fatalf("부모 답이 조용해도 도우미 소식은 와야 함: %s %+v", ev, subs)
	}
	srv.OpenSubagentCard("c_p", "c_b", "b 읽기", false)
	srv.UpdateSubagentCard(proto.SubagentActivity{ConversationID: "c_a", State: proto.SubagentEnded, Completed: true, Summary: "a는 1"})
	srv.UpdateSubagentCard(proto.SubagentActivity{ConversationID: "c_b", State: proto.SubagentEnded, Completed: true, Outcome: proto.SubagentFailed, StatusText: "못 읽음"})
	_, _ = answerEnd.Write(buildProcessQueryGRPCFrame("c_p", "r_p", "rc_p", "둘을 읽었습니다", "", true))
	_ = answerEnd.Close()
	check := func(where string, subs []proto.SubagentActivity) {
		t.Helper()
		if len(subs) != 2 || subs[0].ConversationID != "c_a" || !subs[0].Completed || subs[0].Summary != "a는 1" || len(subs[0].ToolActivities) != 1 ||
			subs[1].ConversationID != "c_b" || !subs[1].Completed || subs[1].Outcome != proto.SubagentFailed {
			t.Fatalf("%s: %+v", where, subs)
		}
	}
	for {
		ev, subs := next()
		if ev == "done" {
			check("답이 끝날 때 마지막 모습이 모두 있어야 함", subs)
			break
		}
	}

	past := func(srv *Server) []proto.SubagentActivity {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/v1/conversations/c_p/turns", nil)
		req.SetPathValue("id", "c_p")
		rec := httptest.NewRecorder()
		srv.handleListTurns(rec, req)
		var res proto.ListConversationTurnsResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Turns) != 1 {
			t.Fatalf("턴 조회 실패: %d %s", rec.Code, rec.Body.String())
		}
		return res.Turns[0].Subagents
	}
	check("대화를 다시 열어도 카드가 있어야 함", past(srv))
	check("데몬을 다시 켜도 카드가 있어야 함", past(NewServer(cfg, cli, filepath.Join(t.TempDir(), "s2.sock"))))
}

func TestSubagentCardsAcrossTurns(t *testing.T) {
	c := newTestCards(t, func(context.Context, string) (string, bool) { return "", false })
	noSend := func(string, []proto.SubagentActivity) error { return nil }

	first := c.openStream(t.Context(), false, noSend)
	first.note("c_p", "")
	c.open("c_p", "c_h", "파일 정리", false) // request_id보다 먼저 열려도 나중에 채운다
	first.note("c_p", "r_1")
	c.update(proto.SubagentActivity{ConversationID: "c_h", StatusText: "옮기는 중"})
	c.open("c_p", "c_h", "", false) // 같은 턴에 결과를 찾으러 와도 카드는 하나다
	if got := first.close(); len(got) != 1 {
		t.Fatalf("한 턴에 도우미 하나면 카드도 하나여야 함: %+v", got)
	}

	// 다음 턴에 결과만 찾으러 왔다. 도우미는 아직 돌고 있다.
	second := c.openStream(t.Context(), false, noSend)
	second.note("c_p", "r_2")
	c.open("c_p", "c_h", "", false)
	if got := c.cardsOf("c_p", "r_2"); len(got) != 1 || got[0].Title != "파일 정리" || got[0].StatusText != "옮기는 중" || got[0].Completed {
		t.Fatalf("하던 모습에서 이어 가야 함: %+v", got)
	}
	c.update(proto.SubagentActivity{ConversationID: "c_h", State: proto.SubagentEnded, Completed: true, Summary: "3개 옮김"})
	second.close()
	for _, turn := range []string{"r_1", "r_2"} {
		if got := c.cardsOf("c_p", turn); len(got) != 1 || !got[0].Completed || got[0].Summary != "3개 옮김" {
			t.Fatalf("%s 카드도 끝나야 함: %+v", turn, got)
		}
	}

	// 그다음 턴에는 같은 도우미에게 새 일을 시켰다.
	third := c.openStream(t.Context(), false, noSend)
	third.note("c_p", "r_3")
	c.open("c_p", "c_h", "", true)
	if got := c.cardsOf("c_p", "r_3"); len(got) != 1 || got[0].Title != "파일 정리" || got[0].Completed || got[0].Summary != "" || got[0].State != proto.SubagentRunning {
		t.Fatalf("새 일은 빈 카드로 시작해야 함: %+v", got)
	}
	c.update(proto.SubagentActivity{ConversationID: "c_h", State: proto.SubagentEnded, Completed: true, Outcome: proto.SubagentStopped})
	if got := c.cardsOf("c_p", "r_3"); got[0].Outcome != proto.SubagentStopped {
		t.Fatalf("멈춘 도우미는 멈췄다고 보여야 함: %+v", got)
	}
	if got := c.cardsOf("c_p", "r_2"); got[0].Outcome != "" || got[0].Summary != "3개 옮김" {
		t.Fatalf("지난 턴의 카드는 그대로여야 함: %+v", got)
	}
	c.open("c_p", "c_h", "", true) // 멈춘 뒤 같은 턴에 다시 시켰다
	if got := third.close(); len(got) != 1 || got[0].Completed || got[0].Outcome != "" || got[0].State != proto.SubagentRunning {
		t.Fatalf("같은 카드가 다시 돌아야 함: %+v", got)
	}
}

func TestSubagentCardsForChatsStartedElsewhere(t *testing.T) {
	var mu sync.Mutex
	turn, asked := "", 0
	c := newTestCards(t, func(_ context.Context, parent string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		if parent != "c_phone" {
			return "r_other", true
		}
		return turn, true
	})
	setTurn := func(id string) { mu.Lock(); turn = id; mu.Unlock() }

	c.open("c_phone", "c_h", "메일 찾기", false)
	waitFor(t, "첫 물음", func() bool { mu.Lock(); defer mu.Unlock(); return asked > 0 })
	setTurn("r_1")
	waitFor(t, "턴 찾기", func() bool { return len(c.cardsOf("c_phone", "r_1")) == 1 })
	c.update(proto.SubagentActivity{ConversationID: "c_h", StatusText: "찾는 중"})
	c.open("c_phone", "c_h", "", false)
	waitFor(t, "같은 턴의 카드 합치기", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.list) == 1 })
	if got := c.cardsOf("c_phone", "r_1"); len(got) != 1 || got[0].Title != "메일 찾기" || got[0].StatusText != "찾는 중" || got[0].Completed {
		t.Fatalf("같은 턴에는 카드가 하나여야 함: %+v", got)
	}
	c.update(proto.SubagentActivity{ConversationID: "c_h", State: proto.SubagentEnded, Completed: true, Summary: "2통"})
	setTurn("r_2")
	c.open("c_phone", "c_h", "", true)
	waitFor(t, "다음 턴의 카드", func() bool { return len(c.cardsOf("c_phone", "r_2")) == 1 })
	if got := c.cardsOf("c_phone", "r_1"); len(got) != 1 || !got[0].Completed || got[0].Summary != "2통" {
		t.Fatalf("지난 턴의 카드는 그대로여야 함: %+v", got)
	}
}

func TestSubagentCardsSurviveARestart(t *testing.T) {
	c := newTestCards(t, func(context.Context, string) (string, bool) { return "r_1", true })
	for i := range maxSubagentCards - 1 { // 오래전에 끝난 카드로 거의 채워 둔다
		c.list = append(c.list, &subagentCard{Parent: "c_old", Turn: "r_old", Activity: proto.SubagentActivity{ConversationID: fmt.Sprintf("c_old%d", i), Completed: true}})
	}
	for _, child := range []string{"c_7", "c_8", "c_9"} {
		c.open("c_p", child, "일", false)
	}
	c.open("c_other", "c_9", "", false)
	waitFor(t, "턴 찾기", func() bool {
		return len(c.cardsOf("c_p", "r_1")) == 3 && len(c.cardsOf("c_other", "r_1")) == 1
	})
	acts := make([]proto.RemoteToolActivity, maxCardTools+5)
	for i := range acts {
		acts[i] = proto.RemoteToolActivity{ID: fmt.Sprint(i), Name: "Running command"}
	}
	c.update(proto.SubagentActivity{ConversationID: "c_8", Completed: true, Summary: strings.Repeat("가", maxCardTextRunes+10), ToolActivities: acts})

	s := &Server{cards: newSubagentCards(newWorkspaceStore(), nil)}
	if got, want := s.UnfinishedSubagents(), []UnfinishedSubagent{{"c_p", "c_7"}, {"c_p", "c_9"}}; !slices.Equal(got, want) {
		t.Fatalf("끝나지 않은 도우미만 하나씩 돌려줘야 함: %v", got)
	}
	if n := len(s.cards.list); n != maxSubagentCards || s.cards.list[0].Activity.ConversationID != "c_old3" {
		t.Fatalf("오래된 카드부터 버려야 함: %d장, 첫 장 %s", n, s.cards.list[0].Activity.ConversationID)
	}
	got := s.cards.cardsOf("c_p", "r_1")[1]
	if len([]rune(got.Summary)) != maxCardTextRunes+1 || len(got.ToolActivities) != maxCardTools || got.ToolActivities[maxCardTools-1].ID != acts[len(acts)-1].ID {
		t.Fatalf("긴 글과 도구 줄은 줄여서 적어야 함: summary=%d tools=%d", len([]rune(got.Summary)), len(got.ToolActivities))
	}
}

func TestTemporaryConversationIsRemembered(t *testing.T) {
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		id := "c_kept"
		if strings.Contains(string(body), "비밀") {
			id = "c_temp"
		}
		return grpcOK(io.NopCloser(strings.NewReader(string(buildProcessQueryGRPCFrame(id, "r_"+id, "rc", "네", "", true))))), nil
	}), nil)
	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-TEMP"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	for _, body := range []string{`{"text":"비밀 이야기","temporary":true}`, `{"text":"보통 이야기"}`} {
		srv.handleChatStream(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(body)))
	}
	if !srv.IsTemporaryConversation("c_temp") || srv.IsTemporaryConversation("c_kept") {
		t.Fatalf("임시 대화만 임시라고 해야 함: temp=%v kept=%v", srv.IsTemporaryConversation("c_temp"), srv.IsTemporaryConversation("c_kept"))
	}
	srv.cards.mu.Lock()
	defer srv.cards.mu.Unlock()
	if len(srv.cards.live) != 0 {
		t.Fatalf("끝난 답이 남아 있음: %v", srv.cards.live)
	}
}

func TestDeletingAChatDeletesOnlyItsLocalHelpers(t *testing.T) {
	var mu sync.Mutex
	var deleted, stopped []string
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		res := grpcOK(io.NopCloser(strings.NewReader(string(robin.FrameGRPC(nil)))))
		if req.URL.Path != robin.PathDeleteConversation {
			return res, nil
		}
		mu.Lock()
		defer mu.Unlock()
		for _, id := range []string{"c_p", "c_only", "c_shared", "c_gone", "c_stuck", "c_cloud"} {
			if strings.Contains(string(body), id) {
				deleted = append(deleted, id)
				switch id {
				case "c_gone":
					res.Header.Set("Grpc-Status", "5")
				case "c_stuck":
					res.Header.Set("Grpc-Status", "13")
				}
			}
		}
		return res, nil
	}), nil)
	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-DEL"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	srv.SetRemoteController(&fakeRemoteController{stopAgentsFn: func(parent string) error {
		mu.Lock()
		defer mu.Unlock()
		stopped = append(stopped, fmt.Sprintf("%s(지운 수 %d)", parent, len(deleted)))
		return nil
	}})
	srv.cards.lookupDelay = time.Millisecond
	srv.store.RecordSubagents("c_p", []proto.SubagentActivity{{ConversationID: "c_cloud"}})
	for _, child := range []string{"c_only", "c_shared", "c_gone", "c_stuck"} {
		srv.RecordSubagent("c_p", child, "일")
		srv.OpenSubagentCard("c_p", child, "일", false)
	}
	srv.OpenSubagentCard("c_other", "c_shared", "", false)

	req := httptest.NewRequest(http.MethodDelete, "/v1/conversations/c_p", nil)
	req.SetPathValue("id", "c_p")
	rec := httptest.NewRecorder()
	srv.handleDeleteConversation(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("삭제 실패: %d %s", rec.Code, rec.Body.String())
	}
	waitFor(t, "도우미 대화 삭제", func() bool { return !srv.IsSubagentConversation("c_stuck") })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(deleted, []string{"c_p", "c_only", "c_gone", "c_stuck"}) {
		t.Fatalf("이 대화만 쓰던 로컬 도우미만 지워야 함: %v", deleted)
	}
	if !slices.Equal(stopped, []string{"c_p(지운 수 1)"}) {
		t.Fatalf("지우기 전에 먼저 멈춰야 함: %v", stopped)
	}
	for _, id := range []string{"c_only", "c_gone", "c_shared", "c_cloud"} {
		if !srv.IsSubagentConversation(id) {
			t.Fatalf("%s 는 대화 목록에 다시 나오면 안 됨", id)
		}
	}
	if left := srv.UnfinishedSubagents(); !slices.Equal(left, []UnfinishedSubagent{{"c_other", "c_shared"}}) {
		t.Fatalf("지운 대화의 카드만 없어져야 함: %v", left)
	}
}

func TestDeletingAChatWithNoCardsStopsWorkersAndDeletesLateChildren(t *testing.T) {
	var mu sync.Mutex
	var deleted, stopped []string
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == robin.PathListConversationTurns {
			return grpcOK(io.NopCloser(strings.NewReader(string(buildListTurnsResponseGRPCFrame("c_late", "r_1", "rc", "질문", "답"))))), nil
		}
		body, _ := io.ReadAll(req.Body)
		if req.URL.Path == robin.PathDeleteConversation {
			mu.Lock()
			for _, id := range []string{"c_p", "c_late"} {
				if strings.Contains(string(body), id) {
					deleted = append(deleted, id)
				}
			}
			mu.Unlock()
		}
		return grpcOK(io.NopCloser(strings.NewReader(string(robin.FrameGRPC(nil))))), nil
	}), nil)
	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-LATE"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	srv.cards.lookupDelay = time.Millisecond
	srv.SetRemoteController(&fakeRemoteController{stopAgentsFn: func(parent string) error {
		mu.Lock()
		stopped = append(stopped, parent)
		mu.Unlock()
		srv.OpenSubagentCard(parent, "c_late", "늦게 시작", false)
		return nil
	}})

	req := httptest.NewRequest(http.MethodDelete, "/v1/conversations/c_p", nil)
	req.SetPathValue("id", "c_p")
	rec := httptest.NewRecorder()
	srv.handleDeleteConversation(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("삭제 실패: %d %s", rec.Code, rec.Body.String())
	}
	waitFor(t, "늦게 시작한 도우미 정리", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.Contains(stopped, "c_p") && slices.Contains(deleted, "c_late")
	})
	mu.Lock()
	if !slices.Equal(deleted, []string{"c_p", "c_late"}) {
		mu.Unlock()
		t.Fatalf("카드가 없어도 멈추고 늦게 생긴 도우미를 지워야 함: %v", deleted)
	}
	if !slices.Equal(stopped, []string{"c_p"}) {
		mu.Unlock()
		t.Fatalf("카드가 없어도 부모 도우미를 멈춰야 함: %v", stopped)
	}
	mu.Unlock()
	srv.cards.mu.Lock()
	left := len(srv.cards.list)
	srv.cards.mu.Unlock()
	if left != 0 {
		t.Fatalf("정리된 카드가 남음: %d", left)
	}
}

func TestDeletingAParentWithOnlySharedCardsStopsWorkersAndKeepsSharedChild(t *testing.T) {
	var mu sync.Mutex
	var deleted, stopped []string
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == robin.PathListConversationTurns {
			return grpcOK(io.NopCloser(strings.NewReader(string(buildListTurnsResponseGRPCFrame("c_shared", "r_1", "rc", "질문", "답"))))), nil
		}
		body, _ := io.ReadAll(req.Body)
		if req.URL.Path == robin.PathDeleteConversation {
			mu.Lock()
			for _, id := range []string{"c_p", "c_other", "c_shared"} {
				if strings.Contains(string(body), id) {
					deleted = append(deleted, id)
				}
			}
			mu.Unlock()
		}
		return grpcOK(io.NopCloser(strings.NewReader(string(robin.FrameGRPC(nil))))), nil
	}), nil)
	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-SHARED"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	srv.cards.lookupDelay = time.Millisecond
	srv.SetRemoteController(&fakeRemoteController{stopAgentsFn: func(parent string) error {
		mu.Lock()
		stopped = append(stopped, parent)
		mu.Unlock()
		return nil
	}})
	srv.OpenSubagentCard("c_p", "c_shared", "같이 씀", false)
	srv.OpenSubagentCard("c_other", "c_shared", "같이 씀", false)

	req := httptest.NewRequest(http.MethodDelete, "/v1/conversations/c_p", nil)
	req.SetPathValue("id", "c_p")
	rec := httptest.NewRecorder()
	srv.handleDeleteConversation(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("삭제 실패: %d %s", rec.Code, rec.Body.String())
	}
	waitFor(t, "부모 카드 정리와 멈춤", func() bool {
		mu.Lock()
		stoppedOK := slices.Contains(stopped, "c_p")
		mu.Unlock()
		if !stoppedOK {
			return false
		}
		srv.cards.mu.Lock()
		defer srv.cards.mu.Unlock()
		return len(srv.cards.list) == 1 && srv.cards.list[0].Parent == "c_other"
	})
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(deleted, []string{"c_p"}) {
		t.Fatalf("공유 도우미 대화는 지우면 안 됨: %v", deleted)
	}
	if !slices.Equal(stopped, []string{"c_p"}) {
		t.Fatalf("카드가 모두 공유여도 부모 도우미를 멈춰야 함: %v", stopped)
	}
}

func TestSubagentCardsDoNotBindRestartedChildToCompletedTurn(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	c := newTestCards(t, func(context.Context, string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls <= 3 {
			return "r_1", calls == 1
		}
		return "r_2", true
	})
	c.open("c_phone", "c_h", "메일 찾기", false)
	waitFor(t, "첫 턴 카드", func() bool { return len(c.cardsOf("c_phone", "r_1")) == 1 })
	c.update(proto.SubagentActivity{ConversationID: "c_h", State: proto.SubagentEnded, Completed: true, Summary: "2통"})
	c.open("c_phone", "c_h", "메일 찾기", true)
	waitFor(t, "다음 턴 카드", func() bool { return len(c.cardsOf("c_phone", "r_2")) == 1 })
	if got := c.cardsOf("c_phone", "r_1"); len(got) != 1 || !got[0].Completed || got[0].Summary != "2통" {
		t.Fatalf("지난 턴 카드가 그대로여야 함: %+v", got)
	}
	if got := c.cardsOf("c_phone", "r_2"); len(got) != 1 || got[0].ConversationID != "c_h" || got[0].Completed {
		t.Fatalf("새 카드가 다음 턴에 붙어야 함: %+v", got)
	}
	mu.Lock()
	inCalls := calls
	mu.Unlock()
	if inCalls != 4 {
		t.Fatalf("완료된 턴을 건너뛰고 세 번 만에 찾아야 함: %d", inCalls)
	}
}

func TestSubagentCardsKeepCompletedCardWhenChildNeverFindsNewTurn(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	c := newTestCards(t, func(context.Context, string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return "r_1", calls == 1
	})
	c.open("c_phone", "c_h", "메일 찾기", false)
	waitFor(t, "첫 턴 카드", func() bool { return len(c.cardsOf("c_phone", "r_1")) == 1 })
	c.mu.Lock()
	first := c.list[0]
	c.mu.Unlock()
	c.update(proto.SubagentActivity{ConversationID: "c_h", State: proto.SubagentEnded, Completed: true, Summary: "2통"})
	c.open("c_phone", "c_h", "메일 찾기", true)
	waitFor(t, "턴 찾기 끝", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return calls == 1+cardTurnLookups
	})
	c.mu.Lock()
	stillThere := slices.Contains(c.list, first)
	total := len(c.list)
	unbound := 0
	for _, card := range c.list {
		if card.Parent == "c_phone" && card.Turn == "" && card.Activity.ConversationID == "c_h" {
			unbound++
		}
	}
	c.mu.Unlock()
	if !stillThere || !first.Activity.Completed || first.Activity.Summary != "2통" {
		t.Fatalf("완료된 카드를 덮어쓰거나 지우면 안 됨: %+v", first.Activity)
	}
	if total != 2 || unbound != 1 {
		t.Fatalf("새 카드는 턴 없이 남아야 함: total=%d unbound=%d", total, unbound)
	}
	if got := c.cardsOf("c_phone", "r_1"); len(got) != 1 || !got[0].Completed || got[0].Summary != "2통" {
		t.Fatalf("지난 턴 카드가 그대로여야 함: %+v", got)
	}
}

func TestSubagentCardsBindDifferentChildAfterCompletedTurn(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	c := newTestCards(t, func(context.Context, string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls <= 2 {
			return "r_1", calls == 1
		}
		return "r_2", true
	})
	c.open("c_phone", "c_a", "일", false)
	waitFor(t, "첫 도우미", func() bool { return len(c.cardsOf("c_phone", "r_1")) == 1 })
	c.update(proto.SubagentActivity{ConversationID: "c_a", State: proto.SubagentEnded, Completed: true, Summary: "끝"})
	c.open("c_phone", "c_b", "새 일", false)
	waitFor(t, "새 도우미", func() bool { return len(c.cardsOf("c_phone", "r_2")) == 1 })
	if got := c.cardsOf("c_phone", "r_1"); len(got) != 1 || got[0].ConversationID != "c_a" || !got[0].Completed || got[0].Summary != "끝" {
		t.Fatalf("지난 턴 카드가 그대로여야 함: %+v", got)
	}
	if got := c.cardsOf("c_phone", "r_2"); len(got) != 1 || got[0].ConversationID != "c_b" || got[0].Title != "새 일" {
		t.Fatalf("새 도우미가 다음 턴에 붙어야 함: %+v", got)
	}
	mu.Lock()
	inCalls := calls
	mu.Unlock()
	if inCalls != 3 {
		t.Fatalf("완료된 턴을 건너뛰어야 함: %d", inCalls)
	}
}

func TestSubagentCardsSameChildTwiceInOneTurnStartedElsewhere(t *testing.T) {
	c := newTestCards(t, func(context.Context, string) (string, bool) { return "r_1", true })
	c.open("c_phone", "c_h", "숫자 읽기", false)
	waitFor(t, "첫 일의 카드", func() bool { return len(c.cardsOf("c_phone", "r_1")) == 1 })
	c.update(proto.SubagentActivity{ConversationID: "c_h", State: proto.SubagentEnded, Completed: true, Summary: "첫 답"})

	c.open("c_phone", "c_h", "", true)
	waitFor(t, "둘째 일의 카드", func() bool {
		got := c.cardsOf("c_phone", "r_1")
		return len(got) == 1 && !got[0].Completed
	})
	if got := c.cardsOf("c_phone", "r_1")[0]; got.Title != "숫자 읽기" || got.Summary != "" || got.State != proto.SubagentRunning {
		t.Fatalf("도는 동안 첫 답이 남아 있으면 안 됨: %+v", got)
	}
	c.update(proto.SubagentActivity{ConversationID: "c_h", State: proto.SubagentEnded, Completed: true, Summary: "둘째 답"})
	if got := c.cardsOf("c_phone", "r_1"); len(got) != 1 || !got[0].Completed || got[0].Summary != "둘째 답" {
		t.Fatalf("카드 하나에 둘째 답이 보여야 함: %+v", got)
	}
}

func TestSubagentCardsUseAnEndedTurnOnlyAtTheLastTry(t *testing.T) {
	var asked atomic.Int32
	c := newTestCards(t, func(context.Context, string) (string, bool) { asked.Add(1); return "r_1", false })
	c.open("c_phone", "c_h", "금방 끝난 답", false)
	waitFor(t, "끝난 턴에 붙이기", func() bool { return len(c.cardsOf("c_phone", "r_1")) == 1 })
	if n := asked.Load(); n != cardTurnLookups {
		t.Fatalf("새 턴이 늦게 보일 수 있으니 끝까지 물어본 뒤에 붙여야 함: %d번", n)
	}
}
