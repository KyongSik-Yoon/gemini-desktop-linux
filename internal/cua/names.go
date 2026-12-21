package cua

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// namesScript는 앞 창의 이름 있는 것들을 읽는 도우미다. pyatspi 가 없는 PC가 많아 gi(Atspi)를 쓴다.
//
//go:embed names.py
var namesScript string

// TargetError는 이름으로 누를 것을 찾지 못했다는 뜻이다. 모델은 사진을 보고 이어서 하면 된다.
type TargetError struct{ msg string }

func (e *TargetError) Error() string { return e.msg }

// ErrNoNames는 이 PC에서 이름을 읽을 수 없다는 뜻이다.
var ErrNoNames = &TargetError{msg: "names cannot be read on this computer, so target does not work here. Use x and y from the picture instead"}

// 찾지 못하면 창이 뜨거나 메뉴가 열리는 중일 수 있어 잠깐 다시 찾는다.
var (
	findRetry = 1500 * time.Millisecond
	findEvery = 150 * time.Millisecond
)

// askWait는 도우미 답을 기다리는 시간이다. 도우미는 1.2초에서 읽기를 끊는다.
const askWait = 4 * time.Second

type nameItem struct {
	Name  string `json:"name"`
	Role  string `json:"role"`
	Frame int    `json:"frame"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	W     int    `json:"w"`
	H     int    `json:"h"`
}

type nameFrame struct {
	Name string `json:"name"`
	W    int    `json:"w"`
	H    int    `json:"h"`
}

type nameTree struct {
	Error  string      `json:"error"`
	Frames []nameFrame `json:"frames"`
	Items  []nameItem  `json:"items"`
}

// Finder는 앞 창에서 이름으로 누를 곳을 찾는다. 묶음 동작 하나 동안 도우미를 한 번만 띄운다.
type Finder struct {
	screen func(ctx context.Context) (*Screen, error)
	read   func(ctx context.Context, pid int) (*nameTree, error)

	mu   sync.Mutex
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Reader
	dead bool
}

// NewFinder는 처음 찾을 때 도우미를 띄운다. 다 쓰면 Close 를 불러야 한다.
func NewFinder() *Finder {
	f := &Finder{screen: ReadScreen}
	f.read = f.ask
	return f
}

// Close는 도우미를 끈다.
func (f *Finder) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopLocked()
}

func (f *Finder) stopLocked() {
	if f.cmd == nil {
		return
	}
	_ = f.in.Close()
	_ = f.cmd.Process.Kill()
	_ = f.cmd.Wait()
	f.cmd, f.in, f.out = nil, nil, nil
}

func (f *Finder) ask(ctx context.Context, pid int) (*nameTree, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dead {
		return nil, ErrNoNames
	}
	if f.cmd == nil {
		// 도우미는 이 묶음 동안 계속 쓰므로 요청 ctx 에 묶지 않는다. 끝은 Close 가 맡는다.
		cmd := screenCommand(context.Background(), "python3", "-I", "-c", namesScript)
		in, err := cmd.StdinPipe()
		if err != nil {
			f.dead = true
			return nil, ErrNoNames
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			f.dead = true
			return nil, ErrNoNames
		}
		if err := cmd.Start(); err != nil {
			f.dead = true
			return nil, ErrNoNames
		}
		f.cmd, f.in, f.out = cmd, in, bufio.NewReaderSize(out, 1<<20)
	}
	type reply struct {
		line []byte
		err  error
	}
	got := make(chan reply, 1)
	go func(in io.Writer, out *bufio.Reader) {
		if _, err := fmt.Fprintf(in, "{\"pid\": %d}\n", pid); err != nil {
			got <- reply{err: err}
			return
		}
		line, err := out.ReadBytes('\n')
		got <- reply{line: line, err: err}
	}(f.in, f.out)
	limit := time.NewTimer(askWait)
	defer limit.Stop()
	var r reply
	select {
	case r = <-got:
	case <-limit.C:
		r.err = errors.New("timeout")
	case <-ctx.Done():
		f.stopLocked() // 읽던 줄이 남으므로 다음에는 새로 띄운다
		return nil, ctx.Err()
	}
	if r.err != nil {
		f.stopLocked()
		f.dead = true
		return nil, ErrNoNames
	}
	var tree nameTree
	if err := json.Unmarshal(r.line, &tree); err != nil || tree.Error != "" {
		if tree.Error == "no_atspi" {
			f.dead = true
		}
		return nil, ErrNoNames
	}
	return &tree, nil
}

// Find는 앞 창에서 target 이라는 이름의 것을 찾아 가운데를 다른 도구가 쓰는 데스크톱 0..999 좌표로 돌려준다.
func (f *Finder) Find(ctx context.Context, target string) (float64, float64, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return 0, 0, &TargetError{msg: "target is empty"}
	}
	stop := time.Now().Add(findRetry)
	for {
		x, y, err := f.findOnce(ctx, target)
		var miss *missError
		if err == nil || !errors.As(err, &miss) || time.Now().After(stop) {
			if miss != nil {
				return 0, 0, &TargetError{msg: miss.Error()}
			}
			return x, y, err
		}
		select {
		case <-time.After(findEvery):
		case <-ctx.Done():
			return 0, 0, ctx.Err()
		}
	}
}

// errNoWindows는 창 목록을 읽지 못했다는 뜻이다. 까닭(ErrNoWindowList 등)을 함께 담는다.
var errNoWindows = errors.New("window list unreadable")

// missError는 아직 못 찾았다는 뜻이다. 다시 찾아볼 만하다.
type missError struct{ msg string }

func (e *missError) Error() string { return e.msg }

// frontItems는 앞 창과, 그 창에서 이름이 있고 보이는 것들이다.
func (f *Finder) frontItems(ctx context.Context) (*Screen, *Window, []nameItem, error) {
	scr, err := f.screen(ctx)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %w", errNoWindows, err)
	}
	var win *Window
	for i := range scr.Windows {
		if scr.Windows[i].Focused && scr.Windows[i].PID > 0 {
			win = &scr.Windows[i]
			break
		}
	}
	if win == nil {
		return nil, nil, nil, &missError{msg: "no window is in front"}
	}
	tree, err := f.read(ctx, win.PID)
	if err != nil {
		return nil, nil, nil, err
	}
	frame, ok := pickFrame(tree.Frames, win)
	if !ok {
		return nil, nil, nil, &missError{msg: fmt.Sprintf("the names of the %s window cannot be read. Use x and y from the picture instead", win.Class)}
	}
	var mine []nameItem
	for _, it := range tree.Items {
		if it.Frame == frame {
			mine = append(mine, it)
		}
	}
	return scr, win, mine, nil
}

// Names는 앞 창에서 지금 이름으로 누를 수 있는 것들의 이름이다. 아이콘 단추처럼 사진에 글자가 없는 것도
// 모델이 이름으로 누를 수 있게 사진과 함께 알려 준다. 읽을 수 없으면 비어 있다.
// class가 있으면 앞 창이 그 앱일 때만 읽는다(문지기가 허락한 앱).
func (f *Finder) Names(ctx context.Context, class string) []string {
	_, win, items, err := f.frontItems(ctx)
	if err != nil || (class != "" && win.Class != class) {
		return nil
	}
	return pressableNames(items)
}

func (f *Finder) findOnce(ctx context.Context, target string) (float64, float64, error) {
	scr, win, mine, err := f.frontItems(ctx)
	var miss *missError
	if errors.As(err, &miss) {
		return 0, 0, &missError{msg: fmt.Sprintf("%s, so %q was not found", strings.TrimSuffix(miss.msg, ". Use x and y from the picture instead"), target)}
	}
	if errors.Is(err, errNoWindows) {
		return 0, 0, &TargetError{msg: "the window list cannot be read, so target does not work here. Use x and y from the picture instead"}
	}
	if err != nil {
		return 0, 0, err
	}
	hits := matchName(mine, target)
	switch len(hits) {
	case 0:
		return 0, 0, &missError{msg: fmt.Sprintf("nothing named %q is visible in the %s window.%s", target, win.Class, nameHint(mine))}
	case 1:
	default:
		return 0, 0, &TargetError{msg: fmt.Sprintf("%d visible elements are named %q in the %s window. Use x and y from the picture instead", len(hits), target, win.Class)}
	}
	it := hits[0]
	px, py := win.X+it.X+it.W/2, win.Y+it.Y+it.H/2
	if !win.contains(px, py) {
		return 0, 0, &missError{msg: fmt.Sprintf("%q is outside the visible part of the %s window. Scroll to it or use x and y from the picture", target, win.Class)}
	}
	nx, ny := scr.normOf(px, py)
	return nx, ny, nil
}

// pickFrame은 앞 창에 맞는 접근성 창을 고른다. 이름(창 제목)이 같거나, 하나뿐이거나, 크기가 같은 것이다.
func pickFrame(frames []nameFrame, win *Window) (int, bool) {
	if len(frames) == 1 {
		return 0, true
	}
	pick := func(ok func(nameFrame) bool) (int, bool) {
		found := -1
		for i, fr := range frames {
			if ok(fr) {
				if found >= 0 {
					return 0, false
				}
				found = i
			}
		}
		return found, found >= 0
	}
	if title := strings.TrimSpace(win.Title); title != "" {
		if i, ok := pick(func(fr nameFrame) bool { return fr.Name == title }); ok {
			return i, true
		}
	}
	near := func(a, b int) bool { return a-b <= 2 && b-a <= 2 }
	return pick(func(fr nameFrame) bool { return near(fr.W, win.W) && near(fr.H, win.H) })
}

// pressable은 누를 수 있는 것의 역할이다. 같은 이름의 글자(label)보다 먼저 고른다.
var pressable = []string{
	"push button", "button", "toggle button", "check box", "radio button", "menu item", "check menu item",
	"radio menu item", "menu", "link", "page tab", "list item", "table cell", "tree item", "combo box",
	"entry", "text", "password text", "spin button", "slider", "icon", "tool bar item",
}

// matchName은 이름이 같은 것을 고른다. 똑같은 이름이 없을 때만 대소문자·기호 이름을 너그럽게 본다.
// 같은 자리에 겹쳐 있는 것(단추와 그 안의 글자)은 하나로 친다.
func matchName(items []nameItem, target string) []nameItem {
	for _, same := range []func(string) bool{
		func(name string) bool { return name == target },
		func(name string) bool { return canonName(name) == canonName(target) },
	} {
		var hits, pressed []nameItem
		for _, it := range items {
			if same(it.Name) {
				hits = append(hits, it)
				if slices.Contains(pressable, it.Role) {
					pressed = append(pressed, it)
				}
			}
		}
		if len(pressed) > 0 {
			hits = pressed
		}
		if hits = dropOverlaps(hits); len(hits) > 0 {
			return hits
		}
	}
	return nil
}

// dropOverlaps는 가운데가 앞의 것 안에 들어가는 것을 뺀다.
func dropOverlaps(items []nameItem) []nameItem {
	var out []nameItem
	for _, it := range items {
		if !slices.ContainsFunc(out, it.middleIn) {
			out = append(out, it)
		}
	}
	return out
}

// middleIn은 가운데가 o 안에 들어가는지다.
func (it nameItem) middleIn(o nameItem) bool {
	cx, cy := it.X+it.W/2, it.Y+it.H/2
	return cx >= o.X && cx < o.X+o.W && cy >= o.Y && cy < o.Y+o.H
}

// symbolNames는 단추 글자와 접근성 이름이 다른 경우다(계산기는 "+"를 "Add"로 알린다).
var symbolNames = map[string]string{
	"+": "add", "plus": "add",
	"-": "subtract", "−": "subtract", "minus": "subtract",
	"*": "multiply", "×": "multiply", "times": "multiply",
	"/": "divide", "÷": "divide",
	"=": "equals", "equal": "equals",
	".": "point", "decimal point": "point", "decimal": "point",
	"%": "percent",
	"±": "toggle sign", "+/-": "toggle sign",
	"c": "clear", "ac": "all clear",
	"⌫": "backspace", "back": "backspace",
}

func canonName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer("_", "", "&", "").Replace(s)
	s = strings.TrimSuffix(strings.TrimSuffix(s, "…"), "...")
	s = strings.Join(strings.Fields(s), " ")
	if v, ok := symbolNames[s]; ok {
		return v
	}
	return s
}

// pressableNames는 누를 수 있는 것의 이름을 겹치지 않게 40개까지 모은다.
func pressableNames(items []nameItem) []string {
	var names []string
	for _, it := range items {
		if slices.Contains(pressable, it.Role) && !slices.Contains(names, it.Name) {
			names = append(names, it.Name)
			if len(names) == 40 {
				break
			}
		}
	}
	return names
}

// nameHint는 못 찾았을 때 모델이 고쳐 부를 수 있게 보이는 이름 몇 개를 알려 준다.
func nameHint(items []nameItem) string {
	names := pressableNames(items)
	if len(names) == 0 {
		return " Use x and y from the picture instead."
	}
	quoted, _ := json.Marshal(names)
	return " Names that can be clicked there now: " + string(quoted) + "."
}

// normOf는 데스크톱 좌표를 norm_to_abs(파이썬)가 되돌리는 0..999 좌표로 바꾼다. 소수로 두어 자리를 잃지 않는다.
func (s *Screen) normOf(px, py int) (float64, float64) {
	conv := func(v, base, size int) float64 {
		return math.Max(0, math.Min(999, float64(v-base)*999/float64(max(1, size-1))))
	}
	return conv(px, s.minX, s.width), conv(py, s.minY, s.height)
}
