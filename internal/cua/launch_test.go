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

func TestLaunchWaitsForTheWindow(t *testing.T) {
	dir := t.TempDir()
	// 세 번째로 물어볼 때부터 새 창이 보이는 hyprctl.
	hyprctl := `#!/bin/sh
[ "$1" = "activewindow" ] && { echo '{"address":"0xa"}'; exit 0; }
echo x >> "$ASKED"
[ "$(wc -l < "$ASKED")" -ge 3 ] && echo '[{"address":"0xa","mapped":true},{"address":"0xb","mapped":true}]' || echo '[{"address":"0xa","mapped":true}]'
`
	for file, body := range map[string]string{
		"gtk-launch": "#!/bin/sh\nexit 0\n", "systemd-run": "#!/bin/sh\nexit 0\n", "hyprctl": hyprctl,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	asked := filepath.Join(dir, "asked")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("ASKED", asked)
	start := time.Now()
	res, err := RunUIControl(context.Background(), `launch_desktop("calc")`, false)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("창이 떴는데도 끝까지 기다림: %s", took)
	}
	if raw, _ := os.ReadFile(asked); strings.Count(string(raw), "x") < 3 {
		t.Fatal("창이 뜨기 전에 끝남")
	}
}

// 단추 이름 부탁은 여는 앱에만 가야 한다. 크롬도 읽는 다른 접근성 변수나 PC 설정을 건드리면 크롬이 느려진다.
func TestOnlyTheOpenedAppIsAskedForNames(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	record := func(who string) string { return "#!/bin/sh\nenv | sed 's/^/" + who + " /' >> \"$LAUNCH_LOG\"\n" }
	for file, body := range map[string]string{
		"gtk-launch":  record("app"),
		"systemd-run": "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done; shift\nexec \"$@\"\n",
		"hyprctl":     record("other") + "echo '[]'\n",
		"gsettings":   record("switch"),
		"busctl":      record("switch"),
		"systemctl":   record("switch"),
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("LAUNCH_LOG", log)
	if res, err := RunUIControl(context.Background(), `launch_desktop("calc")`, false); err != nil || res.ExitCode != 0 {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	raw, _ := os.ReadFile(log)
	var asked []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "switch ") {
			t.Fatalf("PC 설정을 건드림: %s", line)
		}
		if strings.Contains(line, "ACCESSIBILITY") {
			asked = append(asked, line)
		}
	}
	if len(asked) != 1 || asked[0] != "app QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1" {
		t.Fatalf("여는 앱에만 Qt 부탁 하나가 가야 함: %q", asked)
	}
	if v, ok := os.LookupEnv("QT_LINUX_ACCESSIBILITY_ALWAYS_ON"); ok {
		t.Fatalf("데몬 자신의 환경은 그대로여야 함: %q", v)
	}
}
