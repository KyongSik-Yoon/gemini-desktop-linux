package cua

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func resetSessionEnvCache(t *testing.T) {
	t.Helper()
	reset := func() {
		sessionEnvCache.mu.Lock()
		sessionEnvCache.values = nil
		sessionEnvCache.at = time.Time{}
		sessionEnvCache.mu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

func fakeSystemctl(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func screenEnvOf(t *testing.T, key string) string {
	t.Helper()
	out, err := screenCommand(context.Background(), "sh", "-c", `printf %s "$`+key+`"`).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// 부팅 때 컴포지터보다 먼저 뜬 데몬(세션 변수 없음)도 화면 도구에는 현재 세션을 넘겨야 한다.
func TestScreenCommandFillsMissingSessionEnv(t *testing.T) {
	resetSessionEnvCache(t)
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "")
	fakeSystemctl(t, `printf 'WAYLAND_DISPLAY=wayland-7\nHYPRLAND_INSTANCE_SIGNATURE=sig-new\nUNRELATED=nope\n'`)

	if got := screenEnvOf(t, "WAYLAND_DISPLAY"); got != "wayland-7" {
		t.Fatalf("WAYLAND_DISPLAY = %q", got)
	}
	if got := screenEnvOf(t, "HYPRLAND_INSTANCE_SIGNATURE"); got != "sig-new" {
		t.Fatalf("HYPRLAND_INSTANCE_SIGNATURE = %q", got)
	}
	if got := screenEnvOf(t, "UNRELATED"); got != "" {
		t.Fatalf("세션 변수가 아닌 값이 섞였습니다: %q", got)
	}
}

// 컴포지터가 재시작되면 데몬이 들고 있던 낡은 값 대신 새 값을 써야 한다.
func TestScreenCommandReplacesStaleSessionEnv(t *testing.T) {
	resetSessionEnvCache(t)
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "sig-old")
	fakeSystemctl(t, `echo HYPRLAND_INSTANCE_SIGNATURE=sig-new`)

	if got := screenEnvOf(t, "HYPRLAND_INSTANCE_SIGNATURE"); got != "sig-new" {
		t.Fatalf("HYPRLAND_INSTANCE_SIGNATURE = %q", got)
	}
}

func TestScreenCommandKeepsOwnEnvWithoutSystemd(t *testing.T) {
	resetSessionEnvCache(t)
	t.Setenv("WAYLAND_DISPLAY", "wayland-own")
	fakeSystemctl(t, `exit 1`)

	if got := screenEnvOf(t, "WAYLAND_DISPLAY"); got != "wayland-own" {
		t.Fatalf("WAYLAND_DISPLAY = %q", got)
	}
}

func TestParseSessionEnvSkipsEscapedAndEmptyValues(t *testing.T) {
	got := parseSessionEnv(strings.Join([]string{
		"DISPLAY=:0",
		"WAYLAND_DISPLAY=",
		`XAUTHORITY=$'/tmp/a\nb'`,
		"broken line",
	}, "\n"))
	if len(got) != 1 || got["DISPLAY"] != ":0" {
		t.Fatalf("parseSessionEnv = %v", got)
	}
}
