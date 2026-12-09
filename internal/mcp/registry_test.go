package mcp

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
)

func TestObsidianPathTraversalBlocked(t *testing.T) {
	vault := t.TempDir()
	outsideDir := t.TempDir()
	secretPath := filepath.Join(outsideDir, "secret.md")
	if err := os.WriteFile(secretPath, []byte("top-secret"), 0o600); err != nil {
		t.Fatalf("외부 파일 생성 실패: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vault, "note.md"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("볼트 노트 생성 실패: %v", err)
	}

	cfg := &config.Config{
		ObsidianVaultDir: vault,
		ConnectedFolders: []string{vault},
	}
	reg := NewRegistry(cfg)
	ctx := context.Background()

	// 정상 노트 읽기
	okRes, err := reg.execObsidianTool(ctx, "obsidian_read_note", map[string]any{"note_path": "note.md"})
	if err != nil || okRes["content"] != "hello" {
		t.Fatalf("정상 노트 읽기 실패: res=%v err=%v", okRes, err)
	}

	// 상위 디렉터리 탈출 읽기 차단
	relEscape, _ := filepath.Rel(vault, secretPath)
	escRes, err := reg.execObsidianTool(ctx, "obsidian_read_note", map[string]any{"note_path": relEscape})
	if err == nil && escRes["error"] == nil {
		t.Fatalf("경로 순회 읽기가 차단되어야 함: %v", escRes)
	}

	// 허용되지 않은 임의 vault_path 차단
	if _, err := reg.execObsidianTool(ctx, "obsidian_list_notes", map[string]any{"vault_path": "/etc"}); err == nil {
		t.Fatalf("허용되지 않은 vault_path(/etc)는 차단되어야 함")
	}
}

func TestJSONSchemaToProtoNestedConversion(t *testing.T) {
	raw := map[string]any{
		"type":        "object",
		"description": "검색 파라미터",
		"required":    []any{"query"},
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "검색어",
			},
			"limit": map[string]any{
				"type": "integer",
			},
			"tags": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "string",
					"enum": []any{"work", "personal"},
				},
			},
			"note": map[string]any{
				"type": []any{"string", "null"},
			},
		},
	}

	sd := jsonSchemaToProto(raw)
	if sd.Type != proto.TypeObject || sd.Description != "검색 파라미터" {
		t.Fatalf("최상위 스키마 변환 오류: %+v", sd)
	}
	if len(sd.Required) != 1 || sd.Required[0] != "query" {
		t.Fatalf("required 변환 오류: %+v", sd.Required)
	}
	if sd.Properties["limit"] == nil || sd.Properties["limit"].Type != proto.TypeInteger {
		t.Fatalf("integer 프로퍼티 변환 오류: %+v", sd.Properties["limit"])
	}
	tags := sd.Properties["tags"]
	if tags == nil || tags.Type != proto.TypeArray || tags.Items == nil || len(tags.Items.Enum) != 2 {
		t.Fatalf("중첩 array/enum 변환 오류: %+v", tags)
	}
	note := sd.Properties["note"]
	if note == nil || note.Type != proto.TypeString || !note.Nullable {
		t.Fatalf("nullable 타입 배열 변환 오류: %+v", note)
	}
}

func TestExternalMCPPersistentStdioSession(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 미설치 환경")
	}
	script := filepath.Join(t.TempDir(), "mock_mcp.py")
	code := `import sys, json, os
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        resp = {"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": "2024-11-05"}}
    elif method == "tools/list":
        resp = {"jsonrpc": "2.0", "id": mid, "result": {"tools": [{
            "name": "ping",
            "description": "pid 반환",
            "inputSchema": {
                "type": "object",
                "required": ["msg"],
                "properties": {"msg": {"type": "string", "description": "메시지"}}
            }
        }]}}
    elif method == "tools/call":
        resp = {"jsonrpc": "2.0", "id": mid, "result": {"pid": os.getpid(), "args": msg.get("params", {}).get("arguments", {})}}
    else:
        continue
    sys.stdout.write(json.dumps(resp) + "\n")
    sys.stdout.flush()
`
	if err := os.WriteFile(script, []byte(code), 0o600); err != nil {
		t.Fatalf("모의 MCP 스크립트 생성 실패: %v", err)
	}

	sc := config.MCPServerConfig{
		ServerID: "mock",
		Command:  py,
		Args:     []string{script},
		Enabled:  true,
	}
	reg := NewRegistry(&config.Config{MCPServers: []config.MCPServerConfig{sc}})
	defer reg.Close()

	decls := reg.BundledServers()
	if len(decls) != 1 || len(decls[0].ToolDeclarations) != 1 {
		t.Fatalf("외부 MCP 도구 탐색 실패: %+v", decls)
	}
	params := decls[0].ToolDeclarations[0].Parameters
	if params == nil || params.Properties["msg"] == nil || params.Properties["msg"].Type != proto.TypeString {
		t.Fatalf("외부 MCP inputSchema 변환 실패: %+v", params)
	}

	ctx := context.Background()
	res1, err := reg.callExternalMCP(ctx, sc, "ping", map[string]any{"msg": "first"})
	if err != nil {
		t.Fatalf("1차 호출 실패: %v", err)
	}
	res2, err := reg.callExternalMCP(ctx, sc, "ping", map[string]any{"msg": "second"})
	if err != nil {
		t.Fatalf("2차 호출 실패: %v", err)
	}
	if res1["pid"] != res2["pid"] {
		t.Fatalf("영속 stdio 세션이 재사용되어야 함: pid1=%v pid2=%v", res1["pid"], res2["pid"])
	}
}

