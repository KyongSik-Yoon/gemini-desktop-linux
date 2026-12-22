package localapi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

const (
	subagentCardsFile  = "subagent_cards.json"
	maxSubagentCards   = maxStoredSubagents
	maxCardTextRunes   = 2000
	maxCardStatusRunes = 200
	maxCardTools       = 40 // 끝난 카드에 남기는 도구 줄 수
	cardSendInterval   = 200 * time.Millisecond
	cardTurnLookups    = 4
)

// subagentCards는 로컬 도우미 카드를 부모 턴마다 도우미마다 하나씩 들고 있는다.
//
// 서버는 로컬 도우미를 도구 호출 하나로만 안다. 부모 답에는 도우미 이야기가 없으므로, 데몬이 아는 것을
// 부모 답과 지난 대화에 끼워 넣어야 카드가 보인다.
type subagentCards struct {
	store       *WorkspaceStore
	latestTurn  func(ctx context.Context, parent string) string
	lookupDelay time.Duration

	mu        sync.Mutex
	list      []*subagentCard        // 연 순서
	live      map[string]*cardStream // 부모 대화 → 지금 앱으로 나가는 답
	temporary map[string]struct{}    // 이 PC에서 시작한 임시 대화
}

type subagentCard struct {
	Parent   string                 `json:"parent"`
	Turn     string                 `json:"turn,omitempty"` // 부모 턴의 request_id. 아직 모르면 비어 있다.
	Activity proto.SubagentActivity `json:"activity"`

	stream *cardStream // 이 카드를 연 답. 앱이 그 답을 받는 동안에만 있다.
	unsent bool
}

func newSubagentCards(store *WorkspaceStore, latestTurn func(ctx context.Context, parent string) string) *subagentCards {
	c := &subagentCards{
		store:       store,
		latestTurn:  latestTurn,
		lookupDelay: time.Second,
		live:        map[string]*cardStream{},
		temporary:   map[string]struct{}{},
	}
	if data, err := os.ReadFile(filepath.Join(store.dir, subagentCardsFile)); err == nil {
		_ = json.Unmarshal(data, &c.list)
	}
	return c
}

func (c *subagentCards) saveLocked() {
	c.store.mu.Lock()
	defer c.store.mu.Unlock()
	if err := c.store.saveFileLocked(subagentCardsFile, c.list); err != nil {
		fmt.Printf("[localapi] 도우미 카드 저장 실패: %v\n", err)
	}
}

func (c *subagentCards) markLocked(card *subagentCard) {
	card.unsent = true
	if card.stream != nil {
		select {
		case card.stream.changed <- struct{}{}:
		default:
		}
	}
}

// open은 부모의 이번 턴에 도우미 카드를 연다. 이번 턴에 이미 있으면 그 카드를 이어 쓴다.
// restart는 있던 도우미가 새 일을 시작했다는 뜻이다.
func (c *subagentCards) open(parent, child, title string, restart bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stream := c.live[parent]
	var card, last *subagentCard
	for _, old := range c.list {
		if old.Activity.ConversationID != child {
			continue
		}
		last = old
		if stream != nil && old.stream == stream {
			card = old
		}
	}
	if card == nil {
		card = &subagentCard{Parent: parent, stream: stream}
		if last != nil {
			card.Activity = last.Activity // 지난 턴에 시킨 도우미다. 하던 일이 남았으면 그 모습에서 이어 간다.
			restart = restart || last.Activity.Completed
		}
		if stream != nil {
			card.Turn = stream.turn
		} else {
			sameChildCompleted := map[string]struct{}{}
			parentCompleted := map[string]struct{}{}
			parentIncomplete := map[string]struct{}{}
			for _, old := range c.list {
				if old.Parent != parent || old.Turn == "" {
					continue
				}
				if old.Activity.ConversationID == child && old.Activity.Completed {
					sameChildCompleted[old.Turn] = struct{}{}
				}
				if !old.Activity.Completed {
					parentIncomplete[old.Turn] = struct{}{}
					continue
				}
				parentCompleted[old.Turn] = struct{}{}
			}
			for turn := range parentIncomplete {
				delete(parentCompleted, turn)
			}
			go c.findTurn(card, sameChildCompleted, parentCompleted)
		}
		c.list = append(c.list, card)
		if over := len(c.list) - maxSubagentCards; over > 0 {
			c.list = slices.Delete(c.list, 0, over)
		}
		if restart {
			card.Activity.ToolActivities = nil
		}
	}
	if restart {
		card.Activity.Completed = false
		card.Activity.Outcome, card.Activity.Summary, card.Activity.StatusText = "", "", ""
	}
	if !card.Activity.Completed {
		card.Activity.State = proto.SubagentRunning
	}
	card.Activity.ConversationID, card.Activity.Local = child, true
	if title != "" {
		card.Activity.Title = title
	}
	c.markLocked(card)
	c.saveLocked()
}

