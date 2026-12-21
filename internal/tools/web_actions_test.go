package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/chrome"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/mcp"
)

const secretKey = "secret-key-0123456789"

// readyChrome은 열쇠와 확장이 준비된 크롬을 흉내 낸다. 도우미는 빈 npx 다.
func readyChrome(t *testing.T) (*Executor, *config.Config) {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "npx"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "google-chrome", "Default", "Extensions", "mmlmfjhmonkocbjadbfplnigmagldckm"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DeviceID: "T"}
	reg := mcp.NewRegistry(cfg)
	t.Cleanup(reg.Close)
	e := NewExecutor(cfg, nil, nil, reg)
	if err := e.EnableChrome(reg).SetKey(secretKey); err != nil {
		t.Fatal(err)
	}
	return e, cfg
}

func listed(t *testing.T, e *Executor) string {
	t.Helper()
	res := e.ExecuteCall(context.Background(), CallRequest{Name: "client:list_mcp"}, true)
	raw, err := json.Marshal(res.Response)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestGeminiSeesChromeOnlyWhenOn(t *testing.T) {
	e, cfg := readyChrome(t)
	if strings.Contains(listed(t, e), chrome.Tool) {
		t.Fatal("꺼져 있으면 보이지 않아야 함")
	}
	cfg.SetComputerUse(config.ComputerUseConfig{Enabled: true, Chrome: true})
	got := listed(t, e)
	if !strings.Contains(got, chrome.Tool) {
		t.Fatalf("켜면 보여야 함: %s", got)
	}
	for _, bad := range []string{secretKey, "browser_run_code", "playwright"} {
		if strings.Contains(got, bad) {
			t.Fatalf("Gemini에게 %q 를 알리면 안 됨", bad)
		}
	}
	state, _ := json.Marshal(e.ComputerUse().State())
	if strings.Contains(string(state), secretKey) || !strings.Contains(string(state), `"chrome_has_key":true`) {
		t.Fatalf("상태에는 열쇠가 있는지만 나와야 함: %s", state)
	}
}

func TestWebActionsGoThroughTheGuard(t *testing.T) {
	e, _ := readyChrome(t)
	args := map[string]any{"ServerName": webServerID, "ToolName": chrome.Tool, "Arguments": map[string]any{"actions": []any{}}}
	res := e.ExecuteCall(context.Background(), CallRequest{Name: "client:execute_mcp", Args: args}, true)
	if msg, _ := res.Response["error"].(string); !strings.Contains(msg, "COMPUTER_USE_DISABLED") {
		t.Fatalf("문지기를 거쳐야 함: %v", res.Response)
	}
	if got := DisplayToolName("client:execute_mcp", args); got != chrome.Tool {
		t.Fatalf("화면에 보일 이름: %s", got)
	}
	// 사용자가 이름이 같은 서버를 써도 다른 도구는 그대로 둔다.
	args["ToolName"] = "search"
	if _, ok := webActionsArgs("execute_mcp", args); ok {
		t.Fatal("다른 도구를 가로챔")
	}
	// 도우미의 코드 실행 도구는 어떤 길로도 부를 수 없다.
	for _, server := range []string{webServerID, "gemini-chrome-helper", ""} {
		args["ServerName"], args["ToolName"] = server, "browser_run_code_unsafe"
		res := e.ExecuteCall(context.Background(), CallRequest{Name: "client:execute_mcp", Args: args}, true)
		if _, failed := res.Response["error"]; !failed {
			t.Fatalf("%q: 코드 실행 도구가 불림: %v", server, res.Response)
		}
	}
}
