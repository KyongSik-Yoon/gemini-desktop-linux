package cua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Window는 지금 화면에 보이는 창 하나다.
type Window struct {
	Class   string
	X, Y    int
	W, H    int
	Focused bool
	// PID와 Title은 단추 이름을 찾을 때 창을 가려내는 데 쓴다. 이 앱의 작은 창에는 없다.
	PID   int
	Title string
}

// Screen은 앱 허락을 판단하는 데 쓰는 화면 상태다.
type Screen struct {
	Locked    bool
	NoDisplay bool
	// Windows는 보이는 창만, 위에 놓인 순서대로 담는다.
	Windows []Window
	// Displays는 켜진 모니터다.
	Displays                  []Display
	minX, minY, width, height int
}

type hyprMonitor struct {
	ID              int     `json:"id"`
	Name            string  `json:"name"`
	Focused         bool    `json:"focused"`
	X               int     `json:"x"`
	Y               int     `json:"y"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	Scale           float64 `json:"scale"`
	DPMSStatus      *bool   `json:"dpmsStatus"`
	Disabled        bool    `json:"disabled"`
	ActiveWorkspace struct {
		Name string `json:"name"`
	} `json:"activeWorkspace"`
	SpecialWorkspace struct {
		Name string `json:"name"`
	} `json:"specialWorkspace"`
}

type hyprClient struct {
	Class     string `json:"class"`
	PID       int    `json:"pid"`
	Title     string `json:"title"`
	At        [2]int `json:"at"`
	Size      [2]int `json:"size"`
	Mapped    bool   `json:"mapped"`
	Hidden    bool   `json:"hidden"`
	Floating  bool   `json:"floating"`
	Pinned    bool   `json:"pinned"`
	Workspace struct {
		Name string `json:"name"`
	} `json:"workspace"`
	// fullscreen은 버전에 따라 숫자나 참·거짓으로 온다.
	Fullscreen     any `json:"fullscreen"`
	FocusHistoryID int `json:"focusHistoryID"`
}

// ErrNoWindowList는 창 목록을 알려 주지 않는 데스크톱(Hyprland이 아님)이라는 뜻이다. 잠깐의 실패와 구분한다.
var ErrNoWindowList = errors.New("이 데스크톱은 창 목록을 알려 주지 않습니다")

// ReadScreen은 잠금·모니터·보이는 창을 읽는다. 창 주인을 알 수 없는 환경이면 오류를 돌려준다.
func ReadScreen(ctx context.Context) (*Screen, error) {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	monitors := screenCommand(cctx, "hyprctl", "monitors", "-j")
	if !onHyprland(monitors.Env) {
		return nil, ErrNoWindowList
	}
	monOut, err := monitors.Output()
	if err != nil {
		return nil, fmt.Errorf("화면 정보를 읽을 수 없습니다: %w", err)
	}
	clientOut, err := screenCommand(cctx, "hyprctl", "clients", "-j").Output()
	if err != nil {
		return nil, fmt.Errorf("창 목록을 읽을 수 없습니다: %w", err)
	}
	scr, err := parseScreen(monOut, clientOut)
	if err != nil {
		return nil, err
	}
	layerOut, err := screenCommand(cctx, "hyprctl", "layers", "-j").Output()
	if err != nil {
		return nil, fmt.Errorf("떠 있는 창을 읽을 수 없습니다: %w", err)
	}
	own, err := parseOwnLayers(layerOut)
	if err != nil {
		return nil, err
	}
	scr.Windows = append(own, scr.Windows...)
	// locked 명령이 없는 옛 버전은 "unknown request"를 돌려주므로 잠금으로 보지 않는다.
	if out, err := screenCommand(cctx, "hyprctl", "locked").Output(); err == nil {
		scr.Locked = strings.TrimSpace(string(out)) == "true"
	}
	return scr, nil
}

// QuickBarNamespace는 이 앱이 모든 창 위에 띄우는 작은 창의 이름이다(ui/src/quick.rs와 같아야 한다).
const QuickBarNamespace = "gemini-quick"

// parseOwnLayers는 이 앱이 띄운 작은 창을 찾는다. 보통 창 목록에는 나오지 않으므로 따로 읽어,
// Gemini가 거기 있는 허락 버튼이나 설정을 스스로 누르지 못하게 이 앱의 창으로 친다.
func parseOwnLayers(out []byte) ([]Window, error) {
	var monitors map[string]struct {
		Levels map[string][]struct {
			Namespace string `json:"namespace"`
			X         int    `json:"x"`
			Y         int    `json:"y"`
			W         int    `json:"w"`
			H         int    `json:"h"`
		} `json:"levels"`
	}
	if err := json.Unmarshal(out, &monitors); err != nil {
		return nil, fmt.Errorf("떠 있는 창 해석 실패: %w", err)
	}
	var own []Window
	for _, m := range monitors {
		for _, level := range m.Levels {
			for _, l := range level {
				if l.Namespace == QuickBarNamespace {
					own = append(own, Window{Class: "gemini-ui", X: l.X, Y: l.Y, W: l.W, H: l.H})
				}
			}
		}
	}
	return own, nil
}

func onHyprland(env []string) bool {
	if _, err := exec.LookPath("hyprctl"); err != nil {
		return false
	}
	if env == nil {
		env = os.Environ()
	}
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "HYPRLAND_INSTANCE_SIGNATURE="); ok && v != "" {
			return true
		}
	}
	return false
}

func parseScreen(monOut, clientOut []byte) (*Screen, error) {
	var mons []hyprMonitor
	if err := json.Unmarshal(monOut, &mons); err != nil {
		return nil, fmt.Errorf("화면 정보 해석 실패: %w", err)
	}
	var clients []hyprClient
	if err := json.Unmarshal(clientOut, &clients); err != nil {
		return nil, fmt.Errorf("창 목록 해석 실패: %w", err)
	}

	scr := &Screen{NoDisplay: true}
	visible := make(map[string]int) // 작업 공간 이름 -> 쌓인 높이
	maxX, maxY := math.MinInt, math.MinInt
	scr.minX, scr.minY = math.MaxInt, math.MaxInt
	for _, m := range mons {
		if m.Disabled {
			continue
		}
		if m.DPMSStatus == nil || *m.DPMSStatus {
			scr.NoDisplay = false
		}
		visible[m.ActiveWorkspace.Name] = 0
		if m.SpecialWorkspace.Name != "" {
			visible[m.SpecialWorkspace.Name] = 1
		}
		scale := m.Scale
		if scale <= 0 {
			scale = 1
		}
		d := Display{
			Name: m.Name, X: m.X, Y: m.Y, Focused: m.Focused,
			W: int(math.RoundToEven(float64(m.Width) / scale)), H: int(math.RoundToEven(float64(m.Height) / scale)),
		}
		if m.Name != "" && d.W > 0 && d.H > 0 && (m.DPMSStatus == nil || *m.DPMSStatus) {
			scr.Displays = append(scr.Displays, d)
		}
		scr.minX, scr.minY = min(scr.minX, m.X), min(scr.minY, m.Y)
		maxX, maxY = max(maxX, d.X+d.W), max(maxY, d.Y+d.H)
	}
	if maxX == math.MinInt {
		scr.minX, scr.minY, maxX, maxY = 0, 0, 1, 1
	}
	scr.width, scr.height = max(1, maxX-scr.minX), max(1, maxY-scr.minY)

	type stacked struct {
		win   Window
		layer int
		order int
	}
	var shown []stacked
	for _, c := range clients {
		base, onScreen := visible[c.Workspace.Name]
		if !c.Mapped || c.Hidden || (!onScreen && !c.Pinned) {
			continue
		}
		layer := base * 4
		if fs, _ := c.Fullscreen.(float64); fs > 0 || c.Fullscreen == true {
			layer++
		}
		if c.Floating {
			layer += 2
		}
		if c.Pinned {
			layer += 8
		}
		shown = append(shown, stacked{
			win: Window{
				Class: c.Class, X: c.At[0], Y: c.At[1], W: c.Size[0], H: c.Size[1],
				Focused: c.FocusHistoryID == 0, PID: c.PID, Title: c.Title,
			},
			layer: layer, order: c.FocusHistoryID,
		})
	}
	sort.SliceStable(shown, func(i, j int) bool {
		if shown[i].layer != shown[j].layer {
			return shown[i].layer > shown[j].layer
		}
		return shown[i].order < shown[j].order
	})
	for _, s := range shown {
		scr.Windows = append(scr.Windows, s.win)
	}
	return scr, nil
}

// FocusedClass는 키보드 입력을 받는 창의 클래스다. 없으면 빈 문자열이다.
func (s *Screen) FocusedClass() string {
	for _, w := range s.Windows {
		if w.Focused {
			return w.Class
		}
	}
	return ""
}

// ClassAt은 화면 좌표에 보이는 맨 위 창의 클래스다. 빈 바탕이면 빈 문자열이다.
func (s *Screen) ClassAt(x, y int) string {
	for _, w := range s.Windows {
		if w.contains(x, y) {
			return w.Class
		}
	}
	return ""
}

func (w *Window) contains(x, y int) bool {
	return x >= w.X && x < w.X+w.W && y >= w.Y && y < w.Y+w.H
}

// ClassAtNorm은 도구가 쓰는 0..999 좌표를 norm_to_abs(파이썬)와 같은 식으로 바꿔 창을 찾는다.
func (s *Screen) ClassAtNorm(nx, ny float64) string {
	conv := func(v float64, base, size int) int {
		v = max(0, min(999, v))
		return base + int(math.RoundToEven(v/999*float64(max(1, size-1))))
	}
	return s.ClassAt(conv(nx, s.minX, s.width), conv(ny, s.minY, s.height))
}

// PointArgs는 도구 호출이 건드리는 0..999 좌표를 돌려준다.
func PointArgs(name string, args map[string]any) [][2]float64 {
	pair := func(xKeys, yKeys []string) [][2]float64 {
		x, okX := numArg(args, xKeys...)
		y, okY := numArg(args, yKeys...)
		if !okX || !okY {
			return nil
		}
		return [][2]float64{{x, y}}
	}
	if name == "drag_and_drop" {
		return append(pair([]string{"start_x", "StartX"}, []string{"start_y", "StartY"}),
			pair([]string{"end_x", "EndX"}, []string{"end_y", "EndY"})...)
	}
	return pair([]string{"x", "X"}, []string{"y", "Y"})
}

// ElementIndexArg는 click_element가 가리키는 요소 번호다.
func ElementIndexArg(args map[string]any) int {
	return intVal(args, 0, "ElementIndex", "element_index", "index")
}

// AppNameArg는 open_app이 열려는 앱 이름이다.
func AppNameArg(args map[string]any) string {
	return strings.TrimSpace(strVal(args, "AppName", "app_name", "name"))
}

// DefaultBrowserDesktopID는 기본 웹 브라우저의 .desktop 이름이다.
func DefaultBrowserDesktopID(ctx context.Context) string {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := screenCommand(cctx, "xdg-settings", "get", "default-web-browser").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
