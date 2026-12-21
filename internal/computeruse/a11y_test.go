package computeruse

import (
	"context"
	"errors"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/cua"
)

type fakeA11y struct {
	on     bool
	err    error
	calls  []bool
	before func() // 스위치를 바꾸기 직전에 부른다
}

func (f *fakeA11y) Enabled(context.Context) (bool, error) { return f.on, f.err }
func (f *fakeA11y) SetEnabled(_ context.Context, on bool) error {
	if f.err != nil {
		return f.err
	}
	if f.before != nil {
		f.before()
	}
	f.calls = append(f.calls, on)
	f.on = on
	return nil
}

func TestPlanModeTurnsAccessibilityOnAndBack(t *testing.T) {
	g, _ := newTestGuard(t)
	sw := &fakeA11y{}
	g.SetA11y(sw)
	enable(t, g)
	patch := func(p SettingsPatch) {
		t.Helper()
		if err := g.UpdateSettings(p); err != nil {
			t.Fatal(err)
		}
	}

	// 빠른 모드가 꺼져 있으면 계획 모드를 켜도 아직 쓰지 않으므로 건드리지 않는다.
	// 화면은 알림을 받으면 따로 상태를 읽어 간다. 스위치가 바뀌기 직전에 읽은 "꺼짐"이 남으면 안 된다.
	sw.before = func() { _ = g.State() }
	patch(SettingsPatch{FastPlan: set(true)})
	if len(sw.calls) != 0 {
		t.Fatalf("아직 켜면 안 됨: %v", sw.calls)
	}
	patch(SettingsPatch{FastMode: set(true)})
	if st := g.State(); !sw.on || !st.FastPlan || st.A11y != "on" || !g.cfg.GetComputerUse().A11yByUs {
		t.Fatalf("계획 모드를 쓰면 켜야 함: %+v %v", st, sw.calls)
	}
	patch(SettingsPatch{FastPlan: set(false)})
	if sw.on || g.cfg.GetComputerUse().A11yByUs || g.State().A11y != "" {
		t.Fatalf("우리가 켠 것은 도로 꺼야 함: %v", sw.calls)
	}

	// 사용자가 미리 켜 둔 것은 끄지 않는다.
	sw.on, sw.calls = true, nil
	patch(SettingsPatch{FastPlan: set(true)})
	patch(SettingsPatch{Enabled: set(false)})
	if !sw.on || len(sw.calls) != 0 {
		t.Fatalf("사용자가 켠 것을 바꾸면 안 됨: %v", sw.calls)
	}
}

func TestPlanModeStaysOffWithoutAccessibility(t *testing.T) {
	g, _ := newTestGuard(t)
	g.SetA11y(&fakeA11y{err: errors.New("busctl 없음")})
	enable(t, g)
	if err := g.UpdateSettings(SettingsPatch{FastMode: set(true), FastPlan: set(true)}); !errors.Is(err, ErrA11yOff) {
		t.Fatalf("켜지 못하면 알려야 함: %v", err)
	}
	if st := g.State(); st.FastPlan || !st.FastMode {
		t.Fatalf("계획 모드만 도로 꺼야 함: %+v", st)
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
