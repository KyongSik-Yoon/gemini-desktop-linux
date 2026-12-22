package tools

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/sam/gemini-remote-linux/internal/chrome"
	"github.com/sam/gemini-remote-linux/internal/cua"
	"github.com/sam/gemini-remote-linux/internal/scotty"
)

const (
	computerServerID    = "computer"
	computerActionsTool = "computer_actions"
	maxComputerActions  = 20
)

// batchable은 묶어서 할 수 있는 동작이다. 앱을 여는 일(openAppAction)은 맨 처음에만 할 수 있다.
var batchable = []string{
	"click", "double_click", "triple_click", "right_click", "middle_click", "move",
	"drag_and_drop", "scroll", "type", "press_key", "hotkey", "wait",
}

const openAppAction = "open_app"

// afterOpen은 앱을 연 뒤 화면을 보지 않고도 할 수 있는 동작이다. 어디를 눌러야 하는지는 사진을 봐야 안다.
// 단, 이름(target)으로 누르는 동작은 누르기 직전에 자리를 찾으므로 따라올 수 있다.
var afterOpen = []string{"type", "press_key", "hotkey", "wait"}

// targetable은 x, y 대신 이름(target)으로 자리를 정할 수 있는 동작이다.
var targetable = []string{"click", "double_click", "triple_click", "right_click", "middle_click", "move"}

// findFunc는 이름으로 누를 곳을 찾아 데스크톱 0..999 좌표를 돌려준다. nil 이면 이름을 쓸 수 없다.
type findFunc func(ctx context.Context, target string) (float64, float64, error)

// computerServerEntry는 list_mcp 로 알리는 내장 서버다. 서버는 공식 목록에 없는 도구 선언을 모델에
// 보여 주지 않아서, 우리 도구는 execute_mcp 로만 부를 수 있다(실서버 확인).
func computerServerEntry() map[string]any {
	return map[string]any{
		"server_id":    computerServerID,
		"display_name": "Computer use",
		"instruction": "Faster computer use. When you already know the next two or more actions from the current screenshot, " +
			"ALWAYS call execute_mcp with ServerName \"" + computerServerID + "\", ToolName \"" + computerActionsTool + "\" instead of separate click, type, press_key, hotkey or scroll calls. " +
			"It performs them in order in one call and returns one screenshot. " +
			"Arguments: {\"actions\": [{\"action\": \"click\", \"x\": 500, \"y\": 300}, {\"action\": \"type\", \"text\": \"hello\"}, {\"action\": \"press_key\", \"key\": \"Return\"}]}. " +
			fmt.Sprintf("At most %d actions. Each one is ", maxComputerActions) + strings.Join(batchable, ", ") +
			" and takes the same arguments as the tool with that name (x and y are 0-999). " +
			"The first action can also be {\"action\": \"open_app\", \"AppName\": \"Calculator\"}; only " + strings.Join(afterOpen, ", ") + " can follow it in the same call. " +
			"When you only need the keyboard after opening an application, and the user did not ask for clicking, ALWAYS open it this way and type in the same call instead of calling open_app first. " +
			"Check in the screenshot that everything arrived exactly, with nothing missing or left over from before. " +
			"Only click what you can see in the screenshot. If a target is cut off or further down, scroll first and look at the new screenshot; never guess where it is. " +
			"Start a new call when an action changes the layout so that later positions are unknown. It stops at the first action that fails.",
		"enabled": true,
		"tools":   []string{computerActionsTool},
	}
}

// computerActionsArgs는 이 호출이 우리 묶음 동작이면 그 인자를 돌려준다.
func computerActionsArgs(name string, args map[string]any) (map[string]any, bool) {
	return builtinArgs(name, args, computerServerID, computerActionsTool)
}

func builtinArgs(name string, args map[string]any, server, tool string) (map[string]any, bool) {
	if strings.TrimPrefix(name, "client:") != "execute_mcp" ||
		strArg(args, "ServerName", "server_name", "server") != server ||
		strArg(args, "ToolName", "tool_name", "tool") != tool {
		return nil, false
	}
	return mcpArguments(args), true
}

func mcpArguments(args map[string]any) map[string]any {
	for _, key := range []string{"Arguments", "arguments"} {
		if sub, ok := args[key].(map[string]any); ok {
			return sub
		}
	}
	return nil
}

// DisplayToolName은 화면에 보여 줄 도구 이름이다.
func DisplayToolName(name string, args map[string]any) string {
	if _, ok := computerActionsArgs(name, args); ok {
		return computerActionsTool
	}
	if _, ok := webActionsArgs(name, args); ok {
		return chrome.Tool
	}
	if IsLocalAgentDelegateCall(name, args) {
		return localAgentDelegateTool
	}
	return strings.TrimPrefix(name, "client:")
}

type computerAction struct {
	name   string
	target string // 이름으로 누를 때. 자리는 누르기 직전에 찾는다
	args   map[string]any
}

