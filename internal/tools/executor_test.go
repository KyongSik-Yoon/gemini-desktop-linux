package tools

import (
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
)

func TestCappedBufferAndBgCommandRaceFree(t *testing.T) {
	cfg := &config.Config{ConnectedFolders: []string{t.TempDir()}}
	ex := NewExecutor(cfg, nil, nil, nil)

	ctx := context.Background()
	res, err := ex.toolRunCommand(ctx, "", "", map[string]any{
		"command":    "for i in $(seq 1 5); do echo line-$i; sleep 0.05; done",
		"timeout_ms": 80,
	})
	if err != nil {
		t.Fatalf("toolRunCommand 실패: %v", err)
	}
	cmdID, _ := res["command_id"].(string)
	if cmdID != "" {
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = ex.toolCommandStatus(ctx, map[string]any{
					"command_id":   cmdID,
					"wait_seconds": 1,
				})
			}()
		}
		wg.Wait()
	}
}

func TestReadSkillPathTraversalBlocked(t *testing.T) {
	cfg := &config.Config{}
	ex := NewExecutor(cfg, nil, nil, nil)
	for _, bad := range []string{"../secret", "../../etc/passwd", "a/b", "..", "."} {
		if _, err := ex.toolReadSkill(map[string]any{"name": bad}); err == nil {
			t.Fatalf("경로 순회 스킬 이름 %q가 차단되어야 함", bad)
		}
	}
}

func TestReplaceFileContentGuardsEmptyOldStrAndPreservesMode(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho hi\n"), 0o750); err != nil {
		t.Fatalf("테스트 파일 생성 실패: %v", err)
	}
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{dir}}, nil, nil, nil)
	if _, err := ex.toolReplaceFileContent(map[string]any{
		"path":    p,
		"old_str": "",
		"new_str": "x",
	}); err == nil {
		t.Fatalf("빈 old_str는 에러를 반환해야 함")
	}
	if _, err := ex.toolReplaceFileContent(map[string]any{
		"path":    p,
		"old_str": "hi",
		"new_str": "hello",
	}); err != nil {
		t.Fatalf("치환 실패: %v", err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat 실패: %v", err)
	}
	if fi.Mode().Perm() != 0o750 {
		t.Fatalf("기존 권한 0750이 유지되어야 함: got %o", fi.Mode().Perm())
	}
}

func TestTruncateStrUTF8Safe(t *testing.T) {
	s := strings.Repeat("가", 10) // 30 bytes
	got := truncateStr(s, 5)
	if !strings.HasPrefix(got, "가\n...") {
		t.Fatalf("UTF-8 경계 보존 절단 실패: %q", got)
	}
}

