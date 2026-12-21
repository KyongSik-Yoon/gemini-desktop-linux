package cua

import (
	"context"
	"errors"
	"math"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// calcScreen은 1.5배 모니터 위의 계산기 창 하나가 앞에 있는 화면이다(실측 자리).
func calcScreen(t *testing.T) *Screen {
	t.Helper()
	mons := []byte(`[{"name":"A","x":4096,"y":360,"width":4096,"height":2304,"scale":2,"dpmsStatus":true,"activeWorkspace":{"name":"1"}},
		{"name":"B","x":1536,"y":0,"width":3840,"height":2160,"scale":1.5,"focused":true,"dpmsStatus":true,"activeWorkspace":{"name":"2"}}]`)
	clients := []byte(`[{"class":"omacalc","pid":42,"title":"Calculator","at":[2616,449],"size":[400,568],"mapped":true,"workspace":{"name":"2"},"focusHistoryID":0},
		{"class":"other","pid":7,"title":"Other","at":[1600,100],"size":[500,500],"mapped":true,"workspace":{"name":"2"},"focusHistoryID":1}]`)
	scr, err := parseScreen(mons, clients)
	if err != nil {
		t.Fatal(err)
	}
	return scr
}

func calcTree() *nameTree {
	return &nameTree{
		Frames: []nameFrame{{Name: "Calculator", W: 400, H: 568}},
		Items: []nameItem{
			{Name: "12 + 34", Role: "label", X: 20, Y: 20, W: 360, H: 40},
			{Name: "1", Role: "button", X: 20, Y: 412, W: 81, H: 62},
			{Name: "Add", Role: "button", X: 299, Y: 412, W: 81, H: 62},
			{Name: "Equals", Role: "button", X: 299, Y: 486, W: 81, H: 62},
			{Name: "Open…", Role: "push button", X: 100, Y: 100, W: 118, H: 44},
			{Name: "Open…", Role: "label", X: 100, Y: 100, W: 54, H: 24},
		},
	}
}

func fakeFinder(scr *Screen, trees ...*nameTree) (*Finder, *int) {
	n := 0
	f := &Finder{
		screen: func(context.Context) (*Screen, error) { return scr, nil },
		read: func(_ context.Context, pid int) (*nameTree, error) {
			if pid != 42 {
				return nil, errors.New("다른 창을 읽음")
			}
			tr := trees[min(n, len(trees)-1)]
			n++
			if tr == nil {
				return nil, ErrNoNames
			}
			return tr, nil
		},
	}
	return f, &n
}

// toPixel은 norm_to_abs(파이썬)와 같은 식으로 0..999 좌표를 데스크톱 픽셀로 되돌린다.
func toPixel(scr *Screen, nx, ny float64) (int, int) {
	return scr.minX + int(math.RoundToEven(nx/999*float64(scr.width-1))),
		scr.minY + int(math.RoundToEven(ny/999*float64(scr.height-1)))
}

func TestFindClicksTheMiddleOfTheNamedButton(t *testing.T) {
	scr := calcScreen(t)
	f, _ := fakeFinder(scr, calcTree())
	for target, want := range map[string][2]int{
		"Add":    {2616 + 299 + 40, 449 + 412 + 31},
		"+":      {2616 + 299 + 40, 449 + 412 + 31}, // 기호로 불러도 된다
		"equals": {2616 + 299 + 40, 449 + 486 + 31},
		"1":      {2616 + 20 + 40, 449 + 412 + 31},
		"Open":   {2616 + 100 + 59, 449 + 100 + 22}, // 단추와 그 안 글자는 하나로 친다
	} {
		nx, ny, err := f.Find(context.Background(), target)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if x, y := toPixel(scr, nx, ny); abs(x-want[0]) > 1 || abs(y-want[1]) > 1 {
			t.Fatalf("%s: (%d,%d) 기대 %v", target, x, y, want)
		}
		if got := scr.ClassAtNorm(nx, ny); got != "omacalc" {
			t.Fatalf("%s: 문지기가 보는 창이 %q", target, got)
		}
	}
}

func abs(v int) int { return max(v, -v) }

func TestNamesListsWhatCanBeClicked(t *testing.T) {
	f, _ := fakeFinder(calcScreen(t), calcTree())
	if got := strings.Join(f.Names(context.Background(), "omacalc"), ","); got != "1,Add,Equals,Open…" {
		t.Fatalf("누를 수 있는 이름만, 한 번씩: %s", got)
	}
	if got := f.Names(context.Background(), "other"); got != nil {
		t.Fatalf("허락받은 앱이 앞에 없으면 읽지 않는다: %v", got)
	}
}

func TestFindWaitsForTheWindowToShowTheName(t *testing.T) {
	defer func(r, e time.Duration) { findRetry, findEvery = r, e }(findRetry, findEvery)
	findRetry, findEvery = time.Second, time.Millisecond
	empty := &nameTree{Frames: []nameFrame{{Name: "Calculator", W: 400, H: 568}}}
	f, n := fakeFinder(calcScreen(t), empty, empty, calcTree())
	if _, _, err := f.Find(context.Background(), "Add"); err != nil || *n != 3 {
		t.Fatalf("뜰 때까지 다시 찾아야 함: %v, %d번", err, *n)
	}
}

func TestFindSaysWhatIsMissing(t *testing.T) {
	defer func(r time.Duration) { findRetry = r }(findRetry)
	findRetry = 0
	scr := calcScreen(t)
	ambiguous := calcTree()
	ambiguous.Items = append(ambiguous.Items, nameItem{Name: "Add", Role: "button", X: 20, Y: 486, W: 81, H: 62})
	outside := calcTree()
	outside.Items = append(outside.Items, nameItem{Name: "Far", Role: "button", X: 20, Y: 900, W: 81, H: 62})
	two := calcTree()
	two.Frames = append(two.Frames, nameFrame{Name: "Settings", W: 300, H: 200})
	two.Items = append(two.Items, nameItem{Name: "Theme", Role: "button", Frame: 1, X: 5, Y: 5, W: 50, H: 20})
	for _, c := range []struct {
		tree   *nameTree
		target string
		want   string
	}{
		{calcTree(), "Multiply", `nothing named "Multiply" is visible in the omacalc window. Names that can be clicked there now: ["1","Add","Equals","Open…"]`},
		{ambiguous, "Add", `2 visible elements are named "Add"`},
		{outside, "Far", "outside the visible part"},
		{two, "Theme", `nothing named "Theme"`}, // 다른 창의 것은 누르지 않는다
		{nil, "Add", "names cannot be read"},
	} {
		f, _ := fakeFinder(scr, c.tree)
		_, _, err := f.Find(context.Background(), c.target)
		var te *TargetError
		if !errors.As(err, &te) || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v, 기대 %q", c.target, err, c.want)
		}
	}
}

