package cua

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GranularToolNames는 Gemini.app 1.156.8.1774 desktop_computer_use_agent.json의
// 세분화 Computer Use 26개 도구 목록이다.
var granularToolSet = map[string]struct{}{
	"click":                {},
	"double_click":         {},
	"triple_click":         {},
	"right_click":          {},
	"middle_click":         {},
	"mouse_down":           {},
	"mouse_up":             {},
	"move":                 {},
	"drag_and_drop":        {},
	"scroll":               {},
	"type":                 {},
	"press_key":            {},
	"key_down":             {},
	"key_up":               {},
	"hotkey":               {},
	"wait":                 {},
	"request_take_control": {},
	"take_screenshot":      {},
	"open_app":             {},
	"read_screen":          {},
	"read_som":             {},
	"click_element":        {},
	"get_clipboard":        {},
	"set_clipboard":        {},
	"run_applescript":      {},
	"run_script":           {},
}

// IsGranularTool은 주어진 도구 이름이 세분화 Computer Use 도구인지 판별한다.
func IsGranularTool(name string) bool {
	_, ok := granularToolSet[name]
	return ok
}

// SOMElement는 read_som으로 열거한 접근성 인터랙티브 요소 좌표다.
type SOMElement struct {
	Index  int    `json:"index"`
	Role   string `json:"role"`
	Name   string `json:"name"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

var (
	somMu       sync.Mutex
	lastSOMList []SOMElement
)

// CollectSOMElements는 활성 창의 인터랙티브 접근성 요소를 인덱스 번호와 함께 수집한다.
func CollectSOMElements(ctx context.Context) ([]SOMElement, string) {
	actx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	const script = `import json, sys
try:
    import pyatspi
except Exception:
    print("[]")
    sys.exit(0)
try:
    desktop = pyatspi.Registry.getDesktop(0)
except Exception:
    print("[]")
    sys.exit(0)
INTERACTIVE = {
    "push button", "toggle button", "check box", "radio button",
    "text", "entry", "password text", "menu item", "page tab",
    "combo box", "link", "list item", "spin button", "slider"
}
items = []
def walk(acc, depth=0):
    if len(items) >= 60 or depth > 6 or acc is None:
        return
    try:
        role = acc.getRoleName()
        name = (acc.name or "").strip()
    except Exception:
        return
    if role in INTERACTIVE and name:
        try:
            comp = acc.queryComponent()
            ext = comp.getExtents(pyatspi.DESKTOP_COORDS)
            if ext.width > 0 and ext.height > 0:
                items.append({
                    "index": len(items) + 1,
                    "role": role,
                    "name": name[:80],
                    "x": int(ext.x),
                    "y": int(ext.y),
                    "width": int(ext.width),
                    "height": int(ext.height),
                })
        except Exception:
            pass
    try:
        for i in range(min(acc.childCount, 40)):
            walk(acc.getChildAtIndex(i), depth + 1)
    except Exception:
        pass
for app in desktop:
    try:
        for i in range(min(app.childCount, 8)):
            win = app.getChildAtIndex(i)
            if win.getState().contains(pyatspi.STATE_ACTIVE):
                walk(win, 0)
                break
    except Exception:
        continue
    if items:
        break
print(json.dumps(items, ensure_ascii=False))
`
	out, err := screenCommand(actx, "python3", "-c", script).Output()
	if err != nil {
		return nil, CollectUIState(ctx)
	}
	var elems []SOMElement
	if json.Unmarshal(bytes.TrimSpace(out), &elems) != nil {
		return nil, CollectUIState(ctx)
	}
	somMu.Lock()
	lastSOMList = append([]SOMElement(nil), elems...)
	somMu.Unlock()
	return elems, CollectUIState(ctx)
}

// LookupSOMElement는 직전 read_som 결과에서 1-based 인덱스로 요소를 찾는다.
func LookupSOMElement(index int) (SOMElement, bool) {
	somMu.Lock()
	defer somMu.Unlock()
	for _, el := range lastSOMList {
		if el.Index == index {
			return el, true
		}
	}
	return SOMElement{}, false
}

// GetClipboard는 시스템 클립보드 텍스트를 읽는다(Wayland wl-paste / X11 xclip·xsel 지원).
func GetClipboard(ctx context.Context) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	candidates := [][]string{
		{"wl-paste", "--no-newline"},
		{"xclip", "-o", "-selection", "clipboard"},
		{"xsel", "-ob"},
	}
	for _, args := range candidates {
		if _, err := exec.LookPath(args[0]); err != nil {
			continue
		}
		out, err := screenCommand(cctx, args[0], args[1:]...).Output()
		if err == nil {
			return string(out), nil
		}
	}
	return "", fmt.Errorf("클립보드 읽기 도구를 찾을 수 없거나 클립보드가 비어 있습니다 (wl-paste, xclip, xsel 중 하나 필요)")
}

// SetClipboard는 시스템 클립보드에 텍스트를 설정한다.
func SetClipboard(ctx context.Context, text string) error {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	candidates := [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "-ib"},
	}
	for _, args := range candidates {
		if _, err := exec.LookPath(args[0]); err != nil {
			continue
		}
		cmd := screenCommand(cctx, args[0], args[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("클립보드 쓰기 도구를 찾을 수 없습니다 (wl-copy, xclip, xsel 중 하나 필요)")
}

// BuildGranularActionScript는 세분화 CUA 도구 호출을 안전한 Python 실행 코드로 변환한다.
// x/y 좌표는 공식 desktop_computer_use_agent.json 규격(0..999 정규화 좌표)을 따른다.
func BuildGranularActionScript(name string, args map[string]any) (string, error) {
	switch name {
	case "click", "double_click", "triple_click", "right_click", "middle_click", "mouse_down", "mouse_up", "move":
		x, okX := numArg(args, "x", "X")
		y, okY := numArg(args, "y", "Y")
		if !okX || !okY {
			return "", fmt.Errorf("%s requires numeric x and y coordinates (0..999)", name)
		}
		fnName := name
		if name == "move" {
			fnName = "move_to"
		}
		return fmt.Sprintf("_ax, _ay = norm_to_abs(%s, %s)\n%s(_ax, _ay)\n", formatNum(x), formatNum(y), fnName), nil

	case "drag_and_drop":
		sx, ok1 := numArg(args, "start_x", "StartX")
		sy, ok2 := numArg(args, "start_y", "StartY")
		ex, ok3 := numArg(args, "end_x", "EndX")
		ey, ok4 := numArg(args, "end_y", "EndY")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return "", fmt.Errorf("drag_and_drop requires start_x, start_y, end_x, end_y")
		}
		return fmt.Sprintf("_sx, _sy = norm_to_abs(%s, %s)\n_ex, _ey = norm_to_abs(%s, %s)\ndrag_to(_ex, _ey, start_x=_sx, start_y=_sy)\n",
			formatNum(sx), formatNum(sy), formatNum(ex), formatNum(ey)), nil

	case "scroll":
		x, okX := numArg(args, "x", "X")
		y, okY := numArg(args, "y", "Y")
		dir := strings.ToLower(strings.TrimSpace(strVal(args, "direction", "Direction")))
		if !okX || !okY || dir == "" {
			return "", fmt.Errorf("scroll requires x, y, and direction")
		}
		mag := intVal(args, 3, "magnitude_in_wheel_clicks", "magnitude")
		if mag <= 0 {
			mag = 3
		}
		if mag > 20 {
			mag = 20
		}
		dx, dy := 0, 0
		switch dir {
		case "up":
			dy = -mag
		case "down":
			dy = mag
		case "left":
			dx = -mag
		case "right":
			dx = mag
		default:
			return "", fmt.Errorf("invalid scroll direction %q (must be up/down/left/right)", dir)
		}
		return fmt.Sprintf("_ax, _ay = norm_to_abs(%s, %s)\nscroll(dx=%d, dy=%d, x=_ax, y=_ay)\n",
			formatNum(x), formatNum(y), dx, dy), nil

	case "type":
		text := strVal(args, "text", "Text")
		if text == "" {
			return "", fmt.Errorf("type requires non-empty text")
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("type_text(%s)\n", strconv.Quote(text)))
		if boolVal(args, "press_enter", "PressEnter") {
			sb.WriteString("press_key(\"Return\")\n")
		}
		return sb.String(), nil

	case "press_key", "key_down", "key_up":
		key := strings.TrimSpace(strVal(args, "key", "Key"))
		if key == "" || strings.HasPrefix(key, "-") {
			return "", fmt.Errorf("%s requires a valid non-flag key name", name)
		}
		return fmt.Sprintf("%s(%s)\n", name, strconv.Quote(key)), nil

	case "hotkey":
		keys := strSliceVal(args, "keys", "Keys")
		if len(keys) == 0 {
			return "", fmt.Errorf("hotkey requires non-empty keys array")
		}
		quoted := make([]string, 0, len(keys))
		for _, k := range keys {
			trimmed := strings.TrimSpace(k)
			if trimmed == "" || strings.HasPrefix(trimmed, "-") {
				return "", fmt.Errorf("invalid hotkey token: %q", k)
			}
			quoted = append(quoted, strconv.Quote(trimmed))
		}
		return fmt.Sprintf("hotkey(%s)\n", strings.Join(quoted, ", ")), nil

	case "wait":
		sec, ok := numArg(args, "seconds", "Seconds")
		if !ok {
			sec = 1.0
		}
		if sec < 0 {
			sec = 0
		}
		if sec > 30 {
			sec = 30
		}
		return fmt.Sprintf("wait(%s)\n", formatNum(sec)), nil

	case "open_app":
		appName := strings.TrimSpace(strVal(args, "AppName", "app_name", "name"))
		if appName == "" {
			return "", fmt.Errorf("open_app requires AppName")
		}
		return fmt.Sprintf("open_app(%s)\n", strconv.Quote(appName)), nil

	case "launch_desktop": // 문지기가 설치된 앱으로 확인한 open_app
		id := strings.TrimSpace(strVal(args, "id"))
		if id == "" {
			return "", fmt.Errorf("launch_desktop requires id")
		}
		return fmt.Sprintf("launch_desktop(%s)\n", strconv.Quote(id)), nil

	case "click_element":
		idx := intVal(args, 0, "ElementIndex", "element_index", "index")
		if idx <= 0 {
			return "", fmt.Errorf("click_element requires positive ElementIndex")
		}
		el, ok := LookupSOMElement(idx)
		if !ok {
			return "", fmt.Errorf("element index %d not found; call read_som first", idx)
		}
		cx := el.X + el.Width/2
		cy := el.Y + el.Height/2
		return fmt.Sprintf("click(%d, %d)\n", cx, cy), nil

	case "run_applescript":
		return "", fmt.Errorf("run_applescript is macOS-only and unavailable on Linux; use run_command or ui_control instead")

	case "run_script":
		return "", fmt.Errorf("run_script (macOS JSContext) is unavailable on Linux; use ui_control (Python) or granular CUA tools instead")

	default:
		return "", fmt.Errorf("unsupported granular CUA tool: %s", name)
	}
}

func numArg(args map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		switch v := args[k].(type) {
		case float64:
			return v, true
		case float32:
			return float64(v), true
		case int:
			return float64(v), true
		case int64:
			return float64(v), true
		case json.Number:
			if f, err := v.Float64(); err == nil {
				return f, true
			}
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

func intVal(args map[string]any, def int, keys ...string) int {
	if f, ok := numArg(args, keys...); ok {
		return int(f)
	}
	return def
}

func strVal(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func boolVal(args map[string]any, keys ...string) bool {
	for _, k := range keys {
		switch v := args[k].(type) {
		case bool:
			return v
		case string:
			return strings.EqualFold(strings.TrimSpace(v), "true")
		}
	}
	return false
}

func strSliceVal(args map[string]any, keys ...string) []string {
	for _, k := range keys {
		switch raw := args[k].(type) {
		case []string:
			return raw
		case []any:
			out := make([]string, 0, len(raw))
			for _, it := range raw {
				if s, ok := it.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
	}
	return nil
}

func formatNum(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}
