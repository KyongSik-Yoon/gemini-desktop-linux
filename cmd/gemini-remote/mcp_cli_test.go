package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

func TestApplyMCPSetArgs(t *testing.T) {
	cfg := &config.Config{
		DeviceID:   "dev-local",
		DeviceName: "linux-box",
	}

	changed, setModel, err := applyMCPSetArgs(cfg, []string{
		"--model", "gemini-3-pro",
		"--thinking=high",
		"--device", "dev-other",
		"--agent-task", "false",
		"--temporary=true",
	})
	if err != nil {
		t.Fatalf("applyMCPSetArgs 실패: %v", err)
	}
	if !changed || setModel != "gemini-3-pro" {
		t.Fatalf("예상 changed=true, setModel=gemini-3-pro, got=%v, %q", changed, setModel)
	}

	b := cfg.GetMCPBridge()
	if b.DefaultModel != "gemini-3-pro" || b.DefaultThinkingLevel != "high" || b.DefaultDeviceID != "dev-other" {
		t.Fatalf("설정 값 불일치: %+v", b)
	}
	if b.EffectiveAgentTask() {
		t.Fatal("agent_task가 false여야 합니다")
	}
	if !b.DefaultTemporary {
		t.Fatal("temporary가 true여야 합니다")
	}

	// auto / local / reset 동작 검증
	_, _, err = applyMCPSetArgs(cfg, []string{"--model", "auto", "--thinking", "auto", "--device", "local"})
	if err != nil {
		t.Fatalf("auto/local 해제 실패: %v", err)
	}
	b = cfg.GetMCPBridge()
	if b.DefaultModel != "" || b.DefaultThinkingLevel != "" || b.DefaultDeviceID != "" {
		t.Fatalf("auto/local 해제 실패: %+v", b)
	}

	_, _, err = applyMCPSetArgs(cfg, []string{"--reset"})
	if err != nil {
		t.Fatalf("reset 실패: %v", err)
	}
	b = cfg.GetMCPBridge()
	if !b.EffectiveAgentTask() || b.DefaultTemporary {
		t.Fatalf("reset 후 기본값 불일치: %+v", b)
	}
}

func TestApplyMCPSetArgsValidation(t *testing.T) {
	cfg := &config.Config{}
	if _, _, err := applyMCPSetArgs(cfg, []string{"--thinking", "ultra"}); err == nil {
		t.Fatal("잘못된 thinking level에 오류가 발생해야 합니다")
	}
	if _, _, err := applyMCPSetArgs(cfg, []string{"--agent-task", "maybe"}); err == nil {
		t.Fatal("잘못된 bool 값에 오류가 발생해야 합니다")
	}
}

func TestReadImportTokenArgAndStdin(t *testing.T) {
	tok, err := readImportToken([]string{"direct-tok"}, strings.NewReader("ignored"))
	if err != nil || tok != "direct-tok" {
		t.Fatalf("인자 토큰 읽기 실패: tok=%q err=%v", tok, err)
	}
	tok, err = readImportToken([]string{"-"}, strings.NewReader("  stdin-dash-tok\n"))
	if err != nil || tok != "stdin-dash-tok" {
		t.Fatalf("'-' stdin 토큰 읽기 실패: tok=%q err=%v", tok, err)
	}
	tok, err = readImportToken(nil, strings.NewReader("stdin-omit-tok\n"))
	if err != nil || tok != "stdin-omit-tok" {
		t.Fatalf("인자 생략 stdin 토큰 읽기 실패: tok=%q err=%v", tok, err)
	}
	if _, err := readImportToken(nil, strings.NewReader("   \n")); err == nil {
		t.Fatal("빈 stdin 입력은 오류를 반환해야 합니다")
	}
}

func TestConnectedFolderAddValidateAndRemove(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	dir := filepath.Join(fakeHome, "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("디렉터리 생성 실패: %v", err)
	}
	regularFile := filepath.Join(fakeHome, "file.txt")
	if err := os.WriteFile(regularFile, []byte("hi"), 0o600); err != nil {
		t.Fatalf("파일 생성 실패: %v", err)
	}

	cfg := &config.Config{}

	// 미존재 경로 및 일반 파일 거부
	if _, _, err := addConnectedFolder(cfg, filepath.Join(fakeHome, "missing")); err == nil {
		t.Fatal("존재하지 않는 경로는 거부되어야 합니다")
	}
	if _, _, err := addConnectedFolder(cfg, regularFile); err == nil {
		t.Fatal("일반 파일 경로는 거부되어야 합니다")
	}

	// ~ 확장 추가 및 중복 감지
	abs, added, err := addConnectedFolder(cfg, "~/work")
	if err != nil || !added || abs != dir {
		t.Fatalf("~ 확장 폴더 추가 실패: abs=%q added=%v err=%v", abs, added, err)
	}
	if _, addedAgain, err := addConnectedFolder(cfg, dir); err != nil || addedAgain {
		t.Fatalf("중복 폴더 추가는 added=false여야 합니다: added=%v err=%v", addedAgain, err)
	}

	// 미존재 항목 제거 시 removed=false 반환
	if _, removed := removeConnectedFolder(cfg, filepath.Join(fakeHome, "not-added")); removed {
		t.Fatal("등록되지 않은 폴더 제거는 removed=false여야 합니다")
	}
	if len(cfg.ConnectedFolders) != 1 {
		t.Fatalf("기존 폴더가 유지되어야 합니다: %v", cfg.ConnectedFolders)
	}

	// 등록된 항목 제거 성공
	if _, removed := removeConnectedFolder(cfg, "~/work"); !removed || len(cfg.ConnectedFolders) != 0 {
		t.Fatalf("폴더 제거 실패: removed=%v folders=%v", removed, cfg.ConnectedFolders)
	}
}

func TestUsageTextMatchesActualToolsAndCommands(t *testing.T) {
	txt := usageText()
	wantCount := strconv.Itoa(len(tools.NewExecutor(nil, nil, nil, nil).Declarations()))
	for _, want := range []string{
		wantCount + "개 로컬 도구",
		"로컬 도구(" + wantCount + "종)",
		"mcp [show|set|models|usage]",
		"import-token [<token>|-]",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("usageText에 %q가 포함되어야 합니다:\n%s", want, txt)
		}
	}
}
