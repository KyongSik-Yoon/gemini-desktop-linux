package daemon

import (
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/config"
)

func TestQuickBarOpensOncePerTask(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // 진짜 데스크톱에 알림을 띄우지 않는다
	cfg := &config.Config{DeviceID: "here"}
	d := New(cfg, auth.NewManager())
	defer d.Close()
	shown := make(chan struct{}, 8)
	d.showQuickBar = func() { shown <- struct{}{} }

	on := true
	if err := d.ComputerUse().UpdateSettings(computeruse.SettingsPatch{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	// 직접 제어를 부탁하면 조작이 시작된 것이다.
	ask := func() chan error {
		done := make(chan error, 1)
		go func() { done <- d.ComputerUse().RequestTakeControl(t.Context(), "c1", "sign_in") }()
		return done
	}
	for range 2 {
		done := ask()
		select {
		case <-shown:
		case <-time.After(2 * time.Second):
			t.Fatal("작업이 시작됐는데 작은 창을 부르지 않음")
		}
		if err := d.ComputerUse().HandBack(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if len(shown) != 0 {
			t.Fatal("한 작업에 작은 창을 두 번 부름")
		}
		d.ComputerUse().EndTurn("c1")
	}
}
