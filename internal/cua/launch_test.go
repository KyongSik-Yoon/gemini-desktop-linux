package cua

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 연 앱이 켜져 있어도 도구 실행은 바로 끝나야 하고, 앱은 데몬 서비스 밖에서 떠야 한다.
func TestLaunchDoesNotWaitForTheApp(t *testing.T) {
	const gtkLaunch = `#!/bin/sh
[ "$1" = "--" ] && shift
[ "$1" = "missing" ] && exit 2
sleep 8 &
`
	for name, tc := range map[string]struct {
		systemdRun string
		scoped     bool
	}{
		"systemd 있음":     {"#!/bin/sh\necho \"$@\" >> \"$LAUNCH_LOG\"\nwhile [ \"$1\" != \"--\" ]; do shift; done; shift\nexec \"$@\"\n", true},
		"사용자 systemd 없음": {"#!/bin/sh\necho 'Failed to connect to bus' >&2\nexit 1\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "log")
			for file, body := range map[string]string{"gtk-launch": gtkLaunch, "systemd-run": tc.systemdRun} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			t.Setenv("LAUNCH_LOG", log)

			for _, script := range []string{`launch_desktop("calc")`, `open_app("no-such-binary-but-desktop-id")`} {
				start := time.Now()
				res, err := RunUIControl(context.Background(), script, false)
				if err != nil || res.ExitCode != 0 {
					t.Fatalf("%s: err=%v res=%+v", script, err, res)
				}
				if took := time.Since(start); took > 4*time.Second {
					t.Fatalf("%s: 앱이 꺼질 때까지 기다림 (%s)", script, took)
				}
			}
			if raw, _ := os.ReadFile(log); strings.Contains(string(raw), "--scope") != tc.scoped {
				t.Fatalf("scope 사용=%v 기대, 기록=%q", tc.scoped, raw)
			}
			if res, err := RunUIControl(context.Background(), `launch_desktop("missing")`, false); err == nil && res.ExitCode == 0 {
				t.Fatal("없는 앱은 실패로 알려야 함")
			}
		})
	}
}
