package computeruse

import (
	"context"
	"errors"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/cua"
)

type fakeA11y struct {
	on   bool
	err  error
	offs int
}

func (f *fakeA11y) Enabled(context.Context) (bool, error) { return f.on, f.err }
func (f *fakeA11y) TurnOff(context.Context) error {
	if f.err != nil {
		return f.err
	}
	f.offs++
	f.on = false
	return nil
}

// 접근성 스위치가 켜지면 크롬이 느려진다. 계획 모드까지 다 켜도 스위치는 그대로여야 한다.
func TestPlanModeNeverTouchesAccessibility(t *testing.T) {
	g, _ := newTestGuard(t)
	sw := &fakeA11y{}
	g.SetA11y(sw)
	enable(t, g)
	if err := g.UpdateSettings(SettingsPatch{FastMode: set(true), FastPlan: set(true)}); err != nil {
		t.Fatal(err)
	}
	if st := g.State(); !st.FastPlan || st.A11yOn || sw.on || g.cfg.GetComputerUse().A11yByUs {
		t.Fatalf("계획 모드가 PC 설정을 바꿈: %+v", st)
	}
}

func TestAccessibilityLeftOnByOldVersionIsTurnedOff(t *testing.T) {
	g, _ := newTestGuard(t)
	enable(t, g)
	mark := func() {
		t.Helper()
		if err := g.save(func(c *config.ComputerUseConfig) { c.A11yByUs = true }); err != nil {
			t.Fatal(err)
		}
	}
	mark()
	sw := &fakeA11y{on: true, err: errors.New("버스 없음")}
	g.SetA11y(sw)
	if !g.cfg.GetComputerUse().A11yByUs {
		t.Fatal("끄지 못했으면 표시를 남겨 다음에 다시 끈다")
	}
	sw.err = nil
	g.SetA11y(sw) // 새 판으로 다시 시작
	if sw.on || g.cfg.GetComputerUse().A11yByUs || g.State().A11yOn {
		t.Fatal("옛 판이 켜 둔 것은 시작할 때 꺼야 함")
	}

	// 사용자가 켠 것은 끄지 않고 알리기만 한다.
	sw = &fakeA11y{on: true}
	g.SetA11y(sw)
	if err := g.UpdateSettings(SettingsPatch{FastMode: set(true)}); err != nil {
		t.Fatal(err)
	}
	if !g.State().A11yOn || sw.offs != 0 {
		t.Fatalf("켜져 있다고 알리기만 해야 함: %+v", sw)
	}
}

func TestFrontAppNeedsPermission(t *testing.T) {
	g, scr := newTestGuard(t)
	enable(t, g)
	if _, ok := g.FrontApp(context.Background(), "s"); ok {
		t.Fatal("허락받지 않은 앱의 이름은 읽지 않는다")
	}
	if err := g.UpdateSettings(SettingsPatch{AllowedApps: &[]App{{ID: "org.gnome.Calculator", Name: "Calculator"}}}); err != nil {
		t.Fatal(err)
	}
	if class, ok := g.FrontApp(context.Background(), "s"); !ok || class != "org.gnome.Calculator" {
		t.Fatalf("허락받은 앱이 앞에 있으면 읽는다: %q %v", class, ok)
	}
	scr.Windows = append(scr.Windows, cua.Window{Class: "org.keepassxc.KeePassXC", X: 0, W: 10, H: 10})
	if _, ok := g.FrontApp(context.Background(), "s"); ok {
		t.Fatal("비밀번호 앱이 보이면 읽지 않는다")
	}
}
