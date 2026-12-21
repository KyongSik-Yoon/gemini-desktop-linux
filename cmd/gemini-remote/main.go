package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/daemon"
	"github.com/sam/gemini-remote-linux/internal/mcp"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
	"github.com/sam/gemini-remote-linux/internal/scotty"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

type acceptTosClient interface {
	GetUserStatus(context.Context) (*proto.UserStatusResult, error)
	AcceptTermsOfService(context.Context) error
}

func handleAcceptTos(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	client := robin.NewClient(cfg, authMgr, nil, nil)
	if err := runAcceptTos(ctx, args, os.Stdin, os.Stdout, client); err != nil {
		fatalf("AcceptTermsOfService 실패: %v", err)
	}
}

func runAcceptTos(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer, client acceptTosClient) error {
	yes := false
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			fmt.Fprintln(stdout, "사용법: gemini-remote accept-tos [--yes|-y]")
			fmt.Fprintln(stdout, "업데이트된 Gemini 서비스 약관(ToS)에 동의합니다.")
			fmt.Fprintln(stdout, "  --yes, -y  확인 프롬프트 없이 즉시 동의")
			fmt.Fprintln(stdout, "약관 링크:")
			fmt.Fprintln(stdout, "  https://policies.google.com/terms/generative-ai")
			fmt.Fprintln(stdout, "  https://policies.google.com/terms")
			return nil
		case "--yes", "-y":
			yes = true
		default:
			return fmt.Errorf("accept-tos: 알 수 없는 인자 %q", arg)
		}
	}

	status, err := client.GetUserStatus(ctx)
	if err != nil && !robin.IsTermsOfServiceRequired(err) {
		return err
	}
	if err == nil && (status == nil || !status.NeedsTosAcceptance()) {
		fmt.Fprintln(stdout, "Gemini 서비스 약관(ToS) 동의가 필요하지 않습니다.")
		return nil
	}

	fmt.Fprintln(stdout, "https://policies.google.com/terms/generative-ai")
	fmt.Fprintln(stdout, "https://policies.google.com/terms")

	if !yes {
		fmt.Fprint(stdout, "위 약관에 동의하시겠습니까? [y/N]: ")
		line, readErr := bufio.NewReader(stdin).ReadString('\n')
		if readErr != nil && len(line) == 0 {
			fmt.Fprintln(stdout, "동의가 취소되었습니다.")
			return nil
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer != "y" && answer != "yes" {
			fmt.Fprintln(stdout, "동의가 취소되었습니다.")
			return nil
		}
	}

	if err := client.AcceptTermsOfService(ctx); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "Gemini 서비스 약관(ToS) 동의가 완료되었습니다.")
	return nil
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.LoadOrInit()
	if err != nil {
		fatalf("설정 로드 실패: %v", err)
	}
	authMgr := auth.NewManager()
	_ = authMgr.LoadFromDisk()

	cmd := os.Args[1]
	switch cmd {
	case "extract-keys":
		if len(os.Args) < 3 {
			fatalf("사용법: gemini-remote extract-keys <Gemini.app 또는 Gemini 바이너리 경로>")
		}
		cid, csec, err := auth.ExtractCredentialsFromApp(os.Args[2])
		if err != nil {
			fatalf("OAuth 자격증명 추출 실패: %v", err)
		}
		cfg.OAuthClientID = cid
		cfg.OAuthClientSecret = csec
		if err := cfg.Save(); err != nil {
			fatalf("설정 파일 저장 실패: %v", err)
		}
		cfgPath, _ := config.ConfigPath()
		fmt.Printf("OAuth 자격증명 추출 및 저장 완료 (%s)\n", cfgPath)

	case "login":
		noBrowser := len(os.Args) > 2 && os.Args[2] == "--no-browser"
		if err := authMgr.LoginInteractive(ctx, !noBrowser); err != nil {
			fatalf("OAuth 로그인 실패: %v", err)
		}
		fmt.Println("OAuth 로그인 및 토큰 저장이 완료되었습니다.")

	case "import-token":
		raw, err := readImportToken(os.Args[2:], os.Stdin)
		if err != nil {
			fatalf("사용법: gemini-remote import-token [<token>|-] (생략 또는 '-' 시 stdin 읽기)\n%v", err)
		}
		if err := authMgr.ImportToken(ctx, raw); err != nil {
			fatalf("토큰 가져오기 실패: %v", err)
		}
		fmt.Println("토큰 저장 및 갱신 검증이 완료되었습니다.")

	case "accept-tos":
		handleAcceptTos(ctx, cfg, authMgr, os.Args[2:])

	case "register":
		// RegisterDevice는 도구 선언 스키마만 필요하며 외부 MCP 프로빙/기동은 불필요하다.
		exec := tools.NewExecutor(cfg, authMgr, nil, nil)
		robinCli := robin.NewClient(cfg, authMgr, exec, nil)
		res, err := robinCli.RegisterDevice(ctx)
		if err != nil {
			fatalf("RegisterDevice 실패: %v", err)
		}
		fmt.Printf("기기 등록 완료:\n  device_id:        %s\n  device_name:      %s\n  target_surface:   %d (GEMINI_MACOS)\n  delivery_address: %s\n",
			cfg.DeviceID, cfg.DeviceName, res.TargetSurface, res.DeliveryAddress)

	case "unregister":
		robinCli := robin.NewClient(cfg, authMgr, nil, nil)
		if err := robinCli.UnregisterDevice(ctx); err != nil {
			fatalf("UnregisterDevice 실패: %v", err)
		}
		fmt.Printf("기기 등록 해제 완료 (device_id=%s)\n", cfg.DeviceID)

	case "devices":
		robinCli := robin.NewClient(cfg, authMgr, nil, nil)
		devs, err := robinCli.ListDevices(ctx)
		if err != nil {
			fatalf("ListDevices 실패: %v", err)
		}
		if len(devs) == 0 {
			fmt.Println("등록된 원격 데스크톱 기기가 없습니다.")
			return
		}
		for i, dev := range devs {
			fmt.Printf("[%d] %s (device_id=%s, remote=%v, tools=%d)\n",
				i+1, dev.DeviceName, dev.DeviceID, dev.RemoteEnabled, dev.ToolCount)
			for _, f := range dev.Folders {
				fmt.Printf("    - folder: %s\n", f)
			}
		}

	case "serve":
		d := daemon.New(cfg, authMgr)
		defer d.Close()
		if err := d.Serve(ctx); err != nil && ctx.Err() == nil {
			d.Close()
			fatalf("데몬 비정상 종료: %v", err)
		}

	case "agent":
		robinCli := robin.NewClient(cfg, authMgr, nil, nil)
		jsonOut := len(os.Args) > 2 && os.Args[2] == "--json"
		mono, monoErr := robinCli.GetMonothreadConversation(ctx, "", 10, "", true)
		runs, runsErr := robinCli.ListVegaTaskRuns(ctx, "", 15, "", false)
		tasks, tasksErr := robinCli.ListVegaTasks(ctx, false, 15, "")
		if jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			errStr := func(e error) string {
				if e == nil {
					return ""
				}
				return e.Error()
			}
			_ = enc.Encode(map[string]any{
				"monothread": mono,
				"runs":       runs,
				"tasks":      tasks,
				"errors": map[string]string{
					"monothread": errStr(monoErr),
					"runs":       errStr(runsErr),
					"tasks":      errStr(tasksErr),
				},
			})
			return
		}
		if monoErr != nil {
			fmt.Printf("Monothread 조회 실패: %v\n", monoErr)
		} else if mono != nil {
			fmt.Printf("Monothread: conversation_id=%s turns=%d clusters=%d in_flight=%s\n",
				mono.ConversationID, len(mono.Turns), len(mono.TopicClusters), mono.InFlightRequestID)
		}
		if runsErr != nil {
			fmt.Printf("VegaTaskRuns 조회 실패: %v\n", runsErr)
		} else if runs != nil {
			fmt.Printf("에이전트 실행(Runs): %d건\n", len(runs.Runs))
			for i, r := range runs.Runs {
				fmt.Printf("  [%d] [%s] %s (run_id=%s, task_id=%s)\n", i+1, r.StateLabel, r.Title, r.RunID, r.TaskID)
			}
		}
		if tasksErr != nil {
			fmt.Printf("VegaTasks 조회 실패: %v\n", tasksErr)
		} else if tasks != nil {
			fmt.Printf("에이전트 태스크(Tasks): %d건\n", len(tasks.Tasks))
			for i, t := range tasks.Tasks {
				fmt.Printf("  [%d] [%s] %s (task_id=%s)\n", i+1, t.StatusLabel, t.Title, t.TaskID)
			}
		}

	case "folders":
		handleFolders(cfg, os.Args[2:])

	case "service":
		handleService(os.Args[2:])

	case "test-tool":
		handleTestTool(ctx, cfg, authMgr, os.Args[2:])

	case "chats":
		handleChats(ctx, cfg, authMgr, os.Args[2:])

	case "history":
		handleHistory(ctx, cfg, authMgr, os.Args[2:])

	case "branch":
		handleBranch(ctx, cfg, authMgr, os.Args[2:])

	case "skills":
		handleSkills(ctx, cfg, authMgr, os.Args[2:])

	case "quota":
		handleQuota(ctx, cfg, authMgr, os.Args[2:])

	case "imports":
		handleImports(ctx, cfg, authMgr, os.Args[2:])

	case "ask":
		handleAsk(ctx, cfg, authMgr, os.Args[2:])

	case "chat":
		handleChatREPL(ctx, cfg, authMgr, os.Args[2:])

	case "mcp-serve":
		handleMCPServe(ctx, cfg, authMgr)

	case "mcp":
		handleMCP(ctx, cfg, authMgr, os.Args[2:])

	case "status":
		cfgPath, _ := config.ConfigPath()
		tokPath, _ := config.TokenPath()
		sockPath, _ := config.SocketPath()
		fmt.Printf("설정 파일: %s\n토큰 파일: %s\n로컬 소켓: %s\n기기 ID:   %s\n기기 이름: %s\n연결 폴더: %v\n",
			cfgPath, tokPath, sockPath, cfg.DeviceID, cfg.DeviceName, cfg.ConnectedFolders)

	case "doctor":
		handleDoctor(ctx, cfg, authMgr, os.Args[2:])

	default:
		printUsage()
		os.Exit(1)
	}
}

