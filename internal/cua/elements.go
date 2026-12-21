package cua

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// SOMElement는 앞 창에서 누를 수 있는 것 하나다. 번호는 read_som 이 알려 주고 click_element 가 쓴다.
type SOMElement struct {
	Index int    `json:"index"`
	Role  string `json:"role"`
	Name  string `json:"name"`
	// ClickX와 ClickY는 다른 도구(click 등)가 쓰는 0..999 좌표의 가운데다. 화면 크기를 모르면 없다.
	ClickX *int `json:"x,omitempty"`
	ClickY *int `json:"y,omitempty"`
	// 데스크톱 좌표다. 모델이 0..999 좌표로 잘못 알고 누르지 않게 보내지 않는다.
	X      int `json:"-"`
	Y      int `json:"-"`
	Width  int `json:"-"`
	Height int `json:"-"`
}

const (
	maxElements    = 60
	maxElementName = 80
	elementsWait   = 2500 * time.Millisecond
)

var (
	somMu       sync.Mutex
	lastSOMList []SOMElement
)

// CollectSOMElements는 앞 창에서 누를 수 있는 것을 번호와 함께 읽고, click_element 가 쓰도록 기억한다.
func CollectSOMElements(ctx context.Context) ([]SOMElement, string) {
	elems, more := readElements(ctx)
	somMu.Lock()
	lastSOMList = slices.Clone(elems)
	somMu.Unlock()
	return elems, collectUIState(ctx, func(context.Context) ([]SOMElement, int) { return elems, more })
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

// readElements는 시험에서 바꿔 끼운다.
var readElements = frontElements

// frontElements는 앞 창에서 누를 수 있는 것들과, 너무 많아 뺀 개수다. 읽을 수 없으면 비어 있다.
func frontElements(ctx context.Context) ([]SOMElement, int) {
	ctx, cancel := context.WithTimeout(ctx, elementsWait)
	defer cancel()
	f := NewFinder()
	defer f.Close()
	return f.Elements(ctx)
}

// Elements는 앞 창에서 지금 보이고 누를 수 있는 것들이다. 다른 창에 가려졌거나 창 밖에 있는 것은 뺀다.
func (f *Finder) Elements(ctx context.Context) ([]SOMElement, int) {
	scr, win, items, err := f.frontItems(ctx)
	if errors.Is(err, ErrNoWindowList) {
		// 창 목록을 알려 주지 않는 데스크톱이다. 접근성 기능이 아는 앞 창과 화면 기준 자리를 쓴다.
		tree, err := f.read(ctx, 0)
		if err != nil {
			return nil, 0
		}
		return listElements(tree.Items, func(it nameItem) (SOMElement, bool) {
			return SOMElement{X: it.X, Y: it.Y}, true
		})
	}
	if err != nil || scr.Locked {
		return nil, 0
	}
	return listElements(items, func(it nameItem) (SOMElement, bool) {
		x, y := win.X+it.X, win.Y+it.Y
		px, py := x+it.W/2, y+it.H/2
		if !win.contains(px, py) || scr.ClassAt(px, py) != win.Class {
			return SOMElement{}, false
		}
		nx, ny := scr.normOf(px, py)
		cx, cy := int(math.Round(nx)), int(math.Round(ny))
		return SOMElement{X: x, Y: y, ClickX: &cx, ClickY: &cy}, true
	})
}

// listElements는 누를 수 있는 것만 골라 번호를 붙인다. 같은 이름이 같은 자리에 겹치면 하나로 친다.
func listElements(items []nameItem, place func(nameItem) (SOMElement, bool)) ([]SOMElement, int) {
	var out []SOMElement
	seen := make(map[string][]nameItem)
	more := 0
	for _, it := range items {
		if !slices.Contains(pressable, it.Role) || slices.ContainsFunc(seen[it.Name], it.middleIn) {
			continue
		}
		el, ok := place(it)
		if !ok {
			continue
		}
		seen[it.Name] = append(seen[it.Name], it)
		if len(out) == maxElements {
			more++
			continue
		}
		el.Index, el.Role, el.Name = len(out)+1, it.Role, it.Name
		if r := []rune(el.Name); len(r) > maxElementName {
			el.Name = string(r[:maxElementName])
		}
		el.Width, el.Height = it.W, it.H
		out = append(out, el)
	}
	return out, more
}

// describeElements는 화면 상태 글에 붙이는 목록이다. 사진에 글자가 없는 아이콘 단추도 이름과 자리를 알 수 있다.
// 줄 앞이 창 목록과 달라야 한다. 문지기(RedactUIState)가 "  - [" 뒤를 앱 이름으로 읽는다.
func describeElements(elems []SOMElement, more int) string {
	if len(elems) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("AccessibilityTree (what can be clicked in the front window; x and y are the same 0 to 999 coordinates that click uses):\n")
	for _, el := range elems {
		fmt.Fprintf(&sb, "  - %q %s", el.Name, el.Role)
		if el.ClickX != nil && el.ClickY != nil {
			fmt.Fprintf(&sb, " x=%d y=%d", *el.ClickX, *el.ClickY)
		}
		sb.WriteByte('\n')
	}
	if more > 0 {
		fmt.Fprintf(&sb, "  - and %d more\n", more)
	}
	return sb.String()
}