// update는 이 도우미의 아직 끝나지 않은 카드를 모두 고친다. 끝난 카드는 그때의 모습으로 남는다.
func (c *subagentCards) update(act proto.SubagentActivity) {
	act.StatusText = clipRunes(act.StatusText, maxCardStatusRunes)
	act.Summary = clipRunes(act.Summary, maxCardTextRunes)
	c.mu.Lock()
	defer c.mu.Unlock()
	ended := false
	for _, card := range c.list {
		if card.Activity.ConversationID != act.ConversationID || card.Activity.Completed {
			continue
		}
		next := proto.MergeSubagentActivities([]proto.SubagentActivity{card.Activity}, []proto.SubagentActivity{act})[0]
		if next.Completed {
			ended = true
			next.ToolActivities = next.ToolActivities[max(0, len(next.ToolActivities)-maxCardTools):]
		}
		if !reflect.DeepEqual(next, card.Activity) {
			card.Activity = next
			c.markLocked(card)
		}
	}
	if ended {
		c.saveLocked()
	}
}

// findTurn은 휴대폰처럼 이 앱이 아닌 곳에서 시작한 답의 카드가 어느 턴의 것인지 서버에 물어 적는다.
func (c *subagentCards) findTurn(card *subagentCard, sameChildCompleted, parentCompleted map[string]struct{}) {
	for try := range cardTurnLookups {
		if try > 0 {
			time.Sleep(c.lookupDelay)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		turn := c.latestTurn(ctx, card.Parent)
		cancel()
		if turn == "" {
			continue
		}
		if _, ok := sameChildCompleted[turn]; ok {
			continue
		}
		if _, ok := parentCompleted[turn]; ok && try < cardTurnLookups-1 {
			continue
		}
		c.setTurn(card, turn)
		return
	}
}

func (c *subagentCards) setTurn(card *subagentCard, turn string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.Contains(c.list, card) {
		return
	}
	card.Turn = turn
	for i, old := range c.list {
		if old != card && old.Parent == card.Parent && old.Turn == turn && old.Activity.ConversationID == card.Activity.ConversationID && !old.Activity.Completed {
			// 같은 턴에 같은 도우미를 다시 부른 것이었다. 새 소식을 담은 카드 하나만 남긴다.
			merged := proto.MergeSubagentActivities([]proto.SubagentActivity{old.Activity}, []proto.SubagentActivity{card.Activity})[0]
			merged.Completed, merged.Outcome = card.Activity.Completed, card.Activity.Outcome
			card.Activity = merged
			c.list = slices.Delete(c.list, i, i+1)
			break
		}
	}
	c.saveLocked()
}

// attach는 지난 대화의 턴마다 그 턴의 카드를 붙인다.
func (c *subagentCards) attach(parent string, turns []proto.ConversationTurn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range turns {
		for _, card := range c.list {
			if card.Parent == parent && card.Turn != "" && card.Turn == turns[i].RequestID {
				turns[i].Subagents = append(turns[i].Subagents, card.Activity)
			}
		}
	}
}

// removeParent는 지운 부모의 카드를 버리고, 그 부모만 쓰던 도우미 대화를 돌려준다.
func (c *subagentCards) removeParent(parent string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var children []string
	var rest []*subagentCard
	for _, card := range c.list {
		if card.Parent != parent {
			rest = append(rest, card)
		} else if !slices.Contains(children, card.Activity.ConversationID) {
			children = append(children, card.Activity.ConversationID)
		}
	}
	if len(children) == 0 {
		return nil
	}
	c.list = rest
	c.saveLocked()
	return slices.DeleteFunc(children, func(child string) bool {
		return slices.ContainsFunc(rest, func(card *subagentCard) bool { return card.Activity.ConversationID == child })
	})
}

func clipRunes(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

// cardStream은 앱으로 나가는 부모 답 하나다. 도우미가 도는 동안 부모 답은 조용하므로, 카드가 바뀌면 따로 보낸다.
type cardStream struct {
	cards     *subagentCards
	temporary bool
	send      func(parent string, subs []proto.SubagentActivity) error
	changed   chan struct{}
	stop      context.CancelFunc
	stopped   chan struct{}

	// 아래 값은 cards.mu로 지킨다.
	parent string
	turn   string
}

func (c *subagentCards) openStream(ctx context.Context, temporary bool, send func(parent string, subs []proto.SubagentActivity) error) *cardStream {
	ctx, cancel := context.WithCancel(ctx)
	cs := &cardStream{
		cards:     c,
		temporary: temporary,
		send:      send,
		changed:   make(chan struct{}, 1),
		stop:      cancel,
		stopped:   make(chan struct{}),
	}
	go cs.run(ctx)
	return cs
}

func (cs *cardStream) run(ctx context.Context) {
	defer close(cs.stopped)
	for {
		select {
		case <-ctx.Done():
			return
		case <-cs.changed:
		}
		if parent, subs := cs.takeUnsent(); len(subs) > 0 && cs.send(parent, subs) != nil {
			return
		}
		select { // 잇달아 바뀌면 모아서 보낸다
		case <-ctx.Done():
			return
		case <-time.After(cardSendInterval):
		}
	}
}

func (cs *cardStream) takeUnsent() (string, []proto.SubagentActivity) {
	cs.cards.mu.Lock()
	defer cs.cards.mu.Unlock()
	var subs []proto.SubagentActivity
	for _, card := range cs.cards.list {
		if card.stream == cs && card.unsent {
			card.unsent = false
			subs = append(subs, card.Activity)
		}
	}
	return cs.parent, subs
}

// note는 이 답의 대화 번호와 request_id를 적는다. 답이 시작된 뒤에야 알 수 있어서 나중에 채운다.
func (cs *cardStream) note(parent, turn string) {
	parent, turn = strings.TrimSpace(parent), strings.TrimSpace(turn)
	c := cs.cards
	c.mu.Lock()
	defer c.mu.Unlock()
	if parent != "" && cs.parent == "" {
		cs.parent = parent
		c.live[parent] = cs
		if cs.temporary {
			c.temporary[parent] = struct{}{}
		}
	}
	if turn == "" || turn == cs.turn {
		return
	}
	cs.turn = turn
	filled := false
	for _, card := range c.list {
		if card.stream == cs && card.Turn != turn {
			card.Turn, filled = turn, true
		}
	}
	if filled {
		c.saveLocked()
	}
}

// close는 카드 보내기를 끝내고 이 답에서 연 카드를 모두 돌려준다. 여러 번 불러도 된다.
func (cs *cardStream) close() []proto.SubagentActivity {
	cs.stop()
	<-cs.stopped
	c := cs.cards
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.live[cs.parent] == cs {
		delete(c.live, cs.parent)
	}
	var subs []proto.SubagentActivity
	for _, card := range c.list {
		if card.stream == cs {
			card.stream = nil
			subs = append(subs, card.Activity)
		}
	}
	return subs
}

func (c *subagentCards) markTemporary(convID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.temporary[convID] = struct{}{}
}

// OpenSubagentCard는 도우미를 부를 때마다 부모의 이번 턴에 카드를 연다.
func (s *Server) OpenSubagentCard(parentConvID, childConvID, title string, restart bool) {
	s.cards.open(parentConvID, childConvID, title, restart)
}

// UpdateSubagentCard는 도우미의 새 소식을 카드에 적는다.
func (s *Server) UpdateSubagentCard(act proto.SubagentActivity) { s.cards.update(act) }

// IsTemporaryConversation은 이 PC에서 임시 대화로 시작한 대화인지 알려 준다. 휴대폰에서 시작한 임시 대화는 알 수 없다.
func (s *Server) IsTemporaryConversation(convID string) bool {
	s.cards.mu.Lock()
	defer s.cards.mu.Unlock()
	_, ok := s.cards.temporary[convID]
	return ok
}

// UnfinishedSubagent는 카드가 아직 끝나지 않은 도우미다.
type UnfinishedSubagent struct {
	Parent, Child string
}

// UnfinishedSubagents는 데몬이 꺼지기 전에 끝을 보지 못한 도우미를 돌려준다.
func (s *Server) UnfinishedSubagents() []UnfinishedSubagent {
	s.cards.mu.Lock()
	defer s.cards.mu.Unlock()
	var out []UnfinishedSubagent
	for _, card := range s.cards.list {
		u := UnfinishedSubagent{Parent: card.Parent, Child: card.Activity.ConversationID}
		if !card.Activity.Completed && !slices.ContainsFunc(out, func(o UnfinishedSubagent) bool { return o.Child == u.Child }) {
			out = append(out, u)
		}
	}
	return out
}

func (s *Server) latestTurnID(ctx context.Context, convID string) string {
	if s.robinCli == nil {
		return ""
	}
	res, err := s.robinCli.ListConversationTurns(ctx, convID, 1, "")
	if err != nil || res == nil || len(res.Turns) == 0 {
		return ""
	}
	return res.Turns[0].RequestID
}

// attachSubagents는 지난 대화에 로컬 도우미 카드를 붙이고, 서버가 만든 도우미 대화를 목록에서 숨기도록 적는다.
func (s *Server) attachSubagents(convID string, turns []proto.ConversationTurn) {
	for i := range turns {
		if len(turns[i].Subagents) > 0 {
			s.store.RecordSubagents(convID, turns[i].Subagents)
		}
	}
	s.cards.attach(convID, turns)
}

// deleteLocalSubagents는 부모 대화를 지운 뒤 그 로컬 도우미의 대화도 지운다.
// 도우미 대화는 목록에 보이지 않으므로 남겨 두면 사용자가 찾아 지울 수 없다.
func (s *Server) deleteLocalSubagents(ctx context.Context, parent string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if s.remoteCtrl != nil {
		if err := s.remoteCtrl.StopLocalAgents(ctx, parent); err != nil {
			fmt.Printf("[localapi] 지운 대화의 도우미를 멈추지 못함: %v\n", err)
		}
	}
	for _, child := range s.cards.removeParent(parent) {
		if err := s.robinCli.DeleteConversation(ctx, child); err != nil && !robin.IsNotFoundError(err) {
			fmt.Printf("[localapi] 도우미 대화를 지우지 못해 목록에 다시 보이게 함: %v\n", err)
			s.store.ForgetSubagent(child)
		}
	}
}