func expandHomePath(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func readImportToken(args []string, stdin io.Reader) (string, error) {
	if len(args) > 0 && args[0] != "-" {
		tok := strings.TrimSpace(args[0])
		if tok == "" {
			return "", fmt.Errorf("토큰이 비어 있습니다")
		}
		return tok, nil
	}
	if stdin == nil {
		return "", fmt.Errorf("표준 입력에서 토큰을 읽을 수 없습니다")
	}
	data, err := io.ReadAll(io.LimitReader(stdin, 64*1024))
	if err != nil {
		return "", fmt.Errorf("표준 입력 토큰 읽기 실패: %w", err)
	}
	tok := strings.TrimSpace(string(data))
	if tok == "" {
		return "", fmt.Errorf("표준 입력에서 유효한 토큰을 받지 못했습니다")
	}
	return tok, nil
}

func addConnectedFolder(cfg *config.Config, rawPath string) (string, bool, error) {
	expanded := expandHomePath(strings.TrimSpace(rawPath))
	if expanded == "" {
		return "", false, fmt.Errorf("경로가 비어 있습니다")
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", false, fmt.Errorf("잘못된 경로: %w", err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", false, fmt.Errorf("경로를 확인할 수 없습니다: %w", err)
	}
	if !st.IsDir() {
		return "", false, fmt.Errorf("디렉터리가 아닙니다: %s", abs)
	}
	for _, existing := range cfg.ConnectedFolders {
		if existing == abs {
			return abs, false, nil
		}
	}
	cfg.ConnectedFolders = append(cfg.ConnectedFolders, abs)
	return abs, true, nil
}

func removeConnectedFolder(cfg *config.Config, rawPath string) (string, bool) {
	expanded := expandHomePath(strings.TrimSpace(rawPath))
	abs, _ := filepath.Abs(expanded)
	var next []string
	removed := false
	for _, existing := range cfg.ConnectedFolders {
		if existing == abs || existing == rawPath || existing == expanded {
			removed = true
			continue
		}
		next = append(next, existing)
	}
	if removed {
		cfg.ConnectedFolders = next
	}
	return abs, removed
}

func handleFolders(cfg *config.Config, args []string) {
	if len(args) == 0 || args[0] == "list" {
		for _, f := range cfg.ConnectedFolders {
			fmt.Println(f)
		}
		return
	}
	switch args[0] {
	case "add":
		if len(args) < 2 {
			fatalf("사용법: gemini-remote folders add <경로>")
		}
		abs, added, err := addConnectedFolder(cfg, args[1])
		if err != nil {
			fatalf("%v", err)
		}
		if !added {
			fmt.Println("이미 등록된 폴더입니다:", abs)
			return
		}
		if err := cfg.Save(); err != nil {
			fatalf("설정 저장 실패: %v", err)
		}
		fmt.Println("연결 폴더 추가 완료:", abs)
	case "remove":
		if len(args) < 2 {
			fatalf("사용법: gemini-remote folders remove <경로>")
		}
		abs, removed := removeConnectedFolder(cfg, args[1])
		if !removed {
			fmt.Println("등록되지 않은 폴더입니다:", abs)
			return
		}
		if err := cfg.Save(); err != nil {
			fatalf("설정 저장 실패: %v", err)
		}
		fmt.Println("연결 폴더 제거 완료:", abs)
	default:
		fatalf("알 수 없는 folders 하위 명령: %s", args[0])
	}
}

func handleService(args []string) {
	if len(args) == 0 {
		fatalf("사용법: gemini-remote service [install|uninstall|status]")
	}
	switch args[0] {
	case "install":
		p, err := daemon.InstallSystemdUserService()
		if err != nil {
			fatalf("서비스 설치 실패: %v", err)
		}
		fmt.Println("systemd 사용자 서비스 설치 및 시작 완료:", p)
	case "uninstall":
		if err := daemon.UninstallSystemdUserService(); err != nil {
			fatalf("서비스 제거 실패: %v", err)
		}
		fmt.Println("systemd 사용자 서비스 제거 완료")
	case "status":
		out, _ := daemon.StatusSystemdUserService()
		fmt.Println(out)
	default:
		fatalf("사용법: gemini-remote service [install|uninstall|status]")
	}
}

func handleTestTool(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	if len(args) < 1 {
		fatalf("사용법: gemini-remote test-tool <tool_name> ['{\"arg\":\"val\"}']")
	}
	toolName := args[0]
	toolArgs := make(map[string]any)
	if len(args) >= 2 {
		if err := json.Unmarshal([]byte(args[1]), &toolArgs); err != nil {
			fatalf("JSON 인자 파싱 실패: %v", err)
		}
	}
	mcpReg := mcp.NewRegistry(cfg)
	defer mcpReg.Close()
	exec := tools.NewExecutor(cfg, authMgr, scotty.NewUploader(), mcpReg)
	defer exec.Close()
	res := exec.ExecuteCall(ctx, tools.CallRequest{
		ID:   "local-test-1",
		Name: toolName,
		Args: toolArgs,
	}, false)
	enc, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(enc))
}

