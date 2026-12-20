package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/cua"
	"github.com/sam/gemini-remote-linux/internal/scotty"
)

func act(name string, kv ...any) map[string]any {
	m := map[string]any{"action": name}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func TestComputerActionsRunInOrderWithOneScreenshot(t *testing.T) {
	var ran []string
	var shots int
	var frontErr error
	front := func(_ context.Context, app string) error { ran = append(ran, "앞:"+app); return frontErr }
	denied := errors.New("USER_CONSENT_DENIED")
	step := func(_ context.Context, name string, _ map[string]any, skip bool) (map[string]any, []scotty.BlobAttachment, string, error) {
		if name == "hotkey" {
			return nil, nil, "", denied
		}
		ran = append(ran, name)
		if skip {
			return nil, nil, "", nil
		}
		shots++
		return nil, []scotty.BlobAttachment{{BlobID: "b"}}, "ui", nil
	}
	run := func(actions ...any) (map[string]any, []scotty.BlobAttachment, error) {
		ran, shots = nil, 0
		out, att, _, err := runComputerActions(context.Background(), map[string]any{"actions": actions}, false, step, front, nil)
		return out, att, err
	}

	out, att, err := run(act("click", "x", 1.0, "y", 2.0), act("type", "text", "12"), act("press_key", "key", "Return"))
	if err != nil || out["completed"] != 3 || len(att) != 1 || shots != 1 || strings.Join(ran, ",") != "click,type,press_key" {
		t.Fatalf("순서대로 하고 사진은 한 번이어야 함: out=%v att=%v shots=%d ran=%v err=%v", out, att, shots, ran, err)
	}

	// 중간에 막히면 거기서 멈춘다.
	_, _, err = run(act("click", "x", 1.0, "y", 2.0), act("hotkey", "keys", []any{"ctrl", "c"}), act("type", "text", "x"))
	if !errors.Is(err, denied) || !strings.Contains(err.Error(), "action 2 of 3") || len(ran) != 1 {
		t.Fatalf("막힌 동작 뒤로는 하면 안 됨: ran=%v err=%v", ran, err)
	}

	// 앱을 열고 이어서 치는 일은 창이 앞에 온 것을 본 뒤에만 한다.
	open := act("open_app", "AppName", "Calculator")
	if out, _, err = run(open, act("type", "text", "12"), act("press_key", "key", "Return")); err != nil || out["completed"] != 3 || strings.Join(ran, ",") != "open_app,앞:Calculator,type,press_key" {
		t.Fatalf("열고 이어서 쳐야 함: ran=%v err=%v", ran, err)
	}
	if _, _, err = run(open); err != nil || strings.Join(ran, ",") != "open_app" {
		t.Fatalf("열기만 하면 기다릴 것이 없음: ran=%v err=%v", ran, err)
	}
	frontErr = errors.New("NOT_IN_FRONT")
	if _, _, err = run(open, act("type", "text", "12")); !errors.Is(err, frontErr) || strings.Join(ran, ",") != "open_app,앞:Calculator" {
		t.Fatalf("다른 창이 앞에 있으면 치면 안 됨: ran=%v err=%v", ran, err)
	}

	// 잘못된 동작이 섞이면 아무것도 하지 않는다.
	tooMany := make([]any, maxComputerActions+1)
	for i := range tooMany {
		tooMany[i] = act("wait")
	}
	for name, actions := range map[string][]any{
		"없음":     nil,
		"너무 많음":  tooMany,
		"스크립트":   {act("click", "x", 1.0, "y", 2.0), act("ui_control", "code", "pass")},
		"나중에 열기": {act("wait"), open},
		"열고 누르기": {open, act("click", "x", 1.0, "y", 2.0)},
		"열고 굴리기": {open, act("type", "text", "a"), act("scroll", "direction", "down")},
		"중첩":     {act(computerActionsTool)},
		"좌표 없음":  {act("type", "text", "a"), act("click")},
		"이름 안 됨": {act("click", "target", "Add")}, // 보통 모드는 이름을 모른다
		"객체 아님":  {"click"},
	} {
		if _, _, err := run(actions...); err == nil || len(ran) != 0 {
			t.Fatalf("%s: 시작 전에 거절해야 함 ran=%v err=%v", name, ran, err)
		}
	}
}

func TestComputerActionsOnlyMatchOurServer(t *testing.T) {
	call := func(server, tool string) map[string]any {
		return map[string]any{"ServerName": server, "ToolName": tool, "Arguments": map[string]any{"actions": []any{}}}
	}
	if _, ok := computerActionsArgs("client:execute_mcp", call(computerServerID, computerActionsTool)); !ok {
		t.Fatal("우리 묶음 동작을 알아봐야 함")
	}
	if got := DisplayToolName("client:execute_mcp", call(computerServerID, computerActionsTool)); got != computerActionsTool {
		t.Fatalf("화면에 보일 이름이 다름: %s", got)
	}
	for _, args := range []map[string]any{call("git", computerActionsTool), call(computerServerID, "git_log"), nil} {
		if _, ok := computerActionsArgs("execute_mcp", args); ok {
			t.Fatalf("다른 MCP 호출을 가로채면 안 됨: %v", args)
		}
	}
}

func TestFastStepNeedsAScreenshotForCoordinates(t *testing.T) {
	if _, err := toDesktop(map[string]any{"action": "click", "x": 1.0, "y": 2.0}, nil); err == nil {
		t.Fatal("본 사진이 없으면 좌표를 믿으면 안 됨")
	}
	in := map[string]any{"action": "type", "text": "hi"}
	out, err := toDesktop(in, nil)
	if err != nil || out["text"] != "hi" {
		t.Fatalf("좌표가 없는 동작은 그대로여야 함: %v %v", out, err)
	}
}

func TestComputerActionsClickByName(t *testing.T) {
	var ran []string
	step := func(_ context.Context, name string, args map[string]any, _ bool) (map[string]any, []scotty.BlobAttachment, string, error) {
		if _, has := args["target"]; has {
			t.Fatal("문지기에는 이름이 아니라 자리를 넘겨야 함")
		}
		ran = append(ran, fmt.Sprintf("%s(%v,%v)", name, args["x"], args["y"]))
		return nil, nil, "", nil
	}
	front := func(_ context.Context, app string) error { ran = append(ran, "앞:"+app); return nil }
	places := map[string][2]float64{"1": {10, 20}, "Add": {30, 40}}
	find := func(_ context.Context, target string) (float64, float64, error) {
		ran = append(ran, "찾기:"+target)
		p, ok := places[target]
		if !ok {
			return 0, 0, &cua.TargetError{}
		}
		return p[0], p[1], nil
	}
	run := func(actions ...any) (map[string]any, error) {
		ran = nil
		out, _, _, err := runComputerActions(context.Background(), map[string]any{"actions": actions}, true, step, front, find)
		return out, err
	}

	// 앱을 연 뒤에도 이름으로는 누를 수 있다. 자리는 앞의 동작을 다 한 뒤에 찾는다.
	open := act("open_app", "AppName", "Calculator")
	out, err := run(open, act("click", "target", "1"), act("type", "text", "2"), act("click", "target", "Add"))
	want := "open_app(<nil>,<nil>),앞:Calculator,찾기:1,click(10,20),type(<nil>,<nil>),찾기:Add,click(30,40)"
	if err != nil || out["completed"] != 4 || strings.Join(ran, ",") != want {
		t.Fatalf("이름으로 차례대로 눌러야 함:\n%v\n%v", strings.Join(ran, ","), err)
	}

	// 못 찾으면 거기서 멈추고, 앞에 몇 개를 했는지 알린다.
	_, err = run(act("click", "target", "1"), act("click", "target", "Equals"), act("click", "target", "Add"))
	done, missed := missedTarget(err)
	if !missed || done != 1 || !strings.Contains(err.Error(), `action 2 of 3 (click "Equals") stopped`) || len(ran) != 3 {
		t.Fatalf("못 찾은 곳에서 멈춰야 함: ran=%v err=%v", ran, err)
	}
	if _, missed := missedTarget(errors.New("USER_CONSENT_DENIED")); missed {
		t.Fatal("거절은 못 찾은 것이 아님")
	}

	for name, actions := range map[string][]any{
		"열고 자리로": {open, act("click", "x", 1.0, "y", 2.0)},
		"치기에 이름": {act("type", "text", "a", "target", "Box")},
		"끌기에 이름": {act("drag_and_drop", "target", "Box")},
	} {
		if _, err := run(actions...); err == nil || len(ran) != 0 {
			t.Fatalf("%s: 시작 전에 거절해야 함 ran=%v err=%v", name, ran, err)
		}
	}
}
