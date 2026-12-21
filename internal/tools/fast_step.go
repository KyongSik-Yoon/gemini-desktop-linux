package tools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/sam/gemini-remote-linux/internal/chrome"
	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/cua"
)

// pointKeys는 도구 인자에서 좌표가 들어 있는 이름들이다.
var pointKeys = [][2][]string{
	{{"x", "X"}, {"y", "Y"}},
	{{"start_x", "StartX"}, {"start_y", "StartY"}},
	{{"end_x", "EndX"}, {"end_y", "EndY"}},
}

// toDesktop은 사진 좌표로 적힌 동작 하나를 데스크톱 좌표로 바꾼 복사본을 돌려준다.
func toDesktop(action map[string]any, seen *cua.Shot) (map[string]any, error) {
	out := maps.Clone(action)
	for _, pair := range pointKeys {
		kx, x, okX := findNum(action, pair[0])
		ky, y, okY := findNum(action, pair[1])
		if !okX || !okY {
			continue
		}
		if seen == nil {
			return nil, fmt.Errorf("there is no screenshot yet. Call take_screenshot first")
		}
		out[kx], out[ky] = seen.ToDesktop(x, y)
	}
	return out, nil
}

func findNum(args map[string]any, keys []string) (string, float64, bool) {
	for _, k := range keys {
		if v, ok := args[k].(float64); ok {
			return k, v, true
		}
	}
	return "", 0, false
}

// FrontNames는 앞 창에서 이름으로 누를 수 있는 것들이다. 이 작업이 허락받은 앱일 때만 읽는다(계획 모드).
func (e *Executor) FrontNames(ctx context.Context, sessionID string) []string {
	class, ok := e.computerUse.FrontApp(ctx, sessionID)
	if !ok {
		return nil
	}
	f := cua.NewFinder()
	defer f.Close()
	return f.Names(ctx, class)
}

// missedTarget은 묶음이 이름을 못 찾아 멈췄는지와, 그 앞에 한 동작 수다.
func missedTarget(err error) (int, bool) {
	var stop *batchStop
	var miss *cua.TargetError
	if errors.As(err, &stop) && errors.As(err, &miss) {
		return stop.done, true
	}
	return 0, false
}

// FastStep은 빠른 모드의 도구 호출 하나를 실행하고 그 뒤의 화면을 돌려준다.
// seen은 모델이 마지막으로 본 사진이다. 동작과 사진 모두 문지기의 허락을 거친다.
func (e *Executor) FastStep(ctx context.Context, sessionID, name string, args map[string]any, seen *cua.Shot) (map[string]any, *cua.Shot, error) {
	display := 0
	out := map[string]any{}
	switch name {
	case chrome.Tool: // 뒤에 있는 탭이라 사진에 안 나온다. 페이지 글만 준다
		out, err := e.runWebActions(ctx, sessionID, args)
		return out, nil, err
	case "take_screenshot":
		if v, ok := args["display"].(float64); ok {
			display = int(v)
		}
	case "request_take_control":
		kind := strings.TrimSpace(strArg(args, "kind"))
		if kind == "" {
			kind = "other"
		}
		if err := e.computerUse.RequestTakeControl(ctx, sessionID, kind); err != nil && err != computeruse.ErrHandedBack {
			return nil, nil, err
		}
		out["status"] = "user_handed_back"
	case "open_app":
		res, _, _, err := e.runComputerUse(ctx, sessionID, name, args, true)
		if err != nil {
			return nil, nil, err
		}
		out = res
	case computerActionsTool:
		list, _ := args["actions"].([]any)
		moved := make([]any, 0, len(list))
		for _, raw := range list {
			item, _ := raw.(map[string]any)
			if strings.TrimSpace(strArg(item, "target")) != "" {
				moved = append(moved, item) // 자리는 누르기 직전에 이름으로 찾는다
				continue
			}
			action, err := toDesktop(item, seen)
			if err != nil {
				return nil, nil, err
			}
			moved = append(moved, action)
		}
		finder := cua.NewFinder()
		defer finder.Close()
		res, _, _, err := runComputerActions(ctx, map[string]any{"actions": moved}, true, e.stepFor(sessionID), e.awaitFront, finder.Find)
		if done, ok := missedTarget(err); ok {
			// 이름을 못 찾았다. 거기까지 한 화면을 보고 이어서 하도록 사진을 함께 준다.
			res, err = map[string]any{"error": err.Error(), "completed": done}, nil
		}
		if err != nil {
			return nil, nil, err
		}
		out = res
	default:
		return nil, nil, fmt.Errorf("unknown tool %q", name)
	}

	if name != "take_screenshot" {
		select { // 누른 결과가 화면에 나타날 틈
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	shot, err := e.fastShot(ctx, sessionID, display)
	if err != nil {
		if name == "take_screenshot" {
			return nil, nil, err
		}
		out["screenshot_error"] = err.Error() // 동작은 이미 했으므로 실패로 알리지 않는다
		return out, nil, nil
	}
	out["display"], out["displays"] = shot.Display, shot.Displays
	return out, shot, nil
}

func (e *Executor) fastShot(ctx context.Context, sessionID string, display int) (*cua.Shot, error) {
	permit, err := e.computerUse.Begin(ctx, sessionID, "take_screenshot", nil)
	if err != nil {
		return nil, err
	}
	defer permit.Done()
	shot, err := cua.CaptureDisplay(permit.Ctx, display)
	if permit.Ctx.Err() != nil && ctx.Err() == nil {
		if reason := e.computerUse.Interrupted(ctx, sessionID); reason != nil {
			return nil, reason
		}
		return nil, computeruse.ErrCutShort
	}
	return shot, err
}
