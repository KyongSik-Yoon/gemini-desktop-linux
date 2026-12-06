package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLoadOrInitCreatesDefaultWhenNotExist(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	cfg, err := LoadOrInit()
	if err != nil {
		t.Fatalf("최초 LoadOrInit 실패: %v", err)
	}
	if cfg.DeviceID == "" {
		t.Fatalf("기본 DeviceID가 생성되어야 함")
	}
	cfgPath := filepath.Join(xdg, "gemini-remote", "config.json")
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("config.json이 저장되어야 함: %v", err)
	}
}

func TestLoadOrInitPreservesCorruptConfig(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	dir := filepath.Join(xdg, "gemini-remote")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("설정 디렉터리 생성 실패: %v", err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	corrupt := []byte(`{"device_id": "KEEP-ME", broken json`)
	if err := os.WriteFile(cfgPath, corrupt, 0o600); err != nil {
		t.Fatalf("손상 설정 파일 기록 실패: %v", err)
	}

	if _, err := LoadOrInit(); err == nil {
		t.Fatalf("손상된 config.json에서 에러가 반환되어야 함")
	}

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("손상 설정 파일 재읽기 실패: %v", err)
	}
	if !bytes.Equal(after, corrupt) {
		t.Fatalf("손상된 config.json이 덮어씌워졌음: got=%q want=%q", string(after), string(corrupt))
	}
}

func TestLoadOrInitIOErrorNotOverwritten(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	// config.json 경로가 디렉터리이면 ReadFile이 ErrNotExist가 아닌 I/O 오류를 반환한다.
	cfgPath := filepath.Join(xdg, "gemini-remote", "config.json")
	if err := os.MkdirAll(cfgPath, 0o700); err != nil {
		t.Fatalf("디렉터리 생성 실패: %v", err)
	}

	if _, err := LoadOrInit(); err == nil {
		t.Fatalf("읽기 I/O 오류 시 에러가 반환되어야 함")
	}
	st, err := os.Stat(cfgPath)
	if err != nil || !st.IsDir() {
		t.Fatalf("기존 경로가 덮어씌워지지 않고 유지되어야 함: st=%v, err=%v", st, err)
	}
}

func TestCollectBootstrapFilesLimitSymlinkAndUTF8Boundary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	folder := t.TempDir()

	// 1) 심볼릭 링크는 건너뛰어야 한다.
	secret := filepath.Join(folder, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret-content"), 0o600); err != nil {
		t.Fatalf("비밀 파일 생성 실패: %v", err)
	}
	symPath := filepath.Join(folder, "CLAUDE.md")
	if err := os.Symlink(secret, symPath); err != nil {
		t.Fatalf("심볼릭 링크 생성 실패: %v", err)
	}

	// 2) 32KB(32768) 경계에서 3바이트 UTF-8 한글('가')이 잘리도록 구성:
	// 32768 = 3 * 10922 + 2 -> 32768바이트 위치는 '가'의 2바이트째에서 잘림.
	largePath := filepath.Join(folder, "AGENTS.md")
	largeContent := strings.Repeat("가", 12000) // 36000 bytes
	if err := os.WriteFile(largePath, []byte(largeContent), 0o600); err != nil {
		t.Fatalf("대용량 AGENTS.md 생성 실패: %v", err)
	}

	cfg := &Config{ConnectedFolders: []string{folder}}
	files := cfg.CollectBootstrapFiles()

	if _, exists := files[symPath]; exists {
		t.Fatalf("심볼릭 링크 파일(%s)은 수집되면 안 됨", symPath)
	}

	got, ok := files[largePath]
	if !ok {
		t.Fatalf("대용량 AGENTS.md가 수집되어야 함")
	}
	if len(got) > MaxBootstrapFileSize {
		t.Fatalf("수집 크기가 MaxBootstrapFileSize(%d)를 초과함: %d", MaxBootstrapFileSize, len(got))
	}
	if len(got) != 32766 {
		t.Fatalf("3바이트 UTF-8 경계로 보정된 크기 32766 기대, 실제=%d", len(got))
	}
	if !utf8.Valid(got) {
		t.Fatalf("잘린 부트스트랩 파일이 유효한 UTF-8이 아님")
	}
}

func TestCollectBootstrapFilesIncludesScreenshotHygieneRule(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	gemDir := filepath.Join(home, ".gemini")
	if err := os.MkdirAll(gemDir, 0o700); err != nil {
		t.Fatalf(".gemini 디렉터리 생성 실패: %v", err)
	}
	gemMD := filepath.Join(gemDir, "GEMINI.md")
	if err := os.WriteFile(gemMD, []byte("# User Notes\n"), 0o600); err != nil {
		t.Fatalf("GEMINI.md 생성 실패: %v", err)
	}

	cfg := &Config{}
	files := cfg.CollectBootstrapFiles()
	content := string(files["~/.gemini/GEMINI.md"])
	if !strings.Contains(content, "example.com") || !strings.Contains(content, "screenshots") {
		t.Fatalf("부트스트랩 파일에 스크린샷 픽스처 위생 지침이 누락되었습니다: %q", content)
	}
	if len(content) > MaxBootstrapFileSize {
		t.Fatalf("부트스트랩 파일 크기가 상한(%d)을 초과함: %d", MaxBootstrapFileSize, len(content))
	}
}