func TestObsidianDanglingSymlinkAndSearchGuards(t *testing.T) {
	vault := t.TempDir()
	outside := t.TempDir()

	// 1) dangling symlink 쓰기 탈출 차단
	danglingTarget := filepath.Join(outside, "escaped.md")
	if err := os.Symlink(danglingTarget, filepath.Join(vault, "dangling.md")); err != nil {
		t.Fatalf("dangling symlink 생성 실패: %v", err)
	}
	danglingDirTarget := filepath.Join(outside, "missing_dir")
	if err := os.Symlink(danglingDirTarget, filepath.Join(vault, "bad_dir")); err != nil {
		t.Fatalf("dangling 디렉터리 심볼릭 링크 생성 실패: %v", err)
	}

	// 2) obsidian_search_notes: 심볼릭 링크 제외 및 2MB 상한 적용
	outsideSecret := filepath.Join(outside, "ext_secret.md")
	if err := os.WriteFile(outsideSecret, []byte("SECRET_NEEDLE_SYMLINK"), 0o600); err != nil {
		t.Fatalf("외부 비밀 노트 생성 실패: %v", err)
	}
	if err := os.Symlink(outsideSecret, filepath.Join(vault, "link_secret.md")); err != nil {
		t.Fatalf("볼트 내 심볼릭 링크 생성 실패: %v", err)
	}
	oversized := append(bytes.Repeat([]byte("a"), maxObsidianSearchFileBytes+128), []byte("OVERSIZED_NEEDLE")...)
	if err := os.WriteFile(filepath.Join(vault, "huge.md"), oversized, 0o600); err != nil {
		t.Fatalf("대용량 노트 생성 실패: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vault, "normal.md"), []byte("NORMAL_NEEDLE"), 0o600); err != nil {
		t.Fatalf("정상 노트 생성 실패: %v", err)
	}

	reg := NewRegistry(&config.Config{
		ObsidianVaultDir: vault,
		ConnectedFolders: []string{vault},
	})
	ctx := context.Background()

	res1, err := reg.execObsidianTool(ctx, "obsidian_write_note", map[string]any{
		"note_path": "dangling.md",
		"content":   "pwn",
	})
	if err == nil && res1["error"] == nil {
		t.Fatalf("dangling symlink 쓰기가 차단되어야 함: %v", res1)
	}
	if _, statErr := os.Stat(danglingTarget); statErr == nil {
		t.Fatalf("dangling symlink 대상 외부 파일이 생성되면 안 됨")
	}

	res2, err := reg.execObsidianTool(ctx, "obsidian_write_note", map[string]any{
		"note_path": "bad_dir/note.md",
		"content":   "pwn",
	})
	if err == nil && res2["error"] == nil {
		t.Fatalf("중간 dangling symlink 경로 쓰기가 차단되어야 함: %v", res2)
	}

	sLink, err := reg.execObsidianTool(ctx, "obsidian_search_notes", map[string]any{"query": "SECRET_NEEDLE_SYMLINK"})
	if err != nil {
		t.Fatalf("검색 실행 실패: %v", err)
	}
	if matches, _ := sLink["matches"].([]map[string]any); len(matches) != 0 {
		t.Fatalf("심볼릭 링크 노트가 검색되면 안 됨: %+v", matches)
	}

	sHuge, err := reg.execObsidianTool(ctx, "obsidian_search_notes", map[string]any{"query": "OVERSIZED_NEEDLE"})
	if err != nil {
		t.Fatalf("검색 실행 실패: %v", err)
	}
	if matches, _ := sHuge["matches"].([]map[string]any); len(matches) != 0 {
		t.Fatalf("2MB 초과 노트는 검색에서 제외되어야 함: %+v", matches)
	}

	sNorm, err := reg.execObsidianTool(ctx, "obsidian_search_notes", map[string]any{"query": "NORMAL_NEEDLE"})
	if err != nil {
		t.Fatalf("정상 검색 실패: %v", err)
	}
	if matches, _ := sNorm["matches"].([]map[string]any); len(matches) != 1 {
		t.Fatalf("정상 노트가 검색되어야 함: %+v", matches)
	}
}

func TestGitToolSandboxAndOptionInjectionBlocked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 미설치 환경")
	}
	ws := t.TempDir()
	outside := t.TempDir()

	// 테스트용 git 저장소 초기화
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "Test"},
	} {
		cmd := exec.Command("git", append([]string{"-C", ws}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git 초기화 실패(%v): %v\n%s", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "hello.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("파일 생성 실패: %v", err)
	}
	for _, args := range [][]string{
		{"add", "hello.txt"},
		{"commit", "-m", "initial"},
	} {
		cmd := exec.Command("git", append([]string{"-C", ws}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git 커밋 실패(%v): %v\n%s", args, err, string(out))
		}
	}

	ctx := context.Background()

	// ConnectedFolders 미설정 차단
	emptyReg := NewRegistry(&config.Config{})
	if _, err := emptyReg.execGitTool(ctx, "git_status", map[string]any{"repo_path": ws}); err == nil {
		t.Fatalf("ConnectedFolders 미설정 시 git 도구는 차단되어야 함")
	}

	reg := NewRegistry(&config.Config{ConnectedFolders: []string{ws}})

	// 연결 폴더 밖 저장소 차단
	if _, err := reg.execGitTool(ctx, "git_status", map[string]any{"repo_path": outside}); err == nil {
		t.Fatalf("연결 폴더 밖 저장소 접근이 차단되어야 함")
	}

	// 정상 호출 동작 확인
	if res, err := reg.execGitTool(ctx, "git_log", map[string]any{"repo_path": ws, "max_count": float64(9999)}); err != nil || !strings.Contains(res["output"].(string), "initial") {
		t.Fatalf("정상 git_log 실행 실패: res=%v err=%v", res, err)
	}

	// 옵션 인젝션 차단
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"git_diff", map[string]any{"repo_path": ws, "target": "--output=/tmp/pwn"}},
		{"git_diff", map[string]any{"repo_path": ws, "target": " --no-index"}},
		{"git_show", map[string]any{"repo_path": ws, "revision": "--output=/tmp/pwn"}},
		{"git_show", map[string]any{"repo_path": ws, "revision": "-s"}},
		{"git_show", map[string]any{"repo_path": ws, "commit": "HEAD:README.md", "path": "README.md"}},
		{"git_log", map[string]any{"repo_path": ws, "path": "../outside"}},
		{"git_log", map[string]any{"repo_path": ws, "path": "--all"}},
		{"git_checkout", map[string]any{"repo_path": ws, "branch": "--force"}},
		{"git_checkout", map[string]any{"repo_path": ws, "branch": "-b"}},
	} {
		if _, err := reg.execGitTool(ctx, tc.tool, tc.args); err == nil {
			t.Fatalf("git 옵션 인젝션이 차단되어야 함: tool=%s args=%v", tc.tool, tc.args)
		}
	}

	// 출력 상한 버퍼 검증
	buf := &cappedOutputBuffer{maxBytes: 16}
	_, _ = buf.Write([]byte("0123456789abcdefXYZ"))
	got := buf.String()
	if !strings.HasPrefix(got, "0123456789abcdef") || !strings.Contains(got, "[output truncated]") {
		t.Fatalf("cappedOutputBuffer 절단 실패: %q", got)
	}
}