func handleChats(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	limit := int32(20)
	for i := 0; i < len(args); i++ {
		if (args[i] == "--limit" || args[i] == "-n") && i+1 < len(args) {
			if n, err := strconv.Atoi(args[i+1]); err == nil && n > 0 {
				limit = int32(n)
			}
			i++
		}
	}
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	res, err := robinCli.ListConversations(ctx, limit, "")
	if err != nil {
		fatalf("대화 목록 조회 실패: %v", err)
	}
	if len(res.Conversations) == 0 {
		fmt.Println("대화가 없습니다.")
		return
	}
	for i, c := range res.Conversations {
		pin := ""
		if c.Pinned {
			pin = " [고정]"
		}
		ts := ""
		if c.TimestampUnix > 0 {
			ts = time.Unix(c.TimestampUnix, 0).Format("2006-01-02 15:04")
		}
		fmt.Printf("[%2d] %s  %-16s  %s%s\n", i+1, c.ConversationID, ts, c.Title, pin)
	}
}

func handleHistory(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	if len(args) < 1 {
		fatalf("사용법: gemini-remote history <conversation_id> [--limit N]")
	}
	convID := args[0]
	limit := int32(20)
	for i := 1; i < len(args); i++ {
		if (args[i] == "--limit" || args[i] == "-n") && i+1 < len(args) {
			if n, err := strconv.Atoi(args[i+1]); err == nil && n > 0 {
				limit = int32(n)
			}
			i++
		}
	}
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	res, err := robinCli.ListConversationTurns(ctx, convID, limit, "")
	if err != nil {
		fatalf("대화 이력 조회 실패: %v", err)
	}
	// 서버가 최신순으로 반환하는 경우를 고려해 오래된 순으로 보기 좋게 정렬 출력
	turns := res.Turns
	if len(turns) > 1 && turns[0].TimestampUnix > turns[len(turns)-1].TimestampUnix {
		for l, r := 0, len(turns)-1; l < r; l, r = l+1, r-1 {
			turns[l], turns[r] = turns[r], turns[l]
		}
	}
	for i, t := range turns {
		fmt.Printf("--- 턴 %d (req=%s, resp=%s, model=%s) ---\n", i+1, t.RequestID, t.ResponseID, t.ModelAttribution)
		fmt.Printf("나: %s\n\n", t.UserText)
		if t.Thoughts != "" {
			fmt.Printf("[사고 과정]\n%s\n\n", t.Thoughts)
		}
		fmt.Printf("Gemini: %s\n\n", t.ModelText)
	}
}