// parseComputerActions는 하나라도 잘못된 동작이 있으면 아무것도 하기 전에 거절한다.
// named가 거짓이면 이름(target)으로 누르기를 받지 않는다.
func parseComputerActions(args map[string]any, named bool) ([]computerAction, error) {
	list, _ := args["actions"].([]any)
	if len(list) == 0 || len(list) > maxComputerActions {
		return nil, fmt.Errorf("computer_actions requires 1 to %d actions", maxComputerActions)
	}
	actions := make([]computerAction, 0, len(list))
	for i, raw := range list {
		item, _ := raw.(map[string]any)
		name := strings.TrimSpace(strArg(item, "action", "name"))
		target := strings.TrimSpace(strArg(item, "target"))
		check := item
		if target != "" {
			if !named {
				return nil, fmt.Errorf("action %d: target is not available here; use x and y. Nothing was performed", i+1)
			}
			if !slices.Contains(targetable, name) {
				return nil, fmt.Errorf("action %d: only %s can use target. Nothing was performed", i+1, strings.Join(targetable, ", "))
			}
			// 자리는 누르기 직전에 채우므로 지금은 모양만 본다.
			check = maps.Clone(item)
			check["x"], check["y"] = 0.0, 0.0
		}
		opened := len(actions) > 0 && actions[0].name == openAppAction
		if opened && !slices.Contains(afterOpen, name) && target == "" {
			if named && slices.Contains(targetable, name) {
				return nil, fmt.Errorf("action %d: %s with x and y cannot follow open_app in the same call, because you have not seen the application yet. Use target with the element's name instead. Nothing was performed", i+1, name)
			}
			return nil, fmt.Errorf("action %d: %s cannot follow open_app in the same call, because you have not seen the application yet. Nothing was performed", i+1, name)
		}
		if !slices.Contains(batchable, name) && (i > 0 || name != openAppAction) {
			return nil, fmt.Errorf("action %d: %q cannot be used in computer_actions. Nothing was performed", i+1, name)
		}
		if _, err := cua.BuildGranularActionScript(name, check); err != nil {
			return nil, fmt.Errorf("action %d: %w. Nothing was performed", i+1, err)
		}
		actions = append(actions, computerAction{name: name, target: target, args: item})
	}
	return actions, nil
}

// batchStop은 묶음이 중간에 멈췄다는 뜻이다. 앞의 done 개는 이미 했다.
type batchStop struct {
	done int
	err  error
}

func (e *batchStop) Error() string { return e.err.Error() }
func (e *batchStop) Unwrap() error { return e.err }

type stepFunc func(ctx context.Context, name string, args map[string]any, skipPostScreenshot bool) (map[string]any, []scotty.BlobAttachment, string, error)

// frontFunc는 방금 연 앱의 창이 키보드 입력을 받을 때까지 기다린다.
type frontFunc func(ctx context.Context, appName string) error

// runComputerActions는 동작마다 step(문지기 확인 포함)을 거치고, 사진은 마지막에 한 번만 찍는다.
// find가 있으면 이름(target)으로 누를 수 있다. 자리는 앞의 동작을 다 한 뒤, 누르기 직전에 찾는다.
func runComputerActions(ctx context.Context, args map[string]any, skipPostScreenshot bool, step stepFunc, front frontFunc, find findFunc) (map[string]any, []scotty.BlobAttachment, string, error) {
	actions, err := parseComputerActions(args, find != nil)
	if err != nil {
		return nil, nil, "", err
	}
	var (
		attachments []scotty.BlobAttachment
		uiState     string
	)
	for i, a := range actions {
		last := i == len(actions)-1
		if a.target != "" {
			x, y, err := find(ctx, a.target)
			if err != nil {
				return nil, nil, "", &batchStop{done: i, err: fmt.Errorf("action %d of %d (%s %q) stopped: %w. Actions before it were performed; later ones were not", i+1, len(actions), a.name, a.target, err)}
			}
			a.args = maps.Clone(a.args)
			delete(a.args, "target")
			a.args["x"], a.args["y"] = x, y
		}
		if _, attachments, uiState, err = step(ctx, a.name, a.args, skipPostScreenshot || !last); err != nil {
			return nil, nil, "", fmt.Errorf("action %d of %d (%s) stopped: %w. Actions before it were performed; later ones were not", i+1, len(actions), a.name, err)
		}
		// 창이 늦게 뜨거나 다른 창이 앞에 있으면 글자가 엉뚱한 곳에 들어간다.
		if a.name == openAppAction && !last {
			if err := front(ctx, cua.AppNameArg(a.args)); err != nil {
				return nil, nil, "", fmt.Errorf("the application was opened, but nothing was typed: %w", err)
			}
		}
	}
	return map[string]any{"success": true, "completed": len(actions)}, attachments, uiState, nil
}

// frontWait는 연 앱의 창이 앞에 올 때까지 더 기다리는 시간이다.
const frontWait = 3 * time.Second

func (e *Executor) awaitFront(ctx context.Context, appName string) error {
	ctx, cancel := context.WithTimeout(ctx, frontWait)
	defer cancel()
	return e.computerUse.AwaitFront(ctx, appName)
}

func (e *Executor) stepFor(sessionID string) stepFunc {
	return func(ctx context.Context, name string, args map[string]any, skip bool) (map[string]any, []scotty.BlobAttachment, string, error) {
		return e.runComputerUse(ctx, sessionID, name, args, skip)
	}
}
