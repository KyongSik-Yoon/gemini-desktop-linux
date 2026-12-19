package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/sam/gemini-remote-linux/internal/cua"
	"github.com/sam/gemini-remote-linux/internal/scotty"
)

const (
	computerServerID    = "computer"
	computerActionsTool = "computer_actions"
	maxComputerActions  = 20
)

// batchable은 묶어서 할 수 있는 동작이다. 앱을 여는 일처럼 결과를 봐야 다음을 정할 수 있는 것은 뺀다.
var batchable = []string{
	"click", "double_click", "triple_click", "right_click", "middle_click", "move",
	"drag_and_drop", "scroll", "type", "press_key", "hotkey", "wait",
}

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
			"Start a new call when an action changes the layout so that later positions are unknown. It stops at the first action that fails.",
		"enabled": true,
		"tools":   []string{computerActionsTool},
	}
}

// computerActionsArgs는 이 호출이 우리 묶음 동작이면 그 인자를 돌려준다.
func computerActionsArgs(name string, args map[string]any) (map[string]any, bool) {
	if strings.TrimPrefix(name, "client:") != "execute_mcp" ||
		strArg(args, "ServerName", "server_name", "server") != computerServerID ||
		strArg(args, "ToolName", "tool_name", "tool") != computerActionsTool {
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
	return strings.TrimPrefix(name, "client:")
}

type computerAction struct {
	name string
	args map[string]any
}

// parseComputerActions는 하나라도 잘못된 동작이 있으면 아무것도 하기 전에 거절한다.
func parseComputerActions(args map[string]any) ([]computerAction, error) {
	list, _ := args["actions"].([]any)
	if len(list) == 0 || len(list) > maxComputerActions {
		return nil, fmt.Errorf("computer_actions requires 1 to %d actions", maxComputerActions)
	}
	actions := make([]computerAction, 0, len(list))
	for i, raw := range list {
		item, _ := raw.(map[string]any)
		name := strings.TrimSpace(strArg(item, "action", "name"))
		known := false
		for _, b := range batchable {
			known = known || b == name
		}
		if !known {
			return nil, fmt.Errorf("action %d: %q cannot be used in computer_actions. Nothing was performed", i+1, name)
		}
		if _, err := cua.BuildGranularActionScript(name, item); err != nil {
			return nil, fmt.Errorf("action %d: %w. Nothing was performed", i+1, err)
		}
		actions = append(actions, computerAction{name: name, args: item})
	}
	return actions, nil
}

type stepFunc func(ctx context.Context, name string, args map[string]any, skipPostScreenshot bool) (map[string]any, []scotty.BlobAttachment, string, error)

// runComputerActions는 동작마다 step(문지기 확인 포함)을 거치고, 사진은 마지막에 한 번만 찍는다.
func runComputerActions(ctx context.Context, args map[string]any, skipPostScreenshot bool, step stepFunc) (map[string]any, []scotty.BlobAttachment, string, error) {
	actions, err := parseComputerActions(args)
	if err != nil {
		return nil, nil, "", err
	}
	var (
		attachments []scotty.BlobAttachment
		uiState     string
	)
	for i, a := range actions {
		last := i == len(actions)-1
		if _, attachments, uiState, err = step(ctx, a.name, a.args, skipPostScreenshot || !last); err != nil {
			return nil, nil, "", fmt.Errorf("action %d of %d (%s) stopped: %w. Actions before it were performed; later ones were not", i+1, len(actions), a.name, err)
		}
	}
	return map[string]any{"success": true, "completed": len(actions)}, attachments, uiState, nil
}

func (e *Executor) stepFor(sessionID string) stepFunc {
	return func(ctx context.Context, name string, args map[string]any, skip bool) (map[string]any, []scotty.BlobAttachment, string, error) {
		return e.runComputerUse(ctx, sessionID, name, args, skip)
	}
}
