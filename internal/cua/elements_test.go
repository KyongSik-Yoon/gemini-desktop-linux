package cua

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestElementsListWhatCanBeClickedInFront(t *testing.T) {
	scr := calcScreen(t)
	tree := calcTree()
	tree.Items = append(tree.Items,
		nameItem{Name: "Add", Role: "toggle button", X: 300, Y: 413, W: 79, H: 60}, // 같은 자리에 겹친 것
		nameItem{Name: "Close", Role: "button", X: 10, Y: 10, W: 20, H: 20},
		nameItem{Name: "Close", Role: "button", X: 200, Y: 10, W: 20, H: 20}, // 이름만 같은 다른 단추
		nameItem{Name: "Below", Role: "button", X: 20, Y: 900, W: 80, H: 60}) // 창 밖
	f, _ := fakeFinder(scr, tree)
	elems, more := f.Elements(context.Background())
	var got []string
	for i, el := range elems {
		if el.Index != i+1 {
			t.Errorf("번호는 1부터 차례대로: %d번째가 %d", i+1, el.Index)
		}
		got = append(got, el.Name)
		// 모델이 받는 0..999 좌표로 눌러도 단추 안이어야 한다.
		px, py := toPixel(scr, float64(*el.ClickX), float64(*el.ClickY))
		if px < el.X || px >= el.X+el.Width || py < el.Y || py >= el.Y+el.Height {
			t.Errorf("%s: (%d,%d)는 단추 밖: %+v", el.Name, px, py, el)
		}
	}
	if s := strings.Join(got, ","); s != "1,Add,Equals,Open…,Close,Close" || more != 0 {
		t.Fatalf("목록 = %s, 더 = %d", s, more)
	}
	if el := elems[1]; el.X != 2616+299 || el.Y != 449+412 {
		t.Fatalf("번호로 누르는 자리는 데스크톱 좌표: %+v", el)
	}
	out, _ := json.Marshal(elems[1])
	if want := fmt.Sprintf(`{"index":2,"role":"button","name":"Add","x":%d,"y":%d}`, *elems[1].ClickX, *elems[1].ClickY); string(out) != want {
		t.Fatalf("모델에게는 0..999 좌표만: %s", out)
	}
}

func TestElementsSkipWhatAnotherWindowCovers(t *testing.T) {
	scr := calcScreen(t)
	scr.Windows = append([]Window{{Class: "gemini-ui", X: 2616, Y: 449 + 400, W: 400, H: 200}}, scr.Windows...)
	f, _ := fakeFinder(scr, calcTree())
	elems, _ := f.Elements(context.Background())
	if len(elems) != 1 || elems[0].Name != "Open…" {
		t.Fatalf("다른 창에 가려진 단추가 남음: %+v", elems)
	}
	scr.Locked = true
	if elems, _ := f.Elements(context.Background()); elems != nil {
		t.Fatal("잠긴 화면에서는 읽지 않는다")
	}
}

func TestElementsStopAtTheLimit(t *testing.T) {
	tree := &nameTree{Frames: []nameFrame{{W: 400, H: 568}}}
	for i := range maxElements + 5 {
		tree.Items = append(tree.Items, nameItem{Name: fmt.Sprint("항목 ", i), Role: "list item", X: 0, Y: i * 5, W: 100, H: 5})
	}
	f, _ := fakeFinder(calcScreen(t), tree)
	elems, more := f.Elements(context.Background())
	if len(elems) != maxElements || more != 5 {
		t.Fatalf("%d개, 더 %d개", len(elems), more)
	}
	if text := describeElements(elems, more); !strings.Contains(text, "  - and 5 more\n") {
		t.Fatalf("더 있다고 알려야 함: %s", text)
	}
}

// 창 목록을 알려 주지 않는 데스크톱에서는 접근성 기능이 아는 앞 창과 화면 기준 자리를 쓴다.
func TestElementsWithoutAWindowList(t *testing.T) {
	f := &Finder{
		screen: func(context.Context) (*Screen, error) { return nil, ErrNoWindowList },
		read: func(_ context.Context, pid int) (*nameTree, error) {
			if pid != 0 {
				t.Errorf("pid = %d", pid)
			}
			return calcTree(), nil
		},
	}
	elems, _ := f.Elements(context.Background())
	if len(elems) != 4 || elems[1].X != 299 || elems[1].ClickX != nil {
		t.Fatalf("%+v", elems)
	}
	if text := describeElements(elems, 0); !strings.Contains(text, "  - \"Add\" button\n") {
		t.Fatalf("자리를 모르면 이름만: %s", text)
	}
}

func TestReadSOMThenClickElement(t *testing.T) {
	old := readElements
	defer func() { readElements = old }()
	f, _ := fakeFinder(calcScreen(t), calcTree())
	readElements = f.Elements
	elems, state := CollectSOMElements(context.Background())
	if len(elems) != 4 || !strings.Contains(state, `"Add" button x=`) {
		t.Fatalf("elems=%+v state=%s", elems, state)
	}
	code, err := BuildGranularActionScript("click_element", map[string]any{"ElementIndex": float64(2)})
	if want := fmt.Sprintf("click(%d, %d)\n", 2616+299+40, 449+412+31); err != nil || code != want {
		t.Fatalf("code=%q want=%q err=%v", code, want, err)
	}
}

// 묶음의 중간 동작마다 이름을 읽으면 빠른 모드가 동작마다 느려진다.
func TestMiddleStepsDoNotReadNames(t *testing.T) {
	old := readElements
	defer func() { readElements = old }()
	n := 0
	readElements = func(context.Context) ([]SOMElement, int) { n++; return nil, 0 }
	if _, err := RunUIControl(context.Background(), "pass", false); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("사진을 안 보내는 동작에서 이름을 %d번 읽음", n)
	}
}