func TestWorkspacePathSandboxBoundaries(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret-value"), 0o600); err != nil {
		t.Fatalf("외부 파일 생성 실패: %v", err)
	}
	insideFile := filepath.Join(ws, "ok.txt")
	if err := os.WriteFile(insideFile, []byte("hello world"), 0o600); err != nil {
		t.Fatalf("내부 파일 생성 실패: %v", err)
	}

	// 1) ConnectedFolders 미설정 시 명시적 오류
	emptyEx := NewExecutor(&config.Config{}, nil, nil, nil)
	if _, err := emptyEx.toolReadFile(map[string]any{"path": insideFile}); err == nil {
		t.Fatalf("ConnectedFolders가 비어 있을 때 read_file은 차단되어야 함")
	}

	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)
	ctx := context.Background()

	// 정상 내부 파일 읽기
	res, err := ex.toolReadFile(map[string]any{"path": insideFile})
	if err != nil || res["content"] != "hello world" {
		t.Fatalf("연결 폴더 내부 파일 읽기 실패: res=%v err=%v", res, err)
	}

	// 2) 연결 폴더 밖 경로 접근 차단 (파일 도구 + Drive 도구)
	if _, err := ex.toolReadFile(map[string]any{"path": outsideFile}); err == nil {
		t.Fatalf("외부 경로 read_file이 차단되어야 함")
	}
	if _, _, _, err := ex.toolViewFile(ctx, map[string]any{"path": outsideFile}); err == nil {
		t.Fatalf("외부 경로 view_file이 차단되어야 함")
	}
	if _, err := ex.toolWriteFile(map[string]any{"path": filepath.Join(outside, "new.txt"), "content": "x"}); err == nil {
		t.Fatalf("외부 경로 write_file이 차단되어야 함")
	}
	if _, err := ex.toolListDirectory(map[string]any{"path": outside}); err == nil {
		t.Fatalf("외부 경로 list_directory가 차단되어야 함")
	}
	if _, err := ex.toolFindByName(map[string]any{"directory": outside, "pattern": "*"}); err == nil {
		t.Fatalf("외부 경로 find_by_name이 차단되어야 함")
	}
	if _, err := ex.toolGrepSearch(ctx, map[string]any{"path": outside, "query": "secret"}); err == nil {
		t.Fatalf("외부 경로 grep_search가 차단되어야 함")
	}
	if _, err := ex.toolUploadToDrive(ctx, map[string]any{"FilePath": outsideFile}); err == nil {
		t.Fatalf("외부 경로 upload_to_drive가 차단되어야 함")
	}
	if _, err := ex.toolDownloadFromDrive(ctx, map[string]any{"FileId": "id1", "AbsolutePath": filepath.Join(outside, "dl.txt")}); err == nil {
		t.Fatalf("외부 경로 download_from_drive가 차단되어야 함")
	}
	if _, err := ex.toolExportFromDrive(ctx, map[string]any{"FileId": "id1", "AbsolutePath": filepath.Join(outside, "exp.pdf")}); err == nil {
		t.Fatalf("외부 경로 export_from_drive가 차단되어야 함")
	}

	// 3) 심볼릭 링크 탈출(기존 대상 + dangling symlink) 차단
	linkToOutside := filepath.Join(ws, "link_secret.txt")
	if err := os.Symlink(outsideFile, linkToOutside); err != nil {
		t.Fatalf("심볼릭 링크 생성 실패: %v", err)
	}
	if _, err := ex.toolReadFile(map[string]any{"path": linkToOutside}); err == nil {
		t.Fatalf("외부를 가리키는 심볼릭 링크 읽기가 차단되어야 함")
	}

	danglingTarget := filepath.Join(outside, "created_via_dangling.txt")
	danglingLink := filepath.Join(ws, "dangling.txt")
	if err := os.Symlink(danglingTarget, danglingLink); err != nil {
		t.Fatalf("dangling symlink 생성 실패: %v", err)
	}
	if _, err := ex.toolWriteFile(map[string]any{"path": danglingLink, "content": "pwn"}); err == nil {
		t.Fatalf("dangling symlink 쓰기가 차단되어야 함")
	}
	if _, err := os.Stat(danglingTarget); err == nil {
		t.Fatalf("dangling symlink 대상 외부 파일이 생성되면 안 됨")
	}

	danglingDirTarget := filepath.Join(outside, "nonexistent_dir")
	danglingDirLink := filepath.Join(ws, "dangling_dir")
	if err := os.Symlink(danglingDirTarget, danglingDirLink); err != nil {
		t.Fatalf("dangling 디렉터리 심볼릭 링크 생성 실패: %v", err)
	}
	if _, err := ex.toolWriteFile(map[string]any{"path": filepath.Join(danglingDirLink, "sub.txt"), "content": "pwn"}); err == nil {
		t.Fatalf("중간 dangling symlink 경로 쓰기가 차단되어야 함")
	}

	// 4) 민감 경로 거부목록 차단(홈 디렉터리 전체가 연결된 경우에도 차단)
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
	for _, rel := range []string{
		".ssh/id_rsa",
		".gnupg/secring.gpg",
		".aws/credentials",
		".config/gemini-remote/token.json",
	} {
		full := filepath.Join(fakeHome, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("민감 디렉터리 생성 실패: %v", err)
		}
		if err := os.WriteFile(full, []byte("sensitive"), 0o600); err != nil {
			t.Fatalf("민감 파일 생성 실패: %v", err)
		}
	}
	homeEx := NewExecutor(&config.Config{ConnectedFolders: []string{fakeHome}}, nil, nil, nil)
	for _, target := range []string{
		"~/.ssh/id_rsa",
		"~/.gnupg/secring.gpg",
		"~/.aws/credentials",
		"~/.config/gemini-remote/token.json",
	} {
		if _, err := homeEx.toolReadFile(map[string]any{"path": target}); err == nil {
			t.Fatalf("민감 경로 %q 접근이 차단되어야 함", target)
		}
	}
}

