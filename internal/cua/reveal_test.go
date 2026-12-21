package cua

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeDesktop은 모니터 둘과 크롬 창 둘이 있는 가짜 hyprctl 이다. 초점과 작업 공간을 바꾸면 기억한다.
func fakeDesktop(t *testing.T, chromeMonitor string) (log func() string) {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/bash
S="` + dir + `"
ws=$(cat "$S/ws" 2>/dev/null || echo 3)
case "$1" in
monitors) echo "[{\"id\":1,\"focused\":false,\"activeWorkspace\":{\"id\":$ws,\"name\":\"$ws\"}},{\"id\":2,\"focused\":true,\"activeWorkspace\":{\"id\":12,\"name\":\"12\"}}]";;
clients) echo '[{"address":"0xa","class":"google-chrome","mapped":true,"monitor":` + chromeMonitor + `,"workspace":{"id":4,"name":"4"}},{"address":"0xb","class":"google-chrome","mapped":true,"monitor":` + chromeMonitor + `,"workspace":{"id":5,"name":"5"}},{"address":"0xme","class":"foot","mapped":true,"monitor":2,"workspace":{"id":12,"name":"12"}}]';;
activewindow) echo '{"address":"0xme","class":"foot","monitor":2}';;
cursorpos) echo '{"x":700,"y":80}';;
--batch) echo "$2" >> "$S/log"
  case "$2" in *0xa*) echo 4 > "$S/ws";; *0xb*) echo 5 > "$S/ws";; *'workspace = "3"'*) echo 3 > "$S/ws";; esac
  for _ in 1 2 3; do echo ok; done;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "hyprctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "test")
	return func() string {
		raw, _ := os.ReadFile(filepath.Join(dir, "log"))
		return string(raw)
	}
}

const keepPlace = `dispatch hl.dsp.focus({ window = "address:0xme" });dispatch hl.dsp.cursor.move({ x = 700, y = 80 })`

func TestRevealFindsTheRightWindowAndPutsEverythingBack(t *testing.T) {
	log := fakeDesktop(t, "1")
	tries := 0
	restore, err := RevealWindow(context.Background(), ChromeClass, func() bool { tries++; return tries == 2 })
	if err != nil {
		t.Fatal(err)
	}
	restore()
	want := []string{ // 초점은 언제나 같은 묶음 안에서 쓰던 창으로 돌아온다
		`dispatch hl.dsp.focus({ window = "address:0xa" });` + keepPlace,
		`dispatch hl.dsp.focus({ workspace = "3" });` + keepPlace,
		`dispatch hl.dsp.focus({ window = "address:0xb" });` + keepPlace,
		`dispatch hl.dsp.focus({ workspace = "3" });` + keepPlace,
	}
	if got := strings.TrimSpace(log()); got != strings.Join(want, "\n") {
		t.Fatalf("창을 옮긴 순서가 다름:\n%s", got)
	}
}

func TestRevealRestoresWhenTheTaskIsStopped(t *testing.T) {
	log := fakeDesktop(t, "1")
	ctx, cancel := context.WithCancel(context.Background())
	_, err := RevealWindow(ctx, ChromeClass, func() bool { cancel(); return false })
	if !errors.Is(err, context.Canceled) || !strings.HasSuffix(strings.TrimSpace(log()), `workspace = "3" });`+keepPlace) {
		t.Fatalf("멈춰도 화면은 되돌려야 함: err=%v\n%s", err, log())
	}
}

func TestRevealLeavesTheMonitorInUseAlone(t *testing.T) {
	log := fakeDesktop(t, "2")
	if _, err := RevealWindow(context.Background(), ChromeClass, func() bool { return true }); !errors.Is(err, ErrCannotReveal) || log() != "" {
		t.Fatalf("쓰는 모니터의 화면은 바꾸지 않음: err=%v\n%s", err, log())
	}
}

func TestLuaStringCannotBreakOut(t *testing.T) {
	if got := luaString(`a" }); os.exit(";\`); got != `"a\" })\59 os.exit(\"\59\\"` {
		t.Fatalf("got %s", got)
	}
}