func handleAsk(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	var convID string
	var temp bool
	var showThoughts bool
	var promptParts []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--conv", "-c":
			if i+1 < len(args) {
				convID = args[i+1]
				i++
			}
		case "--temp":
			temp = true
		case "--thoughts":
			showThoughts = true
		default:
			promptParts = append(promptParts, args[i])
		}
	}
	prompt := strings.TrimSpace(strings.Join(promptParts, " "))
	if prompt == "" {
		fatalf("사용법: gemini-remote ask [--conv <id>] [--temp] [--thoughts] <질문>")
	}

	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	params := proto.ChatQueryParams{
		Text:           prompt,
		ConversationID: convID,
		Temporary:      temp,
	}
	if convID != "" {
		if turns, err := robinCli.ListConversationTurns(ctx, convID, 1, ""); err == nil && len(turns.Turns) > 0 {
			last := turns.Turns[0]
			params.ParentRequestID = last.RequestID
			params.ParentResponseID = last.ResponseID
		}
	}

	printedThoughts := false
	printedAnswer := false
	final, err := robinCli.StreamQuery(ctx, params, func(ch proto.ChatStreamChunk) error {
		if showThoughts && ch.ThoughtsDelta != "" {
			if !printedThoughts {
				fmt.Fprint(os.Stderr, "[사고 과정] ")
				printedThoughts = true
			}
			fmt.Fprint(os.Stderr, ch.ThoughtsDelta)
		}
		if ch.Delta != "" {
			if printedThoughts && !printedAnswer {
				fmt.Fprintln(os.Stderr)
			}
			printedAnswer = true
			fmt.Print(ch.Delta)
		}
		return nil
	})
	if err != nil {
		fatalf("질문 스트리밍 실패: %v", err)
	}
	fmt.Println()
	if final != nil && final.ConversationID != "" {
		fmt.Fprintf(os.Stderr, "(conversation_id=%s, model=%s)\n", final.ConversationID, final.ModelAttribution)
	}
}