func TestFileSizeLimitsAndGrepSkipsSymlink(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	// 크기 상한 테스트
	bigFile := filepath.Join(ws, "big.bin")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte("a"), 1024), 0o600); err != nil {
		t.Fatalf("파일 생성 실패: %v", err)
	}
	if _, err := readRegularFileLimited(bigFile, 512); err == nil {
		t.Fatalf("크기 상한 초과 파일은 오류를 반환해야 함")
	}
	if _, err := readRegularFileLimited(ws, 1024); err == nil {
		t.Fatalf("디렉터리(비정규 파일)는 오류를 반환해야 함")
	}
	if _, err := readLimitedBody(bytes.NewReader(bytes.Repeat([]byte("b"), 256)), 100); err == nil {
		t.Fatalf("응답 본문 크기 상한 초과 시 오류를 반환해야 함")
	}

	// grep_search 심볼릭 링크 건너뛰기 테스트
	secretFile := filepath.Join(outside, "ext.txt")
	if err := os.WriteFile(secretFile, []byte("UNIQUE_SECRET_TOKEN"), 0o600); err != nil {
		t.Fatalf("외부 파일 생성 실패: %v", err)
	}
	if err := os.Symlink(secretFile, filepath.Join(ws, "ext_link.txt")); err != nil {
		t.Fatalf("심볼릭 링크 생성 실패: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "local.txt"), []byte("LOCAL_MATCH_TOKEN"), 0o600); err != nil {
		t.Fatalf("내부 파일 생성 실패: %v", err)
	}

	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)
	res, err := ex.toolGrepSearch(context.Background(), map[string]any{"path": ws, "query": "UNIQUE_SECRET_TOKEN"})
	if err != nil {
		t.Fatalf("grep_search 실패: %v", err)
	}
	if matches, _ := res["matches"].([]map[string]any); len(matches) != 0 {
		t.Fatalf("심볼릭 링크 대상이 grep_search에 노출되면 안 됨: %+v", matches)
	}
}

func TestConnectFoldersBlocksSystemAndSensitivePaths(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))

	sshDir := filepath.Join(fakeHome, ".ssh")
	cfgDir := filepath.Join(fakeHome, ".config", "gemini-remote")
	projDir := filepath.Join(fakeHome, "project")
	for _, d := range []string{sshDir, cfgDir, projDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("디렉터리 생성 실패: %v", err)
		}
	}

	cfg := &config.Config{}
	ex := NewExecutor(cfg, nil, nil, nil)
	res, err := ex.toolConnectFolders(map[string]any{
		"paths": []any{"/", "/etc", "/usr", "/var", "/bin", "/sbin", "/proc", "/sys", "/dev", "~/.ssh", "~/.config/gemini-remote", projDir},
	})
	if err != nil {
		t.Fatalf("toolConnectFolders 오류: %v", err)
	}
	connected, _ := res["connected_folders"].([]string)
	if len(connected) != 1 || connected[0] != projDir {
		t.Fatalf("안전한 프로젝트 폴더만 연결되어야 함: got=%v want=[%s]", connected, projDir)
	}
	rejected, _ := res["rejected_folders"].([]string)
	if len(rejected) != 11 {
		t.Fatalf("시스템·민감 경로 11개가 모두 거부되어야 함: got=%d (%v)", len(rejected), rejected)
	}
}

func TestReadSkillSymlinkEscapeBlocked(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.md")
	if err := os.WriteFile(secretFile, []byte("top-secret-skill"), 0o600); err != nil {
		t.Fatalf("외부 파일 생성 실패: %v", err)
	}

	skillsBase := filepath.Join(fakeHome, ".gemini", "config", "skills")
	evilSkillDir := filepath.Join(skillsBase, "evil")
	goodSkillDir := filepath.Join(skillsBase, "good")
	if err := os.MkdirAll(evilSkillDir, 0o700); err != nil {
		t.Fatalf("evil 스킬 디렉터리 생성 실패: %v", err)
	}
	if err := os.MkdirAll(goodSkillDir, 0o700); err != nil {
		t.Fatalf("good 스킬 디렉터리 생성 실패: %v", err)
	}
	if err := os.Symlink(secretFile, filepath.Join(evilSkillDir, "SKILL.md")); err != nil {
		t.Fatalf("evil SKILL.md 심볼릭 링크 생성 실패: %v", err)
	}
	if err := os.WriteFile(filepath.Join(goodSkillDir, "SKILL.md"), []byte("# Good Skill"), 0o600); err != nil {
		t.Fatalf("good SKILL.md 생성 실패: %v", err)
	}

	ex := NewExecutor(&config.Config{}, nil, nil, nil)
	if _, err := ex.toolReadSkill(map[string]any{"name": "evil"}); err == nil {
		t.Fatalf("외부를 가리키는 스킬 심볼릭 링크가 차단되어야 함")
	}
	res, err := ex.toolReadSkill(map[string]any{"name": "good"})
	if err != nil || res["content"] != "# Good Skill" {
		t.Fatalf("정상 스킬 읽기 실패: res=%v err=%v", res, err)
	}
}

func waitForPIDGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); err != nil {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("프로세스 그룹 종료 후 손자 프로세스(pid=%d)가 여전히 살아 있습니다", pid)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestRunCommandProcessGroupKillCloseAndMaxConcurrent(t *testing.T) {
	ws := t.TempDir()
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)
	defer ex.Close()

	// 1) 컨텍스트 취소 시 손자 프로세스까지 프로세스 그룹으로 종료 확인
	pidFile := filepath.Join(ws, "grandchild.pid")
	cctx, cancel := context.WithCancel(context.Background())
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				cancel()
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		cancel()
	}()
	_, err := ex.toolRunCommand(cctx, "", "", map[string]any{
		"command":    "sleep 60 & echo $! > " + pidFile + "; wait",
		"timeout_ms": 5000,
	})
	if err == nil {
		t.Fatal("취소된 명령은 오류를 반환해야 합니다")
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("손자 PID 파일 읽기 실패: %v", err)
	}
	gpid, _ := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if gpid <= 0 {
		t.Fatalf("유효하지 않은 손자 PID: %q", string(rawPID))
	}
	waitForPIDGone(t, gpid)

	// 2) 동시 실행 백그라운드 프로세스 수 상한(16) 및 Executor.Close() 정리 검증
	pidFile2 := filepath.Join(ws, "close_grandchild.pid")
	for i := 0; i < maxRunningProcs; i++ {
		cmdStr := "sleep 60"
		if i == 0 {
			cmdStr = "sleep 60 & echo $! > " + pidFile2 + "; wait"
		}
		res, err := ex.toolRunCommand(context.Background(), "", "", map[string]any{
			"command":    cmdStr,
			"timeout_ms": 40,
		})
		if err != nil || res["status"] != "running" {
			t.Fatalf("%d번째 백그라운드 명령 시작 실패: res=%v err=%v", i+1, res, err)
		}
	}
	if _, err := ex.toolRunCommand(context.Background(), "", "", map[string]any{
		"command":    "sleep 60",
		"timeout_ms": 40,
	}); err == nil {
		t.Fatalf("동시 실행 상한(%d) 초과 시 오류를 반환해야 합니다", maxRunningProcs)
	}
	ex.Close()
	if b, err := os.ReadFile(pidFile2); err == nil {
		if p, _ := strconv.Atoi(strings.TrimSpace(string(b))); p > 0 {
			waitForPIDGone(t, p)
		}
	}
}

func TestSendCommandInputDoesNotDeadlockOnFullPipe(t *testing.T) {
	ws := t.TempDir()
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)
	defer ex.Close()

	// stdin을 전혀 읽지 않고 대기하는 자식 프로세스 기동
	res, err := ex.toolRunCommand(context.Background(), "", "", map[string]any{
		"command":    "sleep 30",
		"timeout_ms": 40,
	})
	if err != nil {
		t.Fatalf("명령 시작 실패: %v", err)
	}
	cmdID := res["command_id"].(string)

	// 파이프 버퍼(리눅스 기본 64KB)를 초과하는 입력을 비동기로 기록해 Write가 블로킹되도록 유도
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		_, _ = ex.toolSendCommandInput(context.Background(), map[string]any{
			"command_id": cmdID,
			"input":      strings.Repeat("X", 512*1024),
			"wait_ms":    0,
		})
	}()
	time.Sleep(50 * time.Millisecond)

	// proc.mu가 풀려 있어야 terminate 호출이 데드락 없이 즉시 자식을 종료하고 쓰기도 해제된다.
	termDone := make(chan error, 1)
	go func() {
		_, terr := ex.toolSendCommandInput(context.Background(), map[string]any{
			"command_id": cmdID,
			"terminate":  true,
			"wait_ms":    200,
		})
		termDone <- terr
	}()

	select {
	case err := <-termDone:
		if err != nil {
			t.Fatalf("terminate 실패: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("파이프 포화 중 terminate 호출이 데드락되었습니다")
	}
	select {
	case <-writeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("종료 후 블로킹된 stdin 쓰기가 해제되지 않았습니다")
	}
}

func TestRunPythonCappedOutputAndProcessGroupKill(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 미설치 환경")
	}
	ws := t.TempDir()
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)
	defer ex.Close()

	// 1) 대용량 출력 상한(cappedBuffer) 확인
	res, err := ex.toolRunPython(context.Background(), map[string]any{
		"code": `print("hello world " * 40000)`,
	})
	if err != nil {
		t.Fatalf("toolRunPython 실패: %v", err)
	}
	out, _ := res["stdout"].(string)
	if len(out) > 20000 {
		t.Fatalf("stdout이 상한 내로 절단되어야 합니다: len=%d", len(out))
	}

	// 2) 취소 시 손자 프로세스 정리 확인
	pidFile := filepath.Join(ws, "py_child.pid")
	cctx, cancel := context.WithCancel(context.Background())
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) != "" {
				cancel()
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		cancel()
	}()
	_, _ = ex.toolRunPython(cctx, map[string]any{
		"code": `import subprocess, time
p = subprocess.Popen(["sleep", "60"])
open(` + strconv.Quote(pidFile) + `, "w").write(str(p.pid))
time.sleep(60)`,
	})
	if b, err := os.ReadFile(pidFile); err == nil {
		if gpid, _ := strconv.Atoi(strings.TrimSpace(string(b))); gpid > 0 {
			waitForPIDGone(t, gpid)
		}
	}
}

