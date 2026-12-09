package cua

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBuildPythonPreludeSyntaxAndHelpers(t *testing.T) {
	prelude := buildPythonPrelude("/tmp/gemini_test_shot.png")
	for _, want := range []string{
		"class _WlrVirtualPointer",
		"def move_to(",
		"def click(",
		"def double_click(",
		"def right_click(",
		"def drag_to(",
		"def scroll(",
		"def hotkey(",
		"def open_app(",
	} {
		if !strings.Contains(prelude, want) {
			t.Fatalf("파이썬 프렐류드에 필수 심볼 누락: %s", want)
		}
	}

	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 미설치 환경")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", "import ast, sys; ast.parse(sys.stdin.read())")
	cmd.Stdin = bytes.NewBufferString(prelude)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("파이썬 프렐류드 문법 오류: %v\n%s", err, string(out))
	}
}

func TestRunUIControlSimpleScript(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 미설치 환경")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := RunUIControl(ctx, `print("keymap:", _norm_key("cmd"), _norm_key("return"))`, false)
	if err != nil {
		t.Fatalf("RunUIControl 실행 실패: %v", err)
	}
	if !strings.Contains(res.Stdout, "keymap:") || !strings.Contains(res.Stdout, "Return") {
		t.Fatalf("키 매핑 출력 불일치: stdout=%q stderr=%q", res.Stdout, res.Stderr)
	}
}

func TestOpenAppNoShellFallbackAndKeyGuards(t *testing.T) {
	prelude := buildPythonPrelude("/tmp/gemini_test_shot.png")
	if strings.Contains(prelude, `["sh", "-c"`) {
		t.Fatalf("open_app에서 sh -c 폴백이 제거되어야 함")
	}

	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 미설치 환경")
	}
	marker := filepath.Join(t.TempDir(), "pwn_marker")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	script := `
failed_open = False
try:
    open_app("nonexistent_app_xyz; touch ` + marker + `")
except RuntimeError:
    failed_open = True
assert failed_open, "open_app must reject unknown/shell-injected command"

for bad_key in ["-s", "--help", " -x", ""]:
    rejected = False
    try:
        press_key(bad_key)
    except ValueError:
        rejected = True
    assert rejected, f"press_key must reject {bad_key!r}"

for combo in [("-M", "a"), ("ctrl", "-k"), (" -x", "Return")]:
    rejected = False
    try:
        hotkey(*combo)
    except ValueError:
        rejected = True
    assert rejected, f"hotkey must reject {combo!r}"

print("GUARDS_OK")
`
	res, err := RunUIControl(ctx, script, false)
	if err != nil {
		t.Fatalf("RunUIControl 실행 실패: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "GUARDS_OK") {
		t.Fatalf("CUA 가드 검증 실패: exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("open_app 셸 명령이 실행되면 안 됨")
	}
}

func TestWlrVirtualPointerMalformedFrameAndZeroScaleGuard(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 미설치 환경")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	script := `
class FakeSock:
    def __init__(self, chunks):
        self.chunks = list(chunks)
    def recv(self, n):
        return self.chunks.pop(0) if self.chunks else b""

vp = _WlrVirtualPointer.__new__(_WlrVirtualPointer)
vp.globals = {}
# sz=0 (malformed header): must break without infinite loop
vp.sock = FakeSock([struct.pack("<II", 1, 0)])
vp._read_until_callback(2, 3)

# sz=4 (<8 malformed header): must break without infinite loop
vp.sock = FakeSock([struct.pack("<II", 1, (4 << 16) | 0)])
vp._read_until_callback(2, 3)

# _bounds scale <= 0 / None guard
orig_which = shutil.which
orig_run = _run
class DummyRes:
    returncode = 0
    stdout = json.dumps([
        {"x": 0, "y": 0, "width": 1920, "height": 1080, "scale": 0},
        {"x": 1920, "y": 0, "width": 1920, "height": 1080, "scale": -1.5},
        {"x": 0, "y": 1080, "width": 1920, "height": 1080, "scale": None},
    ])
shutil.which = lambda name: "/usr/bin/hyprctl" if name == "hyprctl" else orig_which(name)
_run = lambda cmd: DummyRes()
bounds = vp._bounds()
shutil.which = orig_which
_run = orig_run
assert bounds == (0, 0, 3840, 2160), f"unexpected bounds: {bounds}"
print("WLR_GUARDS_OK")
`
	res, err := RunUIControl(ctx, script, false)
	if err != nil {
		t.Fatalf("RunUIControl 실행 실패: %v", err)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "WLR_GUARDS_OK") {
		t.Fatalf("WLR 프로토콜/스케일 가드 검증 실패: exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
}

func TestEncodeScreenshotMime(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("PNG 인코딩 실패: %v", err)
	}

	jpgBytes, mime := encodeScreenshot(pngBuf.Bytes())
	if mime != "image/jpeg" || len(jpgBytes) < 2 || jpgBytes[0] != 0xff || jpgBytes[1] != 0xd8 {
		t.Fatalf("유효 PNG는 JPEG 변환 및 image/jpeg MIME을 반환해야 함: mime=%q len=%d", mime, len(jpgBytes))
	}

	raw := []byte("not-a-valid-png")
	fallbackBytes, fallbackMime := encodeScreenshot(raw)
	if fallbackMime != "image/png" || !bytes.Equal(fallbackBytes, raw) {
		t.Fatalf("변환 실패 시 PNG 폴백 및 image/png MIME을 반환해야 함: mime=%q", fallbackMime)
	}
}

func TestRunUIControlCapsOutputAndKillsProcessGroup(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 미설치 환경")
	}

	// 1) 출력 크기 상한 검증
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := RunUIControl(ctx, `print("A" * 400000)`, false)
	if err != nil {
		t.Fatalf("RunUIControl 실행 실패: %v", err)
	}
	if !strings.Contains(res.Stdout, "[output capped]") || len(res.Stdout) > maxCUAOutputBytes+64 {
		t.Fatalf("CUA stdout 상한 적용 실패: len=%d", len(res.Stdout))
	}

	// 2) 취소 시 손자 프로세스까지 프로세스 그룹 종료 검증
	pidFile := filepath.Join(t.TempDir(), "cua_grandchild.pid")
	cctx, ccancel := context.WithCancel(context.Background())
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				ccancel()
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		ccancel()
	}()
	_, _ = RunUIControl(cctx, `
p = subprocess.Popen(["sleep", "60"])
open(`+strconv.Quote(pidFile)+`, "w").write(str(p.pid))
time.sleep(60)
`, false)
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("손자 PID 파일 읽기 실패: %v", err)
	}
	gpid, _ := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if gpid <= 0 {
		t.Fatalf("유효하지 않은 손자 PID: %q", string(rawPID))
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := syscall.Kill(gpid, 0); err != nil {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(gpid, syscall.SIGKILL)
			t.Fatalf("RunUIControl 취소 후 손자 프로세스(pid=%d)가 살아 있습니다", gpid)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestTakeControlAndGiveBack(t *testing.T) {
	GiveBack()
	defer GiveBack()

	if IsControlPaused() {
		t.Fatalf("초기 상태는 일시정지가 아니어야 함")
	}
	TakeControl()
	if !IsControlPaused() {
		t.Fatalf("TakeControl 이후 일시정지 상태여야 함")
	}
	if _, err := RunUIControl(context.Background(), `print("should_not_run")`, false); err == nil {
		t.Fatalf("일시정지 상태에서 RunUIControl은 거부되어야 함")
	}
	GiveBack()
	if IsControlPaused() {
		t.Fatalf("GiveBack 이후 재개 상태여야 함")
	}
}
