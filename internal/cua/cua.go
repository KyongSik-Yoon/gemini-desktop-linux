package cua

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var cuaPaused atomic.Bool

// TakeControl은 CUA 자동화 실행을 일시정지 상태로 전환해 사용자에게 제어권을 넘긴다.
func TakeControl() {
	cuaPaused.Store(true)
}

// GiveBack은 CUA 자동화 실행을 재개 가능한 상태로 복구한다.
func GiveBack() {
	cuaPaused.Store(false)
}

// IsControlPaused는 현재 사용자가 CUA 제어권을 가져간 일시정지 상태인지 반환한다.
func IsControlPaused() bool {
	return cuaPaused.Load()
}

// acquireIdleInhibit는 CUA 실행 중 Linux 화면 절전/잠금을 방지하는 systemd-inhibit 세션을 연다.
// systemd-inhibit이 없거나 권한이 없는 환경에서는 no-op 해제 함수를 반환한다.
func acquireIdleInhibit(ctx context.Context) func() {
	bin, err := exec.LookPath("systemd-inhibit")
	if err != nil {
		return func() {}
	}
	inhibitCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(inhibitCtx, bin,
		"--what=idle",
		"--who=gemini-remote",
		"--why=Computer Use active",
		"--mode=block",
		"sleep", "120",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		cancel()
		return func() {}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			killProcessGroup(cmd)
			_ = cmd.Wait()
		})
	}
}

const maxCUAOutputBytes = 256 * 1024

type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	maxBytes  int
	truncated bool
}

func newCappedBuffer(maxBytes int) *cappedBuffer {
	return &cappedBuffer{maxBytes: maxBytes}
}

func (cb *cappedBuffer) Write(p []byte) (int, error) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.maxBytes <= 0 {
		return cb.buf.Write(p)
	}
	rem := cb.maxBytes - cb.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = cb.buf.Write(p)
		} else {
			_, _ = cb.buf.Write(p[:rem])
			cb.truncated = true
		}
	} else if len(p) > 0 {
		cb.truncated = true
	}
	return len(p), nil
}

func (cb *cappedBuffer) String() string {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	s := cb.buf.String()
	if cb.truncated {
		return s + "\n...[output capped]"
	}
	return s
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = cmd.Process.Kill()
}

// ExecutionResult는 ui_control 실행 결과와 캡처된 스크린샷, UI 트리 상태를 담는다.
type ExecutionResult struct {
	Stdout         string
	Stderr         string
	ExitCode       int
	ScreenshotJPEG []byte
	ScreenshotMime string
	UIState        string
}

// RunUIControl은 macOS Gemini.app의 CUAScriptRuntime과 호환되는 Python 환경을 구성해
// Wayland(Hyprland: hyprctl + grim + wtype) 및 X11(xdotool + import)에서 GUI 자동화를 수행한다.
func RunUIControl(ctx context.Context, code string, captureScreenshot bool) (*ExecutionResult, error) {
	if IsControlPaused() {
		return nil, fmt.Errorf("사용자가 제어권을 가져가 Computer Use가 일시정지 상태입니다 (GiveBack 호출 후 재개 가능)")
	}
	releaseInhibit := acquireIdleInhibit(ctx)
	defer releaseInhibit()

	tmpDir, err := os.MkdirTemp("", "gemini-cua-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	shotPath := filepath.Join(tmpDir, "cua_screenshot.png")
	prelude := buildPythonPrelude(shotPath)
	fullScript := prelude + "\n" + code

	scriptFile := filepath.Join(tmpDir, "run_cua.py")
	if err := os.WriteFile(scriptFile, []byte(fullScript), 0o600); err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	cmd := screenCommand(runCtx, "python3", scriptFile)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		killProcessGroup(cmd)
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	stdout := newCappedBuffer(maxCUAOutputBytes)
	stderr := newCappedBuffer(maxCUAOutputBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err = cmd.Run()
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}

	if captureScreenshot { // 눌린 결과가 화면에 그려질 틈을 준다
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
		}
	}
	uiState := ""
	if ctx.Err() == nil {
		uiState = CollectUIState(ctx)
	}
	res := &ExecutionResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: exitCode,
		UIState:  uiState,
	}

	if captureScreenshot && ctx.Err() == nil {
		// 스크립트가 직접 찍은 사진이 있으면 그것을, 없으면 지금 화면을 보낸다.
		if pngBytes, err := os.ReadFile(shotPath); err == nil && len(pngBytes) > 0 {
			res.ScreenshotJPEG, res.ScreenshotMime = encodeScreenshot(pngBytes)
		} else if shot, mime, err := CaptureScreenshotBytes(ctx, ""); err == nil {
			res.ScreenshotJPEG, res.ScreenshotMime = shot, mime
		}
	}

	return res, nil
}

