package cua

import "testing"

func TestParseScreenFindsWindowUnderPoint(t *testing.T) {
	mons := []byte(`[
	 {"x":1536,"y":0,"width":3840,"height":2160,"scale":1.5,"dpmsStatus":true,"activeWorkspace":{"name":"15"},"specialWorkspace":{"name":""}},
	 {"x":4096,"y":360,"width":4096,"height":2304,"scale":2.0,"dpmsStatus":false,"activeWorkspace":{"name":"2"},"specialWorkspace":{"name":""}}]`)
	clients := []byte(`[
	 {"class":"tiled","at":[1536,0],"size":[2560,1440],"mapped":true,"workspace":{"name":"15"},"fullscreen":0,"focusHistoryID":0},
	 {"class":"dialog","at":[2000,200],"size":[400,300],"mapped":true,"floating":true,"workspace":{"name":"15"},"fullscreen":0,"focusHistoryID":3},
	 {"class":"elsewhere","at":[1536,0],"size":[2560,1440],"mapped":true,"workspace":{"name":"9"},"fullscreen":0,"focusHistoryID":1},
	 {"class":"pinned","at":[2050,250],"size":[50,50],"mapped":true,"floating":true,"pinned":true,"workspace":{"name":"9"},"fullscreen":false,"focusHistoryID":5},
	 {"class":"right","at":[4096,360],"size":[2048,1152],"mapped":true,"workspace":{"name":"2"},"fullscreen":0,"focusHistoryID":2}]`)
	scr, err := parseScreen(mons, clients)
	if err != nil {
		t.Fatal(err)
	}
	if scr.NoDisplay || scr.FocusedClass() != "tiled" || len(scr.Windows) != 4 {
		t.Fatalf("화면 해석 불일치: %+v", scr)
	}
	for _, tc := range []struct {
		x, y int
		want string
	}{{1600, 1000, "tiled"}, {2010, 210, "dialog"}, {2060, 260, "pinned"}, {5000, 900, "right"}, {5000, 10, ""}} {
		if got := scr.ClassAt(tc.x, tc.y); got != tc.want {
			t.Errorf("ClassAt(%d,%d) = %q, want %q", tc.x, tc.y, got, tc.want)
		}
	}
	// 전체 바탕은 (1536,0)부터 4608x1512다.
	if got := scr.ClassAtNorm(0, 999); got != "" {
		t.Errorf("왼쪽 아래 빈 곳 = %q", got)
	}
	if got := scr.ClassAtNorm(999, 999); got != "right" {
		t.Errorf("오른쪽 아래 = %q", got)
	}
	if got := scr.ClassAtNorm(5, 5); got != "tiled" {
		t.Errorf("왼쪽 위 = %q", got)
	}
}

func TestParseScreenAllDisplaysOff(t *testing.T) {
	scr, err := parseScreen([]byte(`[{"width":100,"height":100,"scale":1,"dpmsStatus":false,"activeWorkspace":{"name":"1"}}]`), []byte(`[]`))
	if err != nil || !scr.NoDisplay {
		t.Fatalf("꺼진 화면을 알아채야 함: %+v, %v", scr, err)
	}
}

func TestOwnLayersCoverTheWindowsBelow(t *testing.T) {
	scr, err := parseScreen(
		[]byte(`[{"name":"DP-1","x":0,"y":0,"width":1000,"height":1000,"scale":1,"activeWorkspace":{"name":"1"}}]`),
		[]byte(`[{"class":"browser","at":[0,0],"size":[1000,1000],"mapped":true,"workspace":{"name":"1"},"focusHistoryID":0}]`))
	if err != nil {
		t.Fatal(err)
	}
	own, err := parseOwnLayers([]byte(`{"DP-1":{"levels":{
	 "2":[{"namespace":"waybar","x":0,"y":0,"w":1000,"h":26}],
	 "3":[{"namespace":"gemini-quick","x":300,"y":2,"w":400,"h":28}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	scr.Windows = append(own, scr.Windows...)
	if got := scr.ClassAt(500, 10); got != "gemini-ui" {
		t.Errorf("작은 창 위 = %q", got)
	}
	if got := scr.ClassAt(100, 10); got != "browser" {
		t.Errorf("작은 창 옆 = %q", got)
	}
	// 작은 창이 떠 있어도 키보드는 아래 앱이 받는다.
	if got := scr.FocusedClass(); got != "browser" {
		t.Errorf("키보드를 받는 창 = %q", got)
	}
}
