package tools

import (
	"context"

	"github.com/sam/gemini-remote-linux/internal/chrome"
	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/cua"
	"github.com/sam/gemini-remote-linux/internal/mcp"
)

const webServerID = "web"

// EnableChrome은 크롬 조종을 붙인다. 켜고 끄는 것은 설정이 정한다.
func (e *Executor) EnableChrome(reg *mcp.Registry) *chrome.Controller {
	e.chrome = chrome.New(reg, chrome.Desktop{
		Launch: func(ctx context.Context) error {
			_, _, _, err := e.toolGranularCUA(ctx, "launch_desktop", map[string]any{"id": cua.ChromeClass}, true)
			return err
		},
		Reveal: func(ctx context.Context, shown func() bool) (func(), error) {
			return cua.RevealWindow(ctx, cua.ChromeClass, shown)
		},
	})
	e.computerUse.SetChrome(e.chrome)
	return e.chrome
}

// webServerEntry는 list_mcp 로 알리는 내장 서버다(computerServerEntry 와 같은 까닭).
func webServerEntry() map[string]any {
	return map[string]any{
		"server_id":    webServerID,
		"display_name": "Chrome",
		"instruction":  "Call execute_mcp with ServerName \"" + webServerID + "\". " + chrome.Instruction,
		"enabled":      true,
		"tools":        []string{chrome.Tool},
	}
}

// webActionsArgs는 이 호출이 크롬 조종이면 그 인자를 돌려준다.
func webActionsArgs(name string, args map[string]any) (map[string]any, bool) {
	return builtinArgs(name, args, webServerID, chrome.Tool)
}

// runWebActions는 문지기를 거쳐 크롬 탭에서 동작한다.
func (e *Executor) runWebActions(ctx context.Context, sessionID string, args map[string]any) (map[string]any, error) {
	if e.chrome == nil {
		return nil, computeruse.ErrChromeOff
	}
	permit, err := e.computerUse.Begin(ctx, sessionID, chrome.Tool, args)
	if err != nil {
		return nil, err
	}
	defer permit.Done()
	out, err := e.chrome.Run(permit.Ctx, args)
	if permit.Ctx.Err() != nil && ctx.Err() == nil {
		if reason := e.computerUse.Interrupted(ctx, sessionID); reason != nil && reason != computeruse.ErrHandedBack {
			return nil, reason
		}
		if !e.cfg.GetComputerUse().Chrome {
			return nil, computeruse.ErrChromeOff
		}
		return nil, computeruse.ErrWebCutShort
	}
	return out, err
}
