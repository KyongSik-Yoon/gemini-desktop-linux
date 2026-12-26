package tools

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/computeruse"
)

// stopHold는 멈춘 대화의 도구 호출을 거절하는 시간이다. Gemini가 또 부르면 그때부터 다시 센다.
const stopHold = 10 * time.Minute

// stopGate는 사용자가 멈춘 대화의 도구 실행을 이 PC에서 끊는다.
type stopGate struct {
	mu      sync.Mutex
	seq     uint64
	running map[string]map[uint64]context.CancelCauseFunc
	held    map[string]time.Time // 대화 ID → 거절을 끝낼 시각
}

// begin은 대화의 도구 실행 하나를 시작한다. 멈춘 대화면 오류를 돌려준다. 실행이 끝나면 done을 부른다.
func (g *stopGate) begin(ctx context.Context, conv string) (callCtx context.Context, done func(), err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now := time.Now(); now.Before(g.held[conv]) {
		g.held[conv] = now.Add(stopHold)
		return nil, nil, computeruse.ErrStopped
	}
	callCtx, cancel := context.WithCancelCause(ctx)
	if g.running == nil {
		g.running = make(map[string]map[uint64]context.CancelCauseFunc)
	}
	if g.running[conv] == nil {
		g.running[conv] = make(map[uint64]context.CancelCauseFunc)
	}
	g.seq++
	id := g.seq
	g.running[conv][id] = cancel
	return callCtx, func() {
		cancel(nil)
		g.mu.Lock()
		defer g.mu.Unlock()
		if delete(g.running[conv], id); len(g.running[conv]) == 0 {
			delete(g.running, conv)
		}
	}, nil
}

// StopConversation은 대화가 이 PC에서 돌리던 도구와 뒤로 넘긴 명령을 끊고, 그 뒤에 오는 호출은 거절한다.
// 이미 끝난 턴이 켜 둔 명령(개발 서버 등)은 그대로 둔다.
func (e *Executor) StopConversation(conv string) {
	g := &e.stops
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	maps.DeleteFunc(g.held, func(_ string, until time.Time) bool { return !now.Before(until) })
	if g.held == nil {
		g.held = make(map[string]time.Time)
	}
	g.held[conv] = now.Add(stopHold)
	for _, cancel := range g.running[conv] {
		cancel(computeruse.ErrStopped)
	}
	// g.mu를 쥔 채로 끝내야 곧바로 다시 받은 대화의 새 명령을 건드리지 않는다.
	e.procMu.Lock()
	defer e.procMu.Unlock()
	for _, p := range e.procs {
		if p.conv == conv && !p.turnDone {
			p.kill()
		}
	}
}

// ResumeConversation은 멈춘 대화의 도구 호출을 다시 받는다.
func (e *Executor) ResumeConversation(conv string) {
	e.stops.mu.Lock()
	defer e.stops.mu.Unlock()
	delete(e.stops.held, conv)
}

// FinishTurn은 대화의 턴이 끝났다고 서버가 알릴 때 부른다. 그 턴이 켜 둔 명령은 다음 턴을 멈춰도 계속 돈다.
// 도구 호출에는 턴 번호가 없어 이 신호가 유일한 경계다. 신호를 놓치면 그 명령은 다음 중지 때 함께 끝난다.
func (e *Executor) FinishTurn(conv string) {
	e.procMu.Lock()
	defer e.procMu.Unlock()
	for _, p := range e.procs {
		if p.conv == conv {
			p.turnDone = true
		}
	}
}