func TestPickFrameMatchesTheFrontWindow(t *testing.T) {
	win := &Window{Title: "Calculator", W: 400, H: 568}
	frames := []nameFrame{{Name: "About", W: 300, H: 200}, {Name: "Calculator", W: 400, H: 568}}
	if i, ok := pickFrame(frames, win); !ok || i != 1 {
		t.Fatal("제목이 같은 창을 골라야 함")
	}
	// GTK4 는 창 이름을 비워 두므로 크기로 고른다.
	frames = []nameFrame{{Name: "", W: 875, H: 600}, {Name: "", W: 300, H: 200}}
	if i, ok := pickFrame(frames, &Window{Title: "Document Viewer", W: 876, H: 600}); !ok || i != 0 {
		t.Fatal("크기가 같은 창을 골라야 함")
	}
	if _, ok := pickFrame([]nameFrame{{W: 10, H: 10}, {W: 10, H: 10}}, &Window{W: 10, H: 10}); ok {
		t.Fatal("어느 창인지 모르면 고르지 않아야 함")
	}
}

func TestNamesHelperParses(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 없음")
	}
	cmd := exec.Command("python3", "-I", "-c", "import ast,sys; ast.parse(sys.stdin.read())")
	cmd.Stdin = strings.NewReader(namesScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("도우미 문법 오류: %v %s", err, out)
	}
}

func TestParseBusBool(t *testing.T) {
	if on, err := parseBusBool("b true\n"); !on || err != nil {
		t.Fatal("켜짐을 못 읽음")
	}
	if on, err := parseBusBool("b false"); on || err != nil {
		t.Fatal("꺼짐을 못 읽음")
	}
	if _, err := parseBusBool("Failed to get property"); err == nil {
		t.Fatal("모르는 답은 오류여야 함")
	}
}