func TestListDirectoryFindByNameGrepSearchSchemaAlignment(t *testing.T) {
	ws := t.TempDir()
	subDir := filepath.Join(ws, "alpha")
	deepDir := filepath.Join(subDir, "beta")
	if err := os.MkdirAll(deepDir, 0o755); err != nil {
		t.Fatalf("디렉터리 생성 실패: %v", err)
	}
	rootFile := filepath.Join(ws, "root.txt")
	subFile := filepath.Join(subDir, "item.txt")
	deepFile := filepath.Join(deepDir, "deep.txt")
	for p, body := range map[string]string{
		rootFile: "Alpha[0] foo123 aXb\n",
		subFile:  "alpha[0] bar\n",
		deepFile: "deep match\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("파일 생성 실패: %v", err)
		}
	}
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)

	// 1) list_directory recursive + max_depth
	resD1, err := ex.toolListDirectory(map[string]any{"path": ws, "recursive": true, "max_depth": 1})
	if err != nil {
		t.Fatalf("list_directory(max_depth=1) 실패: %v", err)
	}
	entriesD1 := resD1["entries"].([]map[string]any)
	if len(entriesD1) != 2 { // alpha, root.txt
		t.Fatalf("max_depth=1 결과 개수 불일치: got=%d (%v)", len(entriesD1), entriesD1)
	}
	resD2, err := ex.toolListDirectory(map[string]any{"path": ws, "recursive": true, "max_depth": 2})
	if err != nil {
		t.Fatalf("list_directory(max_depth=2) 실패: %v", err)
	}
	entriesD2 := resD2["entries"].([]map[string]any)
	if len(entriesD2) != 4 { // alpha, alpha/beta, alpha/item.txt, root.txt (deep.txt 제외)
		t.Fatalf("max_depth=2 결과 개수 불일치: got=%d (%v)", len(entriesD2), entriesD2)
	}

	// 2) find_by_name type 필터(file / directory / any) + max_depth
	resFiles, err := ex.toolFindByName(map[string]any{"directory": ws, "pattern": "*", "type": "file"})
	if err != nil {
		t.Fatalf("find_by_name(type=file) 실패: %v", err)
	}
	fileMatches := resFiles["matches"].([]string)
	if len(fileMatches) != 3 {
		t.Fatalf("type=file 결과 불일치: got=%v", fileMatches)
	}
	resDirs, err := ex.toolFindByName(map[string]any{"directory": ws, "pattern": "*", "type": "directory"})
	if err != nil {
		t.Fatalf("find_by_name(type=directory) 실패: %v", err)
	}
	dirMatches := resDirs["matches"].([]string)
	if len(dirMatches) != 2 {
		t.Fatalf("type=directory 결과 불일치: got=%v", dirMatches)
	}
	resDepth1Files, err := ex.toolFindByName(map[string]any{"directory": ws, "pattern": "*", "type": "file", "max_depth": 1})
	if err != nil {
		t.Fatalf("find_by_name(max_depth=1) 실패: %v", err)
	}
	if got := resDepth1Files["matches"].([]string); len(got) != 1 || got[0] != rootFile {
		t.Fatalf("max_depth=1 파일 제한 실패: got=%v", got)
	}

	// 3) grep_search: is_regex=false(리터럴), is_regex=true(정규식), 잘못된 정규식 폴백 시 case_insensitive 유지
	litRes, err := ex.toolGrepSearch(context.Background(), map[string]any{"path": ws, "query": "a.b", "is_regex": false})
	if err != nil {
		t.Fatalf("grep_search(is_regex=false) 실패: %v", err)
	}
	if matches, _ := litRes["matches"].([]map[string]any); len(matches) != 0 {
		t.Fatalf("is_regex=false에서 'a.b'가 'aXb'와 매치되면 안 됨: %v", matches)
	}
	reRes, err := ex.toolGrepSearch(context.Background(), map[string]any{"path": ws, "query": "foo[0-9]+", "is_regex": true})
	if err != nil {
		t.Fatalf("grep_search(is_regex=true) 실패: %v", err)
	}
	if matches, _ := reRes["matches"].([]map[string]any); len(matches) != 1 {
		t.Fatalf("is_regex=true 정규식 매치 실패: %v", matches)
	}
	fallbackRes, err := ex.toolGrepSearch(context.Background(), map[string]any{"path": ws, "query": "ALPHA[0", "is_regex": true, "case_insensitive": true})
	if err != nil {
		t.Fatalf("grep_search(정규식 폴백) 실패: %v", err)
	}
	if matches, _ := fallbackRes["matches"].([]map[string]any); len(matches) != 2 {
		t.Fatalf("잘못된 정규식 폴백 시 case_insensitive가 유지되어야 합니다(2건 기대): got=%d (%v)", len(matches), matches)
	}
}

