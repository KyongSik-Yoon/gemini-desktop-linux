package cua

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeHyprTools는 hyprctl·wl-copy·wl-paste를 흉내 낸다. 선택 영역은 파일로 들고 있고,
// wl-copy --foreground는 다른 복사가 덮어쓸 때까지 살아 있다.
func fakeHyprTools(t *testing.T, hyprctlReply string) string {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 미설치 환경")
	}
	resetSessionEnvCache(t)
	dir := t.TempDir()
	state := t.TempDir()
	scripts := map[string]string{
		"systemctl": "exit 1",
		"hyprctl": `printf '%s\n' "$*" >> "$STATE/keys"
[ "$1" = dispatch ] && cat "$STATE/clip" > "$STATE/pasted" 2>/dev/null
printf '%s\n' '` + hyprctlReply + `'`,
		"wl-copy": `sel=clip; fg=0
for a in "$@"; do case "$a" in
  --help) echo "--sensitive"; exit 0;; --primary) sel=primary;; --foreground) fg=1;; --clear) rm -f "$STATE/$sel"; echo x >> "$STATE/$sel.gen"; exit 0;;
esac; done
cat > "$STATE/$sel.tmp"; mv "$STATE/$sel.tmp" "$STATE/$sel"; echo x >> "$STATE/$sel.gen"
[ $fg = 1 ] || exit 0
g=$(wc -l < "$STATE/$sel.gen")
while [ "$(wc -l < "$STATE/$sel.gen")" = "$g" ]; do sleep 0.02; done`,
		"wl-paste": `sel=clip; types=0
for a in "$@"; do case "$a" in --primary) sel=primary;; --list-types) types=1;; esac; done
[ -f "$STATE/$sel" ] || { echo "Nothing is copied" >&2; exit 1; }
[ $types = 1 ] && { echo text/plain; exit 0; }
cat "$STATE/$sel"`,
		"wtype": `echo called > "$STATE/wtype"`,
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("STATE", state)
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "test")
	return state
}

func readState(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func runInput(t *testing.T, code string) *ExecutionResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := RunUIControl(ctx, code, false)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestHyprlandTypeTextPastesAndRestoresClipboard(t *testing.T) {
	state := fakeHyprTools(t, "ok")
	if err := os.WriteFile(filepath.Join(state, "clip"), []byte("사용자가 복사한 것"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := runInput(t, `type_text("안녕 Hello 1+1")`)
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%q", res.ExitCode, res.Stderr)
	}
	if got := readState(t, state, "keys"); !strings.Contains(got, `hl.dsp.send_shortcut({ mods = "SHIFT", key = "Insert" })`) {
		t.Fatalf("붙여 넣기 키가 없습니다: %q", got)
	}
	if got := readState(t, state, "pasted"); got != "안녕 Hello 1+1" {
		t.Fatalf("붙여 넣은 글이 다릅니다: %q", got)
	}
	if got := readState(t, state, "clip"); got != "사용자가 복사한 것" {
		t.Fatalf("클립보드가 복구되지 않았습니다: %q", got)
	}
	if got := readState(t, state, "primary"); got != "" {
		t.Fatalf("비어 있던 primary에 입력한 글이 남았습니다: %q", got)
	}
	if readState(t, state, "wtype") != "" {
		t.Fatal("Hyprland에서 wtype을 부르면 안 됩니다")
	}
}

func TestHyprlandKeysGoThroughCompositor(t *testing.T) {
	state := fakeHyprTools(t, "ok")
	res := runInput(t, `press_key("enter"); press_key("+"); press_key("question"); press_key("B"); assert _SHIFTED["?"] == "/" and _SHIFTED["~"] == chr(96) and _SHIFTED[chr(34)] == "'" and _SHIFTED["|"] == chr(92); hotkey("ctrl", "shift", "t")`)
	if res.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%q", res.ExitCode, res.Stderr)
	}
	got := readState(t, state, "keys")
	for _, want := range []string{
		`mods = "", key = "Return"`, `mods = "SHIFT", key = "equal"`, `mods = "CTRL SHIFT", key = "t"`,
		`mods = "SHIFT", key = "slash"`, `mods = "SHIFT", key = "b"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("%s 가 없습니다: %q", want, got)
		}
	}
}

func TestHyprlandTypesShortNumbersAsKeys(t *testing.T) {
	state := fakeHyprTools(t, "ok")
	if res := runInput(t, `type_text("1 + 1=")`); res.ExitCode != 0 || strings.Contains(res.Stdout, "paste") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	got := readState(t, state, "keys")
	want := []string{`mods = "", key = "1"`, `key = "space"`, `mods = "SHIFT", key = "equal"`, `key = "space"`, `mods = "", key = "1"`, `mods = "", key = "equal"`}
	var lines []string
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "dispatch ") {
			lines = append(lines, l)
		}
	}
	if len(lines) != len(want) {
		t.Fatalf("누른 키 %d개, 기대 %d개: %q", len(lines), len(want), got)
	}
	for i, w := range want {
		if !strings.Contains(lines[i], w) {
			t.Errorf("%d번째 키: %q, 기대 %s", i, lines[i], w)
		}
	}

	// 글자가 섞이면 붙여 넣고, 확인하라고 알린다.
	if res := runInput(t, `type_text("a1")`); !strings.Contains(res.Stdout, "paste") {
		t.Fatalf("붙여 넣기 안내가 없습니다: %q", res.Stdout)
	}
}

func TestHyprlandKeyFailuresAreReported(t *testing.T) {
	fakeHyprTools(t, "error: no such key")
	if res := runInput(t, `press_key("a")`); res.ExitCode == 0 {
		t.Fatal("Hyprland가 거절한 키를 성공으로 보고했습니다")
	}
}

func TestHyprlandKeyNameCannotInjectLua(t *testing.T) {
	state := fakeHyprTools(t, "ok")
	if res := runInput(t, `press_key('a" }) os.execute("id") --')`); res.ExitCode == 0 {
		t.Fatal("키 이름에 섞인 Lua 코드를 거절해야 합니다")
	}
	if got := readState(t, state, "keys"); strings.Contains(got, "os.execute") {
		t.Fatalf("Lua 코드가 전달됐습니다: %q", got)
	}
}