func handleChatREPL(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	var convID string
	var temp bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--conv", "-c":
			if i+1 < len(args) {
				convID = args[i+1]
				i++
			}
		case "--temp":
			temp = true
		}
	}

	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	var parentReqID, parentRespID string
	if convID != "" {
		if turns, err := robinCli.ListConversationTurns(ctx, convID, 1, ""); err == nil && len(turns.Turns) > 0 {
			parentReqID = turns.Turns[0].RequestID
			parentRespID = turns.Turns[0].ResponseID
			fmt.Printf("기존 대화 이어쓰기: %s\n", convID)
		}
	}
	fmt.Println("Gemini 멀티턴 채팅을 시작합니다. 종료하려면 /exit 또는 Ctrl+D를 입력하세요.")

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for {
		fmt.Print("\n나> ")
		if !sc.Scan() {
			fmt.Println()
			return
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if line == "/exit" || line == "/quit" {
			return
		}
		if line == "/new" {
			convID, parentReqID, parentRespID = "", "", ""
			fmt.Println("새 대화를 시작합니다.")
			continue
		}

		fmt.Print("Gemini> ")
		final, err := robinCli.StreamQuery(ctx, proto.ChatQueryParams{
			Text:             line,
			ConversationID:   convID,
			ParentRequestID:  parentReqID,
			ParentResponseID: parentRespID,
			Temporary:        temp,
		}, func(ch proto.ChatStreamChunk) error {
			if ch.Delta != "" {
				fmt.Print(ch.Delta)
			}
			return nil
		})
		fmt.Println()
		if err != nil {
			fmt.Fprintf(os.Stderr, "오류: %v\n", err)
			continue
		}
		if final != nil {
			if final.ConversationID != "" {
				convID = final.ConversationID
			}
			if final.RequestID != "" {
				parentReqID = final.RequestID
			}
			if final.ResponseID != "" {
				parentRespID = final.ResponseID
			}
		}
	}
}

func usageText() string {
	toolCount := len(tools.NewExecutor(nil, nil, nil, nil).Declarations())
	return fmt.Sprintf(`gemini-remote - Linux용 Gemini 원격 제어 데몬 및 대화 클라이언트 (macOS Gemini.app 호환)

명령어:
  gemini-remote extract-keys <Gemini.app>   macOS Gemini.app 바이너리에서 OAuth 자격증명 자동 추출
  gemini-remote login [--no-browser]        Google 계정 OAuth 2.0 PKCE 로그인
  gemini-remote import-token [<token>|-]    Refresh/Access Token 등록 (생략 또는 '-' 시 stdin 읽기)
  gemini-remote accept-tos [--yes]          업데이트된 Gemini 서비스 약관(ToS) 동의
  gemini-remote register                    현재 리눅스 머신 및 %d개 로컬 도구를 Robin 서버에 등록
  gemini-remote unregister                  기기 등록 해제
  gemini-remote devices                     계정에 등록된 원격 데스크톱 기기 목록 조회
  gemini-remote serve                       원격 제어 및 로컬 IPC 소켓 데몬 실행
  gemini-remote chats [--limit N]           최근 Gemini 대화 목록 조회
  gemini-remote history <conv_id>           특정 대화방의 질문/응답 히스토리 조회
  gemini-remote branch <conv_id> [req_id] [resp_id]  대화방의 특정 턴(기본 마지막 턴)에서 새 대화 분기
  gemini-remote skills [--json] [--enable id|--disable id]  서버 스킬 목록 조회 및 활성/비활성 전환
  gemini-remote quota [--json]              실시간 모델/사용량 쿼터 조회 (GetUsageInfo + CheckGeminiQuota)
  gemini-remote imports [list|delete <id>] [--json]  외부 AI 대화 가져오기 이력 조회 및 삭제
  gemini-remote ask [--conv id] [--temp] [--thoughts] <질문>   실시간 스트리밍 단발 질문
  gemini-remote chat [--conv id] [--temp]   터미널 멀티턴 스트리밍 대화
  gemini-remote folders [list|add|remove]   허용 워크스페이스 폴더 조회/추가/제거
  gemini-remote service [install|uninstall|status]  systemd 사용자 서비스 관리
  gemini-remote test-tool <name> [json]     로컬 도구(%d종) 단독 실행 테스트
  gemini-remote mcp-serve                   stdio JSON-RPC 2.0 MCP 위임 서버 실행
  gemini-remote mcp [show|set|models|usage] MCP 브릿지 기본 설정·모델·쿼터 사용량 조회
  gemini-remote status                      현재 기기 ID, 소켓 경로 및 설정 상태 출력
  gemini-remote doctor [--json]             인증·Robin·Punctual·로컬 소켓 프로토콜 자가 진단`, toolCount, toolCount)
}

func printUsage() {
	fmt.Println(usageText())
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "오류: "+format+"\n", args...)
	os.Exit(1)
}

func handleMCPServe(ctx context.Context, cfg *config.Config, authMgr *auth.Manager) {
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	srv := mcp.NewBridgeServer(robinCli, config.LoadOrInit)
	defer srv.Close()
	srv.SetLiveStatusDir(mcp.DefaultLiveStatusDir())
	if err := srv.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil && ctx.Err() == nil {
		fatalf("MCP 서버 실행 오류: %v", err)
	}
}