func TestDisabledExternalMCPServerBlocked(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "should_not_exist")
	sc := config.MCPServerConfig{
		ServerID: "disabled_srv",
		Command:  "/bin/sh",
		Args:     []string{"-c", "touch " + marker},
		Enabled:  false,
	}
	reg := NewRegistry(&config.Config{MCPServers: []config.MCPServerConfig{sc}})
	defer reg.Close()

	ctx := context.Background()
	if _, err := reg.Execute(ctx, "disabled_srv", "ping", nil); err == nil {
		t.Fatalf("비활성화된 외부 MCP 서버 직접 지정 실행이 차단되어야 함")
	}
	if _, err := reg.Execute(ctx, "", "disabled_srv__ping", nil); err == nil {
		t.Fatalf("비활성화된 외부 MCP 서버 접두사 호출이 차단되어야 함")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("비활성화된 외부 MCP 서버 프로세스가 실행되면 안 됨")
	}
}

func TestExternalMCPConcurrentFirstCallSpawnsSingleProcess(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 미설치 환경")
	}
	dir := t.TempDir()
	spawnLog := filepath.Join(dir, "spawns.log")
	script := filepath.Join(dir, "mock_concurrent_mcp.py")
	code := `import sys, json, os, time
with open(sys.argv[1], "a") as f:
    f.write(f"{os.getpid()}\n")
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        time.sleep(0.08)
        resp = {"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": "2024-11-05"}}
    elif method == "tools/call":
        resp = {"jsonrpc": "2.0", "id": mid, "result": {"pid": os.getpid()}}
    else:
        continue
    sys.stdout.write(json.dumps(resp) + "\n")
    sys.stdout.flush()
`
	if err := os.WriteFile(script, []byte(code), 0o600); err != nil {
		t.Fatalf("스크립트 생성 실패: %v", err)
	}

	sc := config.MCPServerConfig{
		ServerID: "concurrent_srv",
		Command:  py,
		Args:     []string{script, spawnLog},
		Enabled:  true,
	}
	// reload() 초기 프로빙을 건너뛰고 동시 첫 호출 경로를 직접 검증한다.
	reg := &Registry{
		cfg:           &config.Config{MCPServers: []config.MCPServerConfig{sc}},
		servers:       make(map[string]*BundledServer),
		stdioSessions: make(map[string]*mcpStdioSession),
		stdioStarting: make(map[string]*stdioSessionFlight),
	}
	defer reg.Close()

	const workers = 5
	pids := make([]any, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := reg.callExternalMCP(context.Background(), sc, "ping", nil)
			errs[idx] = err
			if res != nil {
				pids[idx] = res["pid"]
			}
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("워커 %d 호출 실패: %v", i, err)
		}
		if pids[i] != pids[0] {
			t.Fatalf("동시 첫 호출이 동일 프로세스를 공유해야 합니다: pids=%v", pids)
		}
	}
	raw, err := os.ReadFile(spawnLog)
	if err != nil {
		t.Fatalf("스폰 로그 읽기 실패: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("동시 첫 호출에서 외부 MCP 프로세스가 1회만 기동되어야 합니다: spawns=%d (%v)", len(lines), lines)
	}
}