func TestDriveWorkspaceCompatibilityAndTempFallback(t *testing.T) {
	ws := t.TempDir()
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)

	// 1) ConvertToWorkspaceFormat 매핑 확인
	cases := map[string]string{
		"/tmp/report.docx": "application/vnd.google-apps.document",
		"/tmp/sheet.xlsx":  "application/vnd.google-apps.spreadsheet",
		"/tmp/deck.pptx":   "application/vnd.google-apps.presentation",
		"/tmp/data.tsv":    "application/vnd.google-apps.spreadsheet",
		"/tmp/photo.png":   "",
	}
	for path, want := range cases {
		if got := workspaceTargetMimeType(path, ""); got != want {
			t.Fatalf("workspaceTargetMimeType(%q): got=%q want=%q", path, got, want)
		}
	}

	// 2) DestinationPath 생략 시 임시 디렉터리 폴백 경로 생성
	p, err := ex.resolveDriveDestPath("", "1AbC_xyz-99", ".pdf")
	if err != nil {
		t.Fatalf("임시 경로 폴백 실패: %v", err)
	}
	if !strings.HasSuffix(p, "1AbC_xyz-99.pdf") || !strings.Contains(p, "gemini-drive-downloads") {
		t.Fatalf("임시 경로 형식 불일치: %s", p)
	}

	// 3) 명시 경로는 워크스페이스 경계 검사 유지
	if _, err := ex.resolveDriveDestPath("/etc/passwd", "1AbC", ""); err == nil {
		t.Fatal("워크스페이스 외부 명시 경로는 거부되어야 합니다")
	}
	inWS := filepath.Join(ws, "out.pdf")
	if got, err := ex.resolveDriveDestPath(inWS, "1AbC", ".pdf"); err != nil || got != inWS {
		t.Fatalf("워크스페이스 내부 경로 허용 실패: got=%q err=%v", got, err)
	}
}

func TestParseSkillFrontmatterAndGranularCUADispatch(t *testing.T) {
	name, desc := parseSkillFrontmatter("---\nname: my-skill\ndescription: \"테스트 스킬 설명\"\n---\n# 본문\n")
	if name != "my-skill" || desc != "테스트 스킬 설명" {
		t.Fatalf("frontmatter 파싱 불일치: name=%q desc=%q", name, desc)
	}

	// 세분화 CUA 도구 중 run_applescript는 MCP로 빠지지 않고 명확한 Linux 미지원 에러를 반환해야 한다.
	ws := t.TempDir()
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)
	resp := ex.ExecuteCall(context.Background(), CallRequest{
		ID:   "call_1",
		Name: "client:run_applescript",
		Args: map[string]any{"Script": `tell application "Notes" to count notes`},
	}, true)
	errStr, _ := resp.Response["error"].(string)
	if !strings.Contains(errStr, "macOS-only") {
		t.Fatalf("run_applescript 에러 메시지 불일치: %+v", resp.Response)
	}
}