func handleMCP(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	if len(args) == 0 {
		handleMCPShow(cfg, nil)
		return
	}
	switch args[0] {
	case "show", "status":
		handleMCPShow(cfg, args[1:])
	case "set":
		handleMCPSet(ctx, cfg, authMgr, args[1:])
	case "models":
		handleMCPModels(ctx, cfg, authMgr, args[1:])
	case "usage", "quota":
		handleMCPUsage(ctx, cfg, authMgr, args[1:])
	case "serve":
		handleMCPServe(ctx, cfg, authMgr)
	case "help", "-h", "--help":
		printMCPUsage()
	default:
		printMCPUsage()
		fatalf("알 수 없는 mcp 하위 명령: %s", args[0])
	}
}

func printMCPUsage() {
	fmt.Println("gemini-remote mcp - MCP 브릿지 설정 및 조회")
	fmt.Println("  gemini-remote mcp-serve")
	fmt.Println("  gemini-remote mcp show [--json]")
	fmt.Println("  gemini-remote mcp set [--model <id|이름|auto>] [--thinking <auto|low|medium|high>] [--device <id|local>] [--agent-task <true|false>] [--temporary <true|false>] [--reset]")
	fmt.Println("  gemini-remote mcp models [--json]")
	fmt.Println("  gemini-remote mcp usage [--json]   (별칭: quota) 5시간/주간 사용량 및 잔여 쿼터 조회")
}

func handleMCPShow(cfg *config.Config, args []string) {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		}
	}
	cfgPath, _ := config.ConfigPath()
	bridge := cfg.GetMCPBridge()

	effectiveModel := firstNonEmpty(bridge.DefaultModel, "auto (계정 기본값)")
	effectiveThinking := firstNonEmpty(bridge.DefaultThinkingLevel, "auto")
	effectiveDevice := firstNonEmpty(bridge.DefaultDeviceID, cfg.DeviceID)

	if asJSON {
		b, _ := json.MarshalIndent(map[string]any{
			"config_path":            cfgPath,
			"remote_enabled":         cfg.IsRemoteEnabled(),
			"default_model":          bridge.DefaultModel,
			"default_thinking_level": effectiveThinking,
			"default_device_id":      bridge.DefaultDeviceID,
			"effective_device_id":    effectiveDevice,
			"default_agent_task":     bridge.EffectiveAgentTask(),
			"default_temporary":      bridge.DefaultTemporary,
		}, "", "  ")
		fmt.Println(string(b))
		return
	}

	deviceLabel := effectiveDevice
	if bridge.DefaultDeviceID == "" {
		deviceLabel = fmt.Sprintf("%s (%s, 로컬 기본값)", cfg.DeviceName, cfg.DeviceID)
	}
	fmt.Printf("MCP 브릿지 설정 (%s)\n", cfgPath)
	fmt.Printf("  기본 모델:      %s\n", effectiveModel)
	fmt.Printf("  사고 수준:      %s\n", effectiveThinking)
	fmt.Printf("  대상 기기:      %s\n", deviceLabel)
	fmt.Printf("  원격 에이전트:  %v\n", bridge.EffectiveAgentTask())
	fmt.Printf("  임시 대화:      %v\n", bridge.DefaultTemporary)
	fmt.Printf("  원격 수신 활성: %v\n", cfg.IsRemoteEnabled())
}

func applyMCPSetArgs(cfg *config.Config, args []string) (bool, string, error) {
	if len(args) == 0 {
		return false, "", fmt.Errorf("변경할 옵션을 지정하세요")
	}
	bridge := cfg.GetMCPBridge()
	changed := false
	setModel := ""

	for i := 0; i < len(args); i++ {
		arg := args[i]
		val := ""
		hasEq := false
		if eq := strings.IndexByte(arg, '='); eq > 0 {
			val = arg[eq+1:]
			arg = arg[:eq]
			hasEq = true
		}
		needVal := func(name string) (string, error) {
			if hasEq {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s 옵션에 값이 필요합니다", name)
			}
			i++
			return args[i], nil
		}

		switch arg {
		case "--reset":
			bridge = config.MCPBridgeConfig{}
			setModel = ""
			changed = true
		case "--model", "-m":
			v, err := needVal(arg)
			if err != nil {
				return false, "", err
			}
			v = strings.TrimSpace(v)
			if v == "" || strings.EqualFold(v, "auto") || strings.EqualFold(v, "none") {
				bridge.DefaultModel = ""
				setModel = ""
			} else {
				bridge.DefaultModel = v
				setModel = v
			}
			changed = true
		case "--thinking", "-t":
			v, err := needVal(arg)
			if err != nil {
				return false, "", err
			}
			canon, _, err := config.NormalizeThinkingLevel(v)
			if err != nil {
				return false, "", err
			}
			if canon == "auto" {
				bridge.DefaultThinkingLevel = ""
			} else {
				bridge.DefaultThinkingLevel = canon
			}
			changed = true
		case "--device", "-d":
			v, err := needVal(arg)
			if err != nil {
				return false, "", err
			}
			v = strings.TrimSpace(v)
			if v == "" || strings.EqualFold(v, "local") || strings.EqualFold(v, "auto") {
				bridge.DefaultDeviceID = ""
			} else {
				bridge.DefaultDeviceID = v
			}
			changed = true
		case "--agent-task":
			v, err := needVal(arg)
			if err != nil {
				return false, "", err
			}
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return false, "", fmt.Errorf("--agent-task는 true 또는 false여야 합니다: %q", v)
			}
			bridge.DefaultAgentTask = &b
			changed = true
		case "--temporary":
			v, err := needVal(arg)
			if err != nil {
				return false, "", err
			}
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return false, "", fmt.Errorf("--temporary는 true 또는 false여야 합니다: %q", v)
			}
			bridge.DefaultTemporary = b
			changed = true
		default:
			return false, "", fmt.Errorf("알 수 없는 옵션: %s", arg)
		}
	}

	cfg.SetMCPBridge(bridge)
	return changed, setModel, nil
}