// CollectUIState는 Hyprland 창 목록·포그라운드 창 정보와 AT-SPI2 접근성 트리를 병렬 조회해 반환한다.
func CollectUIState(ctx context.Context) string {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var (
		wg        sync.WaitGroup
		activeOut []byte
		clientOut []byte
		a11yTree  string
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		if out, err := screenCommand(cctx, "hyprctl", "activewindow", "-j").Output(); err == nil {
			activeOut = out
		}
	}()
	go func() {
		defer wg.Done()
		if out, err := screenCommand(cctx, "hyprctl", "clients", "-j").Output(); err == nil {
			clientOut = out
		}
	}()
	go func() {
		defer wg.Done()
		a11yTree = collectATSPITree(cctx)
	}()
	wg.Wait()

	var sb strings.Builder
	if len(activeOut) > 0 {
		var win map[string]any
		if json.Unmarshal(activeOut, &win) == nil {
			sb.WriteString(fmt.Sprintf("ActiveWindow: class=%v title=%q at=%v size=%v workspace=%v\n",
				win["class"], win["title"], win["at"], win["size"], win["workspace"]))
		}
	}
	if len(clientOut) > 0 {
		var clients []map[string]any
		if json.Unmarshal(clientOut, &clients) == nil {
			sb.WriteString("Windows:\n")
			for i, c := range clients {
				if i >= 25 {
					break
				}
				sb.WriteString(fmt.Sprintf("  - [%v] %q at=%v size=%v\n",
					c["class"], c["title"], c["at"], c["size"]))
			}
		}
	}
	if a11yTree != "" {
		sb.WriteString("AccessibilityTree:\n")
		sb.WriteString(a11yTree)
		sb.WriteByte('\n')
	}
	return strings.TrimSpace(sb.String())
}

