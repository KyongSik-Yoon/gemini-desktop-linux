package computeruse

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
)

// A11ySwitch는 PC 전체의 접근성 스위치다(cua.A11ySwitch). 계획 모드는 이것을 켜야
// Qt·크롬 같은 앱의 단추 이름을 읽을 수 있다.
type A11ySwitch interface {
	Enabled(ctx context.Context) (bool, error)
	SetEnabled(ctx context.Context, on bool) error
}

// ErrA11yOff는 접근성 기능을 켜지 못해 계획 모드를 켜지 않았다는 뜻이다.
var ErrA11yOff = errors.New("PC의 접근성 기능을 쓸 수 없어 계획 모드를 켜지 않았습니다")

// a11yState는 스위치와, 설정 화면에 보여 줄 상태다. 상태는 잠깐 기억해 화면을 그릴 때마다 묻지 않는다.
type a11yState struct {
	mu    sync.Mutex
	sw    A11ySwitch
	label string
	at    time.Time
}

const a11yFresh = 5 * time.Second

// SetA11y는 접근성 스위치를 정한다. 정하지 않으면 계획 모드가 스위치를 건드리지 않는다.
func (g *Guard) SetA11y(sw A11ySwitch) {
	g.a11y.mu.Lock()
	g.a11y.sw, g.a11y.at = sw, time.Time{}
	g.a11y.mu.Unlock()
}

// a11yLabel은 스위치 상태(on, off, unavailable)다.
func (g *Guard) a11yLabel() string {
	g.a11y.mu.Lock()
	defer g.a11y.mu.Unlock()
	if g.a11y.sw == nil {
		return ""
	}
	if time.Since(g.a11y.at) > a11yFresh {
		g.a11y.label = "unavailable"
		if on, err := g.a11y.sw.Enabled(context.Background()); err == nil {
			g.a11y.label = map[bool]string{true: "on", false: "off"}[on]
		}
		g.a11y.at = time.Now()
	}
	return g.a11y.label
}

// syncA11y는 계획 모드가 실제로 쓰일 때(컴퓨터 사용·빠른 모드·계획 모드가 모두 켜짐) 접근성 스위치를 켜고,
// 아니면 이 앱이 켠 경우에만 끈다. 사용자가 미리 켜 둔 것은 끄지 않는다.
// 켜지 못하면 계획 모드를 도로 끄고 ErrA11yOff 를 돌려준다.
func (g *Guard) syncA11y() error {
	g.a11y.mu.Lock()
	sw := g.a11y.sw
	g.a11y.mu.Unlock()
	if sw == nil {
		return nil
	}
	// 앞의 설정 저장을 알리는 동안 다른 쪽이 바꾸기 전 상태를 읽어 기억했을 수 있다. 바꾼 뒤에 다시 읽게 한다.
	defer g.forgetA11y()
	set := g.cfg.GetComputerUse()
	want := set.Enabled && set.FastMode && set.FastPlan
	ctx := context.Background()
	switch {
	case want && !set.A11yByUs:
		on, err := sw.Enabled(ctx)
		if err == nil && on {
			break
		}
		if err == nil {
			err = sw.SetEnabled(ctx, true)
		}
		if err != nil {
			_ = g.save(func(c *config.ComputerUseConfig) { c.FastPlan = false })
			g.update(func() {})
			return ErrA11yOff
		}
		if err := g.save(func(c *config.ComputerUseConfig) { c.A11yByUs = true }); err != nil {
			return err
		}
	case !want && set.A11yByUs:
		if err := sw.SetEnabled(ctx, false); err != nil {
			return err // 표시를 남겨 다음에 다시 끈다
		}
		if err := g.save(func(c *config.ComputerUseConfig) { c.A11yByUs = false }); err != nil {
			return err
		}
	default:
		return nil
	}
	g.forgetA11y()
	g.update(func() {})
	return nil
}

func (g *Guard) forgetA11y() {
	g.a11y.mu.Lock()
	g.a11y.at = time.Time{}
	g.a11y.mu.Unlock()
}