func handleMCPSet(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	changed, setModel, err := applyMCPSetArgs(cfg, args)
	if err != nil {
		fatalf("%v", err)
	}
	if !changed {
		return
	}
	if setModel != "" {
		robinCli := robin.NewClient(cfg, authMgr, nil, nil)
		if st, merr := robinCli.GetUserStatus(ctx); merr == nil && st != nil && len(st.Models) > 0 {
			if matched, ok := mcp.ResolveModel(st.Models, setModel); ok {
				b := cfg.GetMCPBridge()
				b.DefaultModel = matched.ID
				cfg.SetMCPBridge(b)
				fmt.Printf("모델 확인됨: %s (%s)\n", matched.ID, firstNonEmpty(matched.TitleForPicker, matched.Title))
			} else {
				fmt.Fprintf(os.Stderr, "경고: 현재 계정 모델 목록에서 %q를 찾지 못했습니다. 입력값 그대로 저장합니다.\n", setModel)
			}
		}
	}
	if err := cfg.Save(); err != nil {
		fatalf("설정 저장 실패: %v", err)
	}
	fmt.Println("MCP 브릿지 설정을 저장했습니다.")
	handleMCPShow(cfg, nil)
}

func handleMCPModels(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		}
	}
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	status, err := robinCli.GetUserStatus(ctx)
	if err != nil {
		fatalf("모델 목록 조회 실패: %v", err)
	}
	bridge := cfg.GetMCPBridge()
	if asJSON {
		b, _ := json.MarshalIndent(map[string]any{
			"tier":          status.Tier,
			"default_model": bridge.DefaultModel,
			"models":        status.Models,
		}, "", "  ")
		fmt.Println(string(b))
		return
	}
	fmt.Printf("사용 가능한 Gemini 모델 (티어: %s)\n", firstNonEmpty(status.Tier, "unknown"))
	for _, m := range status.Models {
		mark := " "
		if bridge.DefaultModel != "" && strings.EqualFold(bridge.DefaultModel, m.ID) {
			mark = "*"
		}
		title := firstNonEmpty(m.TitleForPicker, m.Title, m.ModeName)
		thinking := "no"
		if m.SupportsThinking {
			thinking = "yes"
		}
		fmt.Printf(" %s %-28s  cat=%-2d  thinking=%-3s  %s\n", mark, m.ID, m.ModeCategory, thinking, title)
	}
}

func handleMCPUsage(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		}
	}
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	info, err := robinCli.GetUsageInfo(ctx)
	if err != nil {
		fatalf("사용량 한도 조회 실패: %v", err)
	}
	sum := mcp.SummarizeUsage(info, time.Now())
	if asJSON {
		b, _ := json.MarshalIndent(sum, "", "  ")
		fmt.Println(string(b))
		return
	}
	fmt.Println(mcp.FormatUsageText(sum))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func handleBranch(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
		fatalf("사용법: gemini-remote branch <conversation_id> [request_id] [response_id]")
	}
	convID := strings.TrimSpace(args[0])
	reqID := ""
	respID := ""
	if len(args) >= 2 {
		reqID = strings.TrimSpace(args[1])
	}
	if len(args) >= 3 {
		respID = strings.TrimSpace(args[2])
	}
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	if reqID == "" || respID == "" {
		turns, err := robinCli.ListConversationTurns(ctx, convID, 1, "")
		if err != nil {
			fatalf("대화 턴 조회 실패: %v", err)
		}
		if len(turns.Turns) == 0 {
			fatalf("대화방 %s에 분기할 턴이 없습니다", convID)
		}
		if reqID == "" {
			reqID = turns.Turns[0].RequestID
		}
		if respID == "" {
			respID = turns.Turns[0].ResponseID
		}
	}
	branched, err := robinCli.BranchConversation(ctx, convID, reqID, respID)
	if err != nil {
		fatalf("대화 분기 실패: %v", err)
	}
	fmt.Printf("대화 분기 완료:\n  conversation_id: %s\n  title:           %s\n",
		branched.ConversationID, firstNonEmpty(branched.Title, "(제목 없음)"))
}

