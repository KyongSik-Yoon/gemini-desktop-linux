package computeruse

import (
	"context"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
)

// A11ySwitch는 PC 전체의 접근성 스위치다(cua.A11ySwitch). 켜져 있으면 크롬이 느려지므로 이 앱은 절대 켜지 않는다.
type A11ySwitch interface {
	Enabled(ctx context.Context) (bool, error)
	TurnOff(ctx context.Context) error
}

// a11yState는 스위치와, 설정 화면에 보여 줄 상태다. 상태는 잠깐 기억해 화면을 그릴 때마다 묻지 않는다.
type a11yState struct {
	mu sync.Mutex
	sw A11ySwitch
	on bool
	at time.Time
}

const a11yFresh = 15 * time.Second

// SetA11y는 접근성 스위치를 정하고, v0.8.0 의 계획 모드가 켜 둔 것이 남았으면 끈다.
func (g *Guard) SetA11y(sw A11ySwitch) {
	g.a11y.mu.Lock()
	g.a11y.sw, g.a11y.at = sw, time.Time{}
	g.a11y.mu.Unlock()
	g.releaseA11y()
}

// a11yOn은 PC의 접근성 스위치가 켜져 있는지다. 다른 프로그램이 켰어도 사용자가 알아챌 수 있게 화면에 알린다.
func (g *Guard) a11yOn() bool {
	g.a11y.mu.Lock()
	defer g.a11y.mu.Unlock()
	if g.a11y.sw == nil {
		return false
	}
	if time.Since(g.a11y.at) > a11yFresh {
		on, err := g.a11y.sw.Enabled(context.Background())
		g.a11y.on, g.a11y.at = on && err == nil, time.Now()
	}
	return g.a11y.on
}

// releaseA11y는 옛 판이 켰다는 표시가 있을 때만 끈다. 사용자가 켠 것은 건드리지 않는다.
// 끄지 못하면 표시를 남겨 다음 시작이나 설정 변경 때 다시 끈다.
func (g *Guard) releaseA11y() {
	g.a11y.mu.Lock()
	sw := g.a11y.sw
	g.a11y.mu.Unlock()
	if sw == nil || !g.cfg.GetComputerUse().A11yByUs || sw.TurnOff(context.Background()) != nil {
		return
	}
	_ = g.save(func(c *config.ComputerUseConfig) { c.A11yByUs = false })
	g.a11y.mu.Lock()
	g.a11y.at = time.Time{}
	g.a11y.mu.Unlock()
}