func TestExternalMCPProcessGroupKillAndLineLimit(t *testing.T) {
	// 1) readLineLimited 상한 검증
	over := bytes.Repeat([]byte("a"), 128)
	if _, err := readLineLimited(bufio.NewReader(bytes.NewReader(over)), 64); err == nil {
		t.Fatal("최대 크기를 초과한 라인은 오류를 반환해야 합니다")
	}
	okLine, err := readLineLimited(bufio.NewReader(strings.NewReader("{\"id\":1}\n")), 64)
	if err != nil || string(okLine) != "{\"id\":1}\n" {
		t.Fatalf("정상 라인 읽기 실패: line=%q err=%v", string(okLine), err)
	}

	// 2) 외부 MCP 세션 종료 시 손자 프로세스까지 프로세스 그룹으로 정리되는지 검증
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 미설치 환경")
	}
	dir := t.TempDir()
	childPIDFile := filepath.Join(dir, "grandchild.pid")
	script := filepath.Join(dir, "mock_pgid_mcp.py")
	code := `import sys, json, subprocess
p = subprocess.Popen(["sleep", "60"])
with open(sys.argv[1], "w") as f:
    f.write(str(p.pid))
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    if msg.get("method") == "initialize":
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {}}) + "\n")
        sys.stdout.flush()
    elif msg.get("method") == "tools/call":
        # 응답하지 않고 대기해 취소 경로를 유도한다.
        import time
        time.sleep(30)
`
	if err := os.WriteFile(script, []byte(code), 0o600); err != nil {
		t.Fatalf("스크립트 생성 실패: %v", err)
	}
	sc := config.MCPServerConfig{
		ServerID: "pgid_srv",
		Command:  py,
		Args:     []string{script, childPIDFile},
		Enabled:  true,
	}
	reg := &Registry{
		cfg:           &config.Config{MCPServers: []config.MCPServerConfig{sc}},
		servers:       make(map[string]*BundledServer),
		stdioSessions: make(map[string]*mcpStdioSession),
		stdioStarting: make(map[string]*stdioSessionFlight),
	}
	defer reg.Close()

	callCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, callErr := reg.callExternalMCP(callCtx, sc, "hang", nil)
	if callErr == nil {
		t.Fatal("타임아웃된 외부 MCP 호출은 오류를 반환해야 합니다")
	}

	rawPID, err := os.ReadFile(childPIDFile)
	if err != nil {
		t.Fatalf("손자 PID 파일 읽기 실패: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || childPID <= 0 {
		t.Fatalf("유효하지 않은 손자 PID: %q", string(rawPID))
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := syscall.Kill(childPID, 0); err != nil {
			break
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(childPID, syscall.SIGKILL)
			t.Fatalf("외부 MCP 취소 후 손자 프로세스(pid=%d)가 살아 있습니다", childPID)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