func handleSkills(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	asJSON := false
	includeContent := false
	enableID := ""
	disableID := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--include-content":
			includeContent = true
		case "--enable":
			if i+1 >= len(args) {
				fatalf("--enable 뒤에 skill_id가 필요합니다")
			}
			i++
			enableID = strings.TrimSpace(args[i])
		case "--disable":
			if i+1 >= len(args) {
				fatalf("--disable 뒤에 skill_id가 필요합니다")
			}
			i++
			disableID = strings.TrimSpace(args[i])
		default:
			fatalf("알 수 없는 옵션: %s", args[i])
		}
	}
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	if enableID != "" || disableID != "" {
		id := enableID
		enabled := true
		if disableID != "" {
			id = disableID
			enabled = false
		}
		updated, err := robinCli.SetSkillEnabled(ctx, id, enabled)
		if err != nil {
			fatalf("스킬 상태 변경 실패: %v", err)
		}
		if asJSON {
			b, _ := json.MarshalIndent(updated, "", "  ")
			fmt.Println(string(b))
			return
		}
		fmt.Printf("스킬 상태 변경 완료: %s (%s) enabled=%v\n",
			firstNonEmpty(updated.DisplayName, updated.SkillID), updated.SkillID, updated.Enabled)
		return
	}
	res, err := robinCli.ListSkills(ctx, includeContent, 50, "")
	if err != nil {
		fatalf("스킬 목록 조회 실패: %v", err)
	}
	if asJSON {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return
	}
	if len(res.Skills) == 0 {
		fmt.Println("서버에 등록된 스킬이 없습니다.")
		return
	}
	for i, sk := range res.Skills {
		state := "off"
		if sk.Enabled {
			state = "on "
		}
		fmt.Printf("[%2d] [%s] %-24s  %s\n", i+1, state, sk.SkillID, firstNonEmpty(sk.DisplayName, "(이름 없음)"))
		if sk.Description != "" {
			fmt.Printf("     %s\n", sk.Description)
		}
	}
}

func handleQuota(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		}
	}
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	usageInfo, usageErr := robinCli.GetUsageInfo(ctx)
	quotaRes, quotaErr := robinCli.CheckGeminiQuota(ctx, nil)
	if usageErr != nil && quotaErr != nil {
		fatalf("쿼터 조회 실패 (GetUsageInfo: %v / CheckGeminiQuota: %v)", usageErr, quotaErr)
	}
	if asJSON {
		out := map[string]any{}
		if usageInfo != nil {
			out["usage"] = mcp.SummarizeUsage(usageInfo, time.Now())
		}
		if quotaRes != nil {
			out["gemini_quota"] = quotaRes
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return
	}
	if usageInfo != nil {
		fmt.Println(mcp.FormatUsageText(mcp.SummarizeUsage(usageInfo, time.Now())))
	}
	if quotaRes != nil {
		if quotaRes.BestBardModeForNextTurn != "" {
			fmt.Printf("\n다음 턴 권장 모드: %s\n", quotaRes.BestBardModeForNextTurn)
		}
		for i, q := range quotaRes.Quotas {
			fmt.Printf("  [Quota %d] mode=%d action=%d remaining=%d%% (%.1f/%.1f)",
				i+1, q.Context.Mode, q.Context.Action, q.Percentage, q.AvailableQuota, q.MaxQuota)
			if q.NextRefillAtUnix > 0 {
				fmt.Printf(" refill=%s", time.Unix(q.NextRefillAtUnix, 0).Local().Format("2006-01-02 15:04"))
			}
			fmt.Println()
			if q.BannerText != "" {
				fmt.Printf("    안내: %s\n", q.BannerText)
			}
		}
	}
}

func handleImports(ctx context.Context, cfg *config.Config, authMgr *auth.Manager, args []string) {
	sub := "list"
	asJSON := false
	targetID := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		args = args[1:]
	}
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		} else if targetID == "" {
			targetID = strings.TrimSpace(a)
		}
	}
	robinCli := robin.NewClient(cfg, authMgr, nil, nil)
	switch sub {
	case "list":
		entries, err := robinCli.ListImports(ctx)
		if err != nil {
			fatalf("가져오기 목록 조회 실패: %v", err)
		}
		if asJSON {
			b, _ := json.MarshalIndent(map[string]any{"entries": entries}, "", "  ")
			fmt.Println(string(b))
			return
		}
		if len(entries) == 0 {
			fmt.Println("가져온 외부 AI 대화 이력이 없습니다.")
			return
		}
		for i, e := range entries {
			ts := "-"
			if e.ImportTimestampUnix > 0 {
				ts = time.Unix(e.ImportTimestampUnix, 0).Local().Format("2006-01-02 15:04")
			}
			fmt.Printf("[%2d] %-24s  status=%-11s  chats=%d  at=%s\n",
				i+1, e.ID, e.StatusLabel, e.ConversationCount, ts)
		}
	case "delete":
		if targetID == "" {
			fatalf("사용법: gemini-remote imports delete <import_id>")
		}
		if err := robinCli.DeleteImport(ctx, targetID); err != nil {
			fatalf("가져오기 기록 삭제 실패: %v", err)
		}
		fmt.Printf("가져오기 기록 삭제 완료: %s\n", targetID)
	default:
		fatalf("사용법: gemini-remote imports [list|delete <import_id>] [--json]")
	}
}
