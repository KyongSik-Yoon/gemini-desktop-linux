package cua

import (
	"strings"
	"testing"
)

func TestIsGranularToolCoversAll25OfficialTools(t *testing.T) {
	official := []string{
		"click", "double_click", "triple_click", "right_click", "middle_click",
		"mouse_down", "mouse_up", "move", "drag_and_drop", "scroll",
		"type", "press_key", "key_down", "key_up", "hotkey",
		"wait", "take_screenshot", "open_app", "read_screen", "read_som",
		"click_element", "get_clipboard", "set_clipboard", "run_applescript", "run_script",
	}
	for _, name := range official {
		if !IsGranularTool(name) {
			t.Fatalf("공식 세분화 CUA 도구 누락: %s", name)
		}
	}
	if IsGranularTool("run_command") || IsGranularTool("ui_control") {
		t.Fatal("비대상 도구가 세분화 CUA로 오판되었습니다")
	}
}

func TestBuildGranularActionScriptSecurityAndMapping(t *testing.T) {
	// 1) 정규화 좌표 클릭 매핑
	code, err := BuildGranularActionScript("double_click", map[string]any{"x": 500, "y": 250})
	if err != nil {
		t.Fatalf("double_click 생성 실패: %v", err)
	}
	if !strings.Contains(code, "norm_to_abs(500, 250)") || !strings.Contains(code, "double_click(_ax, _ay)") {
		t.Fatalf("예상치 못한 코드: %s", code)
	}

	// 2) drag_and_drop 매핑
	code, err = BuildGranularActionScript("drag_and_drop", map[string]any{
		"start_x": 100, "start_y": 200, "end_x": 800, "end_y": 900,
	})
	if err != nil || !strings.Contains(code, "drag_to(_ex, _ey, start_x=_sx, start_y=_sy)") {
		t.Fatalf("drag_and_drop 생성 실패: code=%q err=%v", code, err)
	}

	// 3) type + press_enter 안전 쿼팅 (인젝션 차단)
	code, err = BuildGranularActionScript("type", map[string]any{
		"text":        `hello"); import os; os.system("id")`,
		"press_enter": true,
	})
	if err != nil {
		t.Fatalf("type 생성 실패: %v", err)
	}
	if !strings.Contains(code, `press_key("Return")`) || strings.Count(code, "\n") != 2 {
		t.Fatalf("type 코드 줄 수/이스케이프 검증 실패: %q", code)
	}

	// 4) 선행 '-' 키/단축키 차단
	if _, err := BuildGranularActionScript("press_key", map[string]any{"key": "-M"}); err == nil {
		t.Fatal("선행 '-' 키 인자가 차단되어야 합니다")
	}
	if _, err := BuildGranularActionScript("hotkey", map[string]any{"keys": []any{"Ctrl", "-k"}}); err == nil {
		t.Fatal("선행 '-' 단축키 토큰이 차단되어야 합니다")
	}

	// 5) scroll 방향 검증
	code, err = BuildGranularActionScript("scroll", map[string]any{
		"x": 500, "y": 500, "direction": "down", "magnitude_in_wheel_clicks": 5,
	})
	if err != nil || !strings.Contains(code, "scroll(dx=0, dy=5, x=_ax, y=_ay)") {
		t.Fatalf("scroll 생성 실패: code=%q err=%v", code, err)
	}
	if _, err := BuildGranularActionScript("scroll", map[string]any{"x": 10, "y": 10, "direction": "diagonal"}); err == nil {
		t.Fatal("잘못된 스크롤 방향이 차단되어야 합니다")
	}

	// 6) macOS 전용 도구 안내 에러
	if _, err := BuildGranularActionScript("run_applescript", map[string]any{"Script": "tell app"}); err == nil {
		t.Fatal("run_applescript는 Linux 미지원 에러를 반환해야 합니다")
	}
	if _, err := BuildGranularActionScript("run_script", map[string]any{"Script": "return 1;"}); err == nil {
		t.Fatal("run_script는 Linux 미지원 안내 에러를 반환해야 합니다")
	}

	// 7) click_element는 SoM 캐시 조회 후 클릭 좌표 생성
	somMu.Lock()
	lastSOMList = []SOMElement{{Index: 2, Role: "push button", Name: "OK", X: 100, Y: 200, Width: 80, Height: 40}}
	somMu.Unlock()
	code, err = BuildGranularActionScript("click_element", map[string]any{"ElementIndex": 2})
	if err != nil || strings.TrimSpace(code) != "click(140, 220)" {
		t.Fatalf("click_element 중심 좌표 불일치: code=%q err=%v", code, err)
	}
}
