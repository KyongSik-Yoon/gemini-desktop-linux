package cua

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrCannotReveal은 사용자를 방해하지 않고는 창을 보이게 할 수 없다는 뜻이다.
var ErrCannotReveal = errors.New("창을 방해 없이 보이게 할 수 없습니다")

// ChromeClass는 크롬 창의 클래스다.
const ChromeClass = "google-chrome"

const revealTimeout = 3 * time.Second

type revealMonitor struct {
	ID              int        `json:"id"`
	Focused         bool       `json:"focused"`
	ActiveWorkspace revealSpot `json:"activeWorkspace"`
}

type revealSpot struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type revealClient struct {
	Address   string     `json:"address"`
	Class     string     `json:"class"`
	Mapped    bool       `json:"mapped"`
	Hidden    bool       `json:"hidden"`
	Monitor   int        `json:"monitor"`
	Workspace revealSpot `json:"workspace"`
}

func (s revealSpot) focus() string {
	name := s.Name
	if s.ID <= 0 {
		name = "name:" + name
	}
	return `hl.dsp.focus({ workspace = ` + luaString(name) + ` })`
}

func focusWindow(address string) string {
	return `hl.dsp.focus({ window = ` + luaString("address:"+address) + ` })`
}

// luaString은 Lua 글자로 싼다. 작업 공간 이름은 사용자가 마음대로 지을 수 있다.
func luaString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, ";", `\59`).Replace(s) + `"`
}

type desktopState struct {
	monitors []revealMonitor
	clients  []revealClient
	active   revealClient
	x, y     int
}

func hyprJSON(ctx context.Context, what string, into any) error {
	out, err := screenCommand(ctx, "hyprctl", what, "-j").Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(out, into)
}

func readDesktop(ctx context.Context) (st desktopState, err error) {
	var cursor struct{ X, Y int }
	if err = errors.Join(hyprJSON(ctx, "monitors", &st.monitors), hyprJSON(ctx, "clients", &st.clients),
		hyprJSON(ctx, "activewindow", &st.active), hyprJSON(ctx, "cursorpos", &cursor)); err != nil {
		return st, fmt.Errorf("화면 상태를 읽지 못했습니다: %w", err)
	}
	st.x, st.y = cursor.X, cursor.Y
	return st, nil
}

func (st *desktopState) monitor(id int) *revealMonitor {
	for i := range st.monitors {
		if st.monitors[i].ID == id {
			return &st.monitors[i]
		}
	}
	return nil
}

// dispatch는 여러 일을 한 번에 시킨다. 따로 보내면 그 사이에 친 글이 엉뚱한 창으로 들어간다.
func dispatch(ctx context.Context, exprs ...string) error {
	for i, e := range exprs {
		exprs[i] = "dispatch " + e
	}
	out, err := screenCommand(ctx, "hyprctl", "--batch", strings.Join(exprs, ";")).Output()
	if err != nil {
		return err
	}
	for word := range strings.FieldsSeq(string(out)) {
		if word != "ok" {
			return fmt.Errorf("창 관리자가 거절했습니다: %.200s", strings.TrimSpace(string(out)))
		}
	}
	return nil
}

// backTo는 쓰던 창과 화살표를 제자리로 돌리는 일들이다.
func (st *desktopState) backTo() []string {
	var out []string
	if st.active.Address != "" {
		out = append(out, focusWindow(st.active.Address))
	} else {
		for _, m := range st.monitors {
			if m.Focused {
				out = append(out, m.ActiveWorkspace.focus())
			}
		}
	}
	return append(out, fmt.Sprintf(`hl.dsp.cursor.move({ x = %d, y = %d })`, st.x, st.y))
}

// RevealWindow는 다른 모니터에 숨어 있는 창을 잠깐 보이게 한다. 키보드 초점과 마우스 화살표는 쓰던 자리에 둔다.
// 같은 클래스의 창이 여럿이면 ready가 참이 되는 창을 찾는다. restore는 원래 작업 공간으로 되돌린다.
// 지금 쓰는 모니터에 있는 창은 보이게 하지 않는다. 쓰던 화면이 가려지고 치던 글이 그 창으로 들어간다.
func RevealWindow(ctx context.Context, class string, ready func() bool) (restore func(), err error) {
	if !onHyprland(sessionEnviron()) {
		return nil, ErrCannotReveal
	}
	cctx, cancel := context.WithTimeout(ctx, revealTimeout)
	defer cancel()
	st, err := readDesktop(cctx)
	if err != nil {
		return nil, err
	}
	for _, c := range st.clients {
		mon := st.monitor(c.Monitor)
		if c.Class != class || !c.Mapped || c.Hidden || mon == nil || mon.Focused ||
			c.Workspace.Name == mon.ActiveWorkspace.Name || strings.HasPrefix(c.Workspace.Name, "special") {
			continue
		}
		undo := func() { hideAgain(c, mon.ActiveWorkspace) }
		dctx, done := context.WithTimeout(ctx, revealTimeout)
		now, err := readDesktop(dctx) // 앞 창을 확인하는 사이 사용자가 다른 창으로 옮겼을 수 있다
		if err == nil && now.monitor(c.Monitor) != nil && !now.monitor(c.Monitor).Focused {
			err = dispatch(dctx, append([]string{focusWindow(c.Address)}, now.backTo()...)...)
		} else if err == nil {
			err = ErrCannotReveal
		}
		done()
		if err != nil {
			undo()
			return nil, err
		}
		if ready() {
			return undo, nil
		}
		undo()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, ErrCannotReveal
}

// hideAgain은 보이게 했던 창을 다시 숨긴다. 그 사이 사용자가 그 모니터로 옮겨 갔으면 건드리지 않는다.
// 부르는 일이 끊겨도 되돌려야 하므로 따로 시간을 쓴다.
func hideAgain(c revealClient, back revealSpot) {
	ctx, cancel := context.WithTimeout(context.Background(), revealTimeout)
	defer cancel()
	now, err := readDesktop(ctx)
	if err != nil {
		fmt.Printf("[cua] 창을 되돌리지 못함: %v\n", err)
		return
	}
	mon := now.monitor(c.Monitor)
	if mon == nil || mon.Focused || mon.ActiveWorkspace.Name != c.Workspace.Name {
		return
	}
	if err := dispatch(ctx, append([]string{back.focus()}, now.backTo()...)...); err != nil {
		fmt.Printf("[cua] 창을 되돌리지 못함: %v\n", err)
	}
}