// collectATSPITree는 pyatspi가 설치된 환경에서 포커스된 앱의 인터랙티브 UI 요소 요약을 수집한다.
func collectATSPITree(ctx context.Context) string {
	actx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	const script = `import sys
try:
    import pyatspi
except Exception:
    sys.exit(0)
try:
    desktop = pyatspi.Registry.getDesktop(0)
except Exception:
    sys.exit(0)
lines = []
INTERACTIVE = {
    "push button", "toggle button", "check box", "radio button",
    "text", "entry", "password text", "menu item", "page tab",
    "combo box", "link", "list item", "spin button", "slider"
}
def walk(acc, depth=0):
    if len(lines) >= 40 or depth > 6 or acc is None:
        return
    try:
        role = acc.getRoleName()
        name = (acc.name or "").strip()
    except Exception:
        return
    if role in INTERACTIVE and name:
        rect = ""
        try:
            comp = acc.queryComponent()
            ext = comp.getExtents(pyatspi.DESKTOP_COORDS)
            if ext.width > 0 and ext.height > 0:
                rect = f" rect=({ext.x},{ext.y},{ext.width},{ext.height})"
        except Exception:
            pass
        lines.append(f"  - [{role}] {name[:60]!r}{rect}")
    try:
        n = min(acc.childCount, 40)
        for i in range(n):
            walk(acc.getChildAtIndex(i), depth + 1)
    except Exception:
        pass
for app in desktop:
    try:
        for i in range(min(app.childCount, 8)):
            win = app.getChildAtIndex(i)
            st = win.getState()
            if st.contains(pyatspi.STATE_ACTIVE):
                walk(win, 0)
                break
    except Exception:
        continue
    if lines:
        break
print("\n".join(lines))
`
	out, err := screenCommand(actx, "python3", "-c", script).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CaptureScreenshotBytes는 현재 화면 스크린샷을 촬영해 JPEG(폴백 PNG) 바이트와 MIME 타입을 반환한다.
// savePath가 비어 있지 않으면 해당 경로에 원본 PNG를 저장한다.
func CaptureScreenshotBytes(ctx context.Context, savePath string) ([]byte, string, error) {
	if strings.TrimSpace(savePath) == "" {
		if jpg, err := captureFastJPEG(ctx); err == nil {
			return jpg, "image/jpeg", nil
		}
	}
	tmpDir, err := os.MkdirTemp("", "gemini-cua-shot-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(tmpDir)

	shotPath := filepath.Join(tmpDir, "screenshot.png")
	if err := takeScreenshotPNG(ctx, shotPath); err != nil {
		return nil, "", err
	}
	pngBytes, err := os.ReadFile(shotPath)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(savePath) != "" {
		if err := os.MkdirAll(filepath.Dir(savePath), 0o755); err != nil {
			return nil, "", err
		}
		if err := os.WriteFile(savePath, pngBytes, 0o600); err != nil {
			return nil, "", err
		}
	}
	encoded, mime := encodeScreenshot(pngBytes)
	return encoded, mime, nil
}

func takeScreenshotPNG(ctx context.Context, outPath string) error {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := exec.LookPath("grim"); err == nil {
		return screenCommand(cctx, "grim", outPath).Run()
	}
	if _, err := exec.LookPath("import"); err == nil {
		return screenCommand(cctx, "import", "-window", "root", outPath).Run()
	}
	return fmt.Errorf("스크린샷 도구를 찾을 수 없습니다 (grim 또는 imagemagick 필요)")
}

func encodeScreenshot(pngBytes []byte) ([]byte, string) {
	if jpgBytes, err := pngToJPEG(pngBytes); err == nil {
		return jpgBytes, "image/jpeg"
	}
	return pngBytes, "image/png"
}

func pngToJPEG(pngData []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func buildPythonPrelude(shotPath string) string {
	return fmt.Sprintf(`import os, subprocess, time, shutil, json, socket, struct

_SHOT_PATH = %q

def _run(cmd):
    return subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)

def _wl_str(s):
    b = s.encode("utf-8") + b"\x00"
    pad = (4 - (len(b) %% 4)) %% 4
    return struct.pack("<I", len(b)) + b + (b"\x00" * pad)

def _wl_msg(oid, op, payload=b""):
    size = 8 + len(payload)
    return struct.pack("<II", oid, (size << 16) | op) + payload

class _WlrVirtualPointer:
    def __init__(self):
        runtime = os.environ.get("XDG_RUNTIME_DIR", f"/run/user/{os.getuid()}")
        disp = os.environ.get("WAYLAND_DISPLAY", "")
        if not disp:
            raise RuntimeError("WAYLAND_DISPLAY not set")
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(3.0)
        self.sock.connect(os.path.join(runtime, disp))
        self.next_id = 2
        reg_id = self._alloc_id()
        cb_id = self._alloc_id()
        self.sock.sendall(
            _wl_msg(1, 1, struct.pack("<I", reg_id))
            + _wl_msg(1, 0, struct.pack("<I", cb_id))
        )
        self.globals = {}
        self._read_until_callback(reg_id, cb_id)
        if "zwlr_virtual_pointer_manager_v1" not in self.globals:
            self.sock.close()
            raise RuntimeError("zwlr_virtual_pointer_manager_v1 not supported")
        mgr_name, mgr_ver = self.globals["zwlr_virtual_pointer_manager_v1"]
        self.mgr_id = self._alloc_id()
        bind_payload = (
            struct.pack("<I", mgr_name)
            + _wl_str("zwlr_virtual_pointer_manager_v1")
            + struct.pack("<II", min(mgr_ver, 2), self.mgr_id)
        )
        self.ptr_id = self._alloc_id()
        create_payload = struct.pack("<II", 0, self.ptr_id)
        self.sock.sendall(
            _wl_msg(reg_id, 0, bind_payload) + _wl_msg(self.mgr_id, 0, create_payload)
        )
        self.sync()
        self._last_x = 0
        self._last_y = 0

    def _alloc_id(self):
        i = self.next_id
        self.next_id += 1
        return i

    def _read_until_callback(self, reg_id, cb_id):
        buf = b""
        while True:
            chunk = self.sock.recv(4096)
            if not chunk:
                break
            buf += chunk
            malformed = False
            while len(buf) >= 8:
                oid, sz_op = struct.unpack("<II", buf[:8])
                sz, op = sz_op >> 16, sz_op & 0xFFFF
                if sz < 8:
                    malformed = True
                    break
                if len(buf) < sz:
                    break
                payload = buf[8:sz]
                buf = buf[sz:]
                if oid == reg_id and op == 0:
                    name, slen = struct.unpack("<II", payload[:8])
                    iface = payload[8 : 8 + slen - 1].decode("utf-8", "replace")
                    ver_off = 8 + ((slen + 3) & ~3)
                    ver = struct.unpack("<I", payload[ver_off : ver_off + 4])[0]
                    self.globals[iface] = (name, ver)
                elif oid == cb_id and op == 0:
                    return
            if malformed:
                break

    def sync(self):
        cb_id = self._alloc_id()
        self.sock.sendall(_wl_msg(1, 0, struct.pack("<I", cb_id)))
        self._read_until_callback(-1, cb_id)

    def _ts(self):
        return int(time.monotonic() * 1000) & 0xFFFFFFFF

    def _bounds(self):
        if shutil.which("hyprctl"):
            r = _run(["hyprctl", "monitors", "-j"])
            if r.returncode == 0 and r.stdout.strip():
                mons = json.loads(r.stdout)
                if mons:
                    def _safe_scale(m):
                        try:
                            sc = float(m.get("scale", 1.0))
                        except (TypeError, ValueError):
                            return 1.0
                        return sc if sc > 0 else 1.0
                    min_x = min(m["x"] for m in mons)
                    min_y = min(m["y"] for m in mons)
                    max_x = max(m["x"] + int(round(m["width"] / _safe_scale(m))) for m in mons)
                    max_y = max(m["y"] + int(round(m["height"] / _safe_scale(m))) for m in mons)
                    return min_x, min_y, max(1, max_x - min_x), max(1, max_y - min_y)
        return 0, 0, 1920, 1080

    def move_abs(self, x, y):
        min_x, min_y, w, h = self._bounds()
        lx = max(0, min(w - 1, int(x) - min_x))
        ly = max(0, min(h - 1, int(y) - min_y))
        self._last_x = int(x)
        self._last_y = int(y)
        self.sock.sendall(
            _wl_msg(self.ptr_id, 1, struct.pack("<IIIII", self._ts(), lx, ly, w, h))
            + _wl_msg(self.ptr_id, 4)
        )
        self.sync()

    def button(self, code, pressed):
        self.sock.sendall(
            _wl_msg(self.ptr_id, 2, struct.pack("<III", self._ts(), code, 1 if pressed else 0))
            + _wl_msg(self.ptr_id, 4)
        )
        self.sync()

    def scroll(self, dx, dy):
        for axis, delta in ((0, dy), (1, dx)):
            if not delta:
                continue
            steps = max(1, min(20, abs(int(delta))))
            step_px = 15 if delta > 0 else -15
            disc = 1 if delta > 0 else -1
            val_fixed = int(step_px * 256)
            for _ in range(steps):
                self.sock.sendall(
                    _wl_msg(self.ptr_id, 5, struct.pack("<I", 0))
                    + _wl_msg(self.ptr_id, 7, struct.pack("<IIii", self._ts(), axis, val_fixed, disc))
                    + _wl_msg(self.ptr_id, 4)
                )
                self.sync()
                time.sleep(0.03)

_WLR_PTR = None
_WLR_INIT_FAILED = False

def _get_wlr_ptr():
    global _WLR_PTR, _WLR_INIT_FAILED
    if _WLR_PTR is not None:
        return _WLR_PTR
    if _WLR_INIT_FAILED:
        return None
    try:
        _WLR_PTR = _WlrVirtualPointer()
        return _WLR_PTR
    except Exception:
        _WLR_INIT_FAILED = True
        return None

_BTN_LINUX = {"left": 272, "right": 273, "middle": 274}
_MOD_ALIAS = {
    "cmd": "super", "command": "super", "meta": "super", "win": "super", "super": "super", "logo": "super",
    "ctrl": "ctrl", "control": "ctrl",
    "alt": "alt", "opt": "alt", "option": "alt",
    "shift": "shift",
}
_KEY_ALIAS = {
    "enter": "Return", "return": "Return", "esc": "Escape", "escape": "Escape",
    "tab": "Tab", "space": "space", "backspace": "BackSpace", "delete": "Delete",
    "up": "Up", "down": "Down", "left": "Left", "right": "Right",
    "home": "Home", "end": "End", "pageup": "Page_Up", "pagedown": "Page_Down",
}

def _norm_key(k):
    s = str(k).strip()
    return _KEY_ALIAS.get(s.lower(), s)

def _screen_bounds():
    vp = _get_wlr_ptr()
    if vp is not None:
        return vp._bounds()
    if shutil.which("hyprctl"):
        r = _run(["hyprctl", "monitors", "-j"])
        if r.returncode == 0 and r.stdout.strip():
            try:
                mons = json.loads(r.stdout)
                if mons:
                    def _sc(m):
                        try:
                            sc = float(m.get("scale", 1.0))
                            return sc if sc > 0 else 1.0
                        except (TypeError, ValueError):
                            return 1.0
                    min_x = min(m["x"] for m in mons)
                    min_y = min(m["y"] for m in mons)
                    max_x = max(m["x"] + int(round(m["width"] / _sc(m))) for m in mons)
                    max_y = max(m["y"] + int(round(m["height"] / _sc(m))) for m in mons)
                    return min_x, min_y, max(1, max_x - min_x), max(1, max_y - min_y)
            except Exception:
                pass
    if shutil.which("xdotool"):
        r = _run(["xdotool", "getdisplaygeometry"])
        if r.returncode == 0 and r.stdout.strip():
            parts = r.stdout.strip().split()
            if len(parts) >= 2 and parts[0].isdigit() and parts[1].isdigit():
                return 0, 0, max(1, int(parts[0])), max(1, int(parts[1]))
    return 0, 0, 1920, 1080

def norm_to_abs(nx, ny):
    min_x, min_y, w, h = _screen_bounds()
    cx = max(0.0, min(999.0, float(nx)))
    cy = max(0.0, min(999.0, float(ny)))
    ax = min_x + int(round((cx / 999.0) * max(1, w - 1)))
    ay = min_y + int(round((cy / 999.0) * max(1, h - 1)))
    return ax, ay

def move_to(x, y):
    vp = _get_wlr_ptr()
    if vp is not None:
        vp.move_abs(x, y)
        return
    if shutil.which("xdotool"):
        _run(["xdotool", "mousemove", str(int(x)), str(int(y))])
    elif shutil.which("ydotool"):
        _run(["ydotool", "mousemove", "--absolute", "-x", str(int(x)), "-y", str(int(y))])

def click(x=None, y=None, button="left"):
    b_name = str(button).lower()
    vp = _get_wlr_ptr()
    if vp is not None:
        if x is not None and y is not None:
            vp.move_abs(x, y)
            time.sleep(0.05)
        code = _BTN_LINUX.get(b_name, 272)
        vp.button(code, True)
        time.sleep(0.04)
        vp.button(code, False)
        return
    if x is not None and y is not None:
        move_to(x, y)
        time.sleep(0.05)
    btn_map = {"left": "1", "middle": "2", "right": "3"}
    b = btn_map.get(b_name, "1")
    if shutil.which("ydotool"):
        code_map = {"1": "0xC0", "2": "0xC2", "3": "0xC1"}
        _run(["ydotool", "click", code_map.get(b, "0xC0")])
    elif shutil.which("xdotool"):
        _run(["xdotool", "click", b])

def double_click(x=None, y=None):
    click(x, y, "left")
    time.sleep(0.08)
    click(None, None, "left")

def triple_click(x=None, y=None):
    click(x, y, "left")
    time.sleep(0.07)
    click(None, None, "left")
    time.sleep(0.07)
    click(None, None, "left")

def right_click(x=None, y=None):
    click(x, y, "right")

def middle_click(x=None, y=None):
    click(x, y, "middle")

def mouse_down(x=None, y=None, button="left"):
    b_name = str(button).lower()
    vp = _get_wlr_ptr()
    if vp is not None:
        if x is not None and y is not None:
            vp.move_abs(x, y)
            time.sleep(0.04)
        vp.button(_BTN_LINUX.get(b_name, 272), True)
        return
    if x is not None and y is not None:
        move_to(x, y)
        time.sleep(0.04)
    btn_map = {"left": "1", "middle": "2", "right": "3"}
    b = btn_map.get(b_name, "1")
    if shutil.which("ydotool"):
        down_map = {"1": "0x40", "2": "0x42", "3": "0x41"}
        _run(["ydotool", "click", down_map.get(b, "0x40")])
    elif shutil.which("xdotool"):
        _run(["xdotool", "mousedown", b])

def mouse_up(x=None, y=None, button="left"):
    b_name = str(button).lower()
    vp = _get_wlr_ptr()
    if vp is not None:
        if x is not None and y is not None:
            vp.move_abs(x, y)
            time.sleep(0.04)
        vp.button(_BTN_LINUX.get(b_name, 272), False)
        return
    if x is not None and y is not None:
        move_to(x, y)
        time.sleep(0.04)
    btn_map = {"left": "1", "middle": "2", "right": "3"}
    b = btn_map.get(b_name, "1")
    if shutil.which("ydotool"):
        up_map = {"1": "0x80", "2": "0x82", "3": "0x81"}
        _run(["ydotool", "click", up_map.get(b, "0x80")])
    elif shutil.which("xdotool"):
        _run(["xdotool", "mouseup", b])

def drag_to(x, y, button="left", start_x=None, start_y=None):
    b_name = str(button).lower()
    vp = _get_wlr_ptr()
    if vp is not None:
        if start_x is not None and start_y is not None:
            vp.move_abs(start_x, start_y)
            time.sleep(0.04)
        sx, sy = vp._last_x, vp._last_y
        code = _BTN_LINUX.get(b_name, 272)
        vp.button(code, True)
        time.sleep(0.04)
        steps = 6
        for i in range(1, steps + 1):
            nx = sx + (int(x) - sx) * i // steps
            ny = sy + (int(y) - sy) * i // steps
            vp.move_abs(nx, ny)
            time.sleep(0.02)
        vp.button(code, False)
        return
    btn_map = {"left": "1", "middle": "2", "right": "3"}
    b = btn_map.get(b_name, "1")
    if start_x is not None and start_y is not None:
        move_to(start_x, start_y)
        time.sleep(0.04)
    if shutil.which("ydotool"):
        down_map = {"1": "0x40", "2": "0x42", "3": "0x41"}
        up_map = {"1": "0x80", "2": "0x82", "3": "0x81"}
        _run(["ydotool", "click", down_map.get(b, "0x40")])
        time.sleep(0.05)
        move_to(x, y)
        time.sleep(0.05)
        _run(["ydotool", "click", up_map.get(b, "0x80")])
    elif shutil.which("xdotool"):
        _run(["xdotool", "mousedown", b, "mousemove", "--sync", str(int(x)), str(int(y)), "mouseup", b])
    else:
        move_to(x, y)

# wtype은 자체 키맵을 쓰는 가상 키보드라서, kime 같은 입력기를 거치면 엉뚱한 키가 눌리고도
# 성공으로 끝난다. Hyprland에서는 컴포지터가 포커스된 창에 키를 직접 보내게 한다.
def _is_hyprland():
    return bool(os.environ.get("HYPRLAND_INSTANCE_SIGNATURE")) and shutil.which("hyprctl") is not None

_PUNCT_KEYSYM = {
    "-": "minus", "=": "equal", "/": "slash", ".": "period", ",": "comma", ";": "semicolon",
    "'": "apostrophe", "[": "bracketleft", "]": "bracketright", "\\": "backslash", chr(96): "grave",
}
# Hyprland은 Shift 없이 나오는 키 이름만 안다. 나머지는 US 배열 기준으로 Shift와 함께 누른다.
_SHIFTED = dict(zip("!@#$^&*()_+{}|:<>?~" + chr(37) + chr(34), "123467890-=[]\\;,./" + chr(96) + "5'"))
_SHIFTED_NAME = {
    "plus": "+", "asterisk": "*", "question": "?", "exclam": "!", "underscore": "_", "colon": ":",
    "parenleft": "(", "parenright": ")", "percent": chr(37), "at": "@", "numbersign": "#", "dollar": "$",
    "ampersand": "&", "quotedbl": chr(34), "less": "<", "greater": ">", "bar": "|", "asciitilde": "~",
    "asciicircum": "^", "braceleft": "{", "braceright": "}",
}

def _hypr_shortcut(mods, key):
    mods = list(mods)
    key = _SHIFTED_NAME.get(key, key)
    if key in _SHIFTED or (len(key) == 1 and "A" <= key <= "Z" and not mods):
        key = _SHIFTED.get(key, key.lower())
        if "shift" not in mods:
            mods.append("shift")
    key = _PUNCT_KEYSYM.get(key, key)
    # Lua 식에 그대로 들어가므로 키 이름으로 쓰이는 문자만 허용한다.
    for token in mods + [key]:
        if not token.isascii() or not token.replace("_", "").isalnum():
            raise ValueError(f"unsupported key: {token!r}")
    expr = 'hl.dsp.send_shortcut({ mods = "' + " ".join(m.upper() for m in mods) + '", key = "' + key + '" })'
    r = _run(["hyprctl", "dispatch", expr])
    if r.returncode != 0 or r.stdout.strip() != "ok":
        raise RuntimeError(f"Hyprland rejected key {key!r}: {(r.stdout or r.stderr).strip()}")

def _clip_flag(primary):
    return ["--primary"] if primary else []

def _clip_save(primary):
    r = _run(["wl-paste"] + _clip_flag(primary) + ["--list-types"])
    types = r.stdout.split("\n") if r.returncode == 0 else []
    types = [t for t in types if t]
    if not types:
        return None
    kind = next((t for t in ("text/plain;charset=utf-8", "text/plain", "UTF8_STRING") if t in types), types[0])
    r = subprocess.run(["wl-paste"] + _clip_flag(primary) + ["--no-newline", "--type", kind],
                       stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=6)
    if r.returncode != 0:
        raise RuntimeError("could not save the clipboard, so nothing was typed")
    return kind, r.stdout

def _clip_offer(primary, data):
    args = ["wl-copy"] + _clip_flag(primary) + ["--foreground", "--type", "text/plain;charset=utf-8"]
    if "--sensitive" in _run(["wl-copy", "--help"]).stdout:
        args.append("--sensitive")  # 클립보드 기록 프로그램이 저장하지 않게 한다.
    owner = subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    owner.stdin.write(data)
    owner.stdin.close()
    return owner

def _clip_holds(primary, data):
    r = subprocess.run(["wl-paste"] + _clip_flag(primary) + ["--no-newline"],
                       stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=6)
    return r.returncode == 0 and r.stdout == data

def _clip_restore(primary, saved):
    # wl-copy는 백그라운드에 남아 파이프를 물고 있으므로 출력을 받지 않는다.
    args = ["wl-copy"] + _clip_flag(primary)
    args += ["--type", saved[0]] if saved else ["--clear"]
    subprocess.run(args, input=saved[1] if saved else b"",
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=6)

def _hypr_paste(text):
    if not shutil.which("wl-copy") or not shutil.which("wl-paste"):
        raise RuntimeError("typing on Hyprland needs wl-clipboard (wl-copy, wl-paste)")
    data = text.encode("utf-8")
    # Shift+Insert는 터미널에서 primary, 그 밖의 앱에서 clipboard를 붙여 넣으므로 둘 다 채운다.
    saved = [_clip_save(False), _clip_save(True)]
    owners = []
    try:
        for primary in (False, True):
            owners.append(_clip_offer(primary, data))
        for _ in range(20):
            if _clip_holds(False, data) and _clip_holds(True, data):
                break
            time.sleep(0.05)
        else:
            raise RuntimeError("clipboard changed, so nothing was typed")
        _hypr_shortcut(["shift"], "Insert")
        time.sleep(0.25)
    finally:
        for n, owner in enumerate(owners):
            # 먼저 끝났으면 그 사이 사용자가 새로 복사한 것이니 건드리지 않는다.
            if owner.poll() is None:
                _clip_restore(n == 1, saved[n])
                owner.terminate()
            owner.wait()

# 계산기나 인증 번호 칸은 붙여 넣기를 받지 않는 일이 많다. 숫자와 기호는 입력기의 한글 상태에도
# 바뀌지 않으므로 짧으면 키로 하나씩 누른다. 글자는 입력기에 따라 달라지므로 붙여 넣는다.
def _hypr_type_keys(text):
    if len(text) > 40 or any(not (c.isascii() and c.isprintable()) or c.isalpha() for c in text):
        return False
    for n, c in enumerate(text):
        try:
            _hypr_shortcut([], "space" if c == " " else c)
        except RuntimeError:
            if n == 0:
                return False  # 이 키보드 배열에 없는 키. 아직 아무것도 누르지 않았으니 붙여 넣는다.
            raise
        time.sleep(0.03)
    return True

def type_text(text):
    if not str(text):
        return
    if _is_hyprland():
        if not _hypr_type_keys(str(text)):
            _hypr_paste(str(text))
            print("The text was sent as a paste. Some apps ignore pasted text, so check the screenshot; if it is missing, use press_key or click instead.")
    elif shutil.which("wtype"):
        _run(["wtype", "--", str(text)])
    elif shutil.which("xdotool"):
        _run(["xdotool", "type", "--clearmodifiers", "--", str(text)])

def _validate_key_token(token, label="key"):
    s = str(token).strip()
    if not s or s.startswith("-"):
        raise ValueError(f"invalid {label}: {token!r}")
    return s

def press_key(key):
    raw = _validate_key_token(key, "key")
    nk = _validate_key_token(_norm_key(raw), "key")
    if _is_hyprland():
        _hypr_shortcut([], nk)
    elif shutil.which("wtype"):
        _run(["wtype", "-k", nk])
    elif shutil.which("xdotool"):
        _run(["xdotool", "key", nk])

def key_down(key):
    raw = _validate_key_token(key, "key")
    nk = _validate_key_token(_norm_key(raw), "key")
    if _is_hyprland():
        raise RuntimeError("holding a key is not supported on Hyprland; use hotkey instead")
    elif shutil.which("wtype"):
        _run(["wtype", "-P", nk])
    elif shutil.which("xdotool"):
        _run(["xdotool", "keydown", nk])

def key_up(key):
    raw = _validate_key_token(key, "key")
    nk = _validate_key_token(_norm_key(raw), "key")
    if _is_hyprland():
        raise RuntimeError("holding a key is not supported on Hyprland; use hotkey instead")
    elif shutil.which("wtype"):
        _run(["wtype", "-p", nk])
    elif shutil.which("xdotool"):
        _run(["xdotool", "keyup", nk])

def hotkey(*keys):
    if not keys:
        return
    mods = []
    for k in keys[:-1]:
        raw_m = _validate_key_token(k, "modifier")
        m = _validate_key_token(_MOD_ALIAS.get(raw_m.lower(), raw_m.lower()), "modifier")
        mods.append(m)
    raw_last = _validate_key_token(keys[-1], "key")
    last = _validate_key_token(_norm_key(raw_last), "key")
    if _is_hyprland():
        _hypr_shortcut(mods, last)
    elif shutil.which("wtype"):
        args = ["wtype"]
        for m in mods:
            args += ["-M", m]
        args += ["-k", last]
        for m in reversed(mods):
            args += ["-m", m]
        _run(args)
    elif shutil.which("xdotool"):
        _run(["xdotool", "key", "+".join(mods + [last])])

def scroll(dx=0, dy=0, x=None, y=None):
    vp = _get_wlr_ptr()
    if vp is not None:
        if x is not None and y is not None:
            vp.move_abs(x, y)
            time.sleep(0.04)
        vp.scroll(dx, dy)
        return
    if x is not None and y is not None:
        move_to(x, y)
    if shutil.which("xdotool") and dy != 0:
        btn = "4" if dy > 0 else "5"
        _run(["xdotool", "click", "--repeat", str(abs(int(dy))), btn])

def wait(seconds=1.0):
    time.sleep(float(seconds))

# 연 앱은 이 스크립트와 데몬보다 오래 산다.
# - 출력 통로를 물려주면 앱이 꺼질 때까지 도구 실행이 끝나지 않으므로 끊는다.
# - 데몬 서비스 안에 두면 데몬을 다시 켤 때 앱도 함께 꺼지므로 별도 scope 로 옮긴다.
_DETACHED = dict(stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)

def _own_scope(cmd):
    if shutil.which("systemd-run"):
        return ["systemd-run", "--user", "--scope", "--collect", "--quiet", "--"] + cmd
    return cmd

def _spawn(cmd):
    p = subprocess.Popen(_own_scope(cmd), **_DETACHED)
    try:
        failed = p.wait(timeout=0.3) != 0
    except subprocess.TimeoutExpired:
        return
    if failed and shutil.which("systemd-run"):
        subprocess.Popen(cmd, **_DETACHED)

def _gtk_launch(desktop_id):
    cmd = ["gtk-launch", "--", desktop_id]
    if subprocess.run(_own_scope(cmd), **_DETACHED).returncode == 0:
        return True
    # 사용자 systemd 가 없는 환경이면 그냥 연다.
    return bool(shutil.which("systemd-run")) and subprocess.run(cmd, **_DETACHED).returncode == 0

def open_app(name):
    s = str(name).strip()
    if not s:
        return
    if s.lower() == "default_web_browser":
        env_browser = os.environ.get("BROWSER", "").strip()
        if env_browser and shutil.which(env_browser):
            _spawn([env_browser])
            return
        if shutil.which("xdg-settings"):
            r = _run(["xdg-settings", "get", "default-web-browser"])
            desktop_id = r.stdout.strip()
            if desktop_id and shutil.which("gtk-launch") and " " not in desktop_id and "/" not in desktop_id and not desktop_id.startswith("-"):
                if _gtk_launch(desktop_id):
                    return
        for cand in ("chromium", "google-chrome", "firefox", "brave"):
            if shutil.which(cand):
                _spawn([cand])
                return
        raise RuntimeError("default_web_browser not found")
    if shutil.which(s):
        _spawn([s])
        return
    if shutil.which("gtk-launch") and " " not in s and "/" not in s and not s.startswith("-"):
        if _gtk_launch(s):
            return
    raise RuntimeError(f"application not found: {s}")

def _hypr_windows():
    if not shutil.which("hyprctl"):
        return None
    try:
        shown = {c["address"] for c in json.loads(_run(["hyprctl", "clients", "-j"]).stdout) if c.get("mapped")}
        return shown, json.loads(_run(["hyprctl", "activewindow", "-j"]).stdout).get("address")
    except Exception:
        return None

# 창이 뜨기 전에 사진을 찍으면 모델이 앱을 못 보고 사진을 한 번 더 찍느라 10초쯤 잃는다.
def _await_window(before, timeout=2.5):
    end = time.monotonic() + timeout
    while before is not None and time.monotonic() < end:
        now = _hypr_windows()
        if now is not None and (now[0] - before[0] or now[1] != before[1]):
            time.sleep(0.35)
            return
        time.sleep(0.1)

def launch_desktop(desktop_id):
    if not shutil.which("gtk-launch"):
        raise RuntimeError("gtk-launch not found")
    before = _hypr_windows()
    if not _gtk_launch(desktop_id):
        raise RuntimeError(f"application could not be opened: {desktop_id}")
    _await_window(before)

def open_application(name):
    return open_app(name)

def screenshot():
    if shutil.which("grim"):
        _run(["grim", _SHOT_PATH])
    elif shutil.which("import"):
        _run(["import", "-window", "root", _SHOT_PATH])
    return _SHOT_PATH

def observe_window():
    if shutil.which("hyprctl"):
        r = _run(["hyprctl", "activewindow", "-j"])
        return r.stdout
    return ""

read_screen = observe_window
read_som = observe_window
handleClick = click
handleType = type_text
handleMove = move_to
handleWait = wait
handleTakeScreenshot = screenshot
`, shotPath)
}
