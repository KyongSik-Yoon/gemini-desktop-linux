package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/chrome"
	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/cua"
	"github.com/sam/gemini-remote-linux/internal/mcp"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/scotty"
)

// CallRequest는 RobinOp.ClientFunctionCallArgs.FunctionCall 하나에 대응한다.
type CallRequest struct {
	ID   string
	Name string
	Args map[string]any
	// SessionID는 호출한 대화다. 컴퓨터 사용 허락을 대화별로 나누는 데 쓴다.
	SessionID string
}

// CallResponse는 ClientFunctionCallResult.FunctionResponse 하나에 대응한다.
type CallResponse struct {
	ID          string
	Name        string
	Response    map[string]any
	Attachments []scotty.BlobAttachment
	UIState     string
}

const (
	maxBgOutputBytes   = 256 * 1024
	maxRunningProcs    = 16
	maxTrackedProcs    = 64
	procRetainTTL      = 10 * time.Minute
	maxReadFileBytes   = 10 * 1024 * 1024 // 10MB (read_file, view_file, replace, grep)
	maxUploadFileBytes = 50 * 1024 * 1024 // 50MB (upload_to_drive)
	maxDriveBodyBytes  = 50 * 1024 * 1024 // 50MB (download_from_drive, export_from_drive)
)

// cappedBuffer는 자식 프로세스 stdout/stderr 쓰기와 동시 읽기를 보호하고 최대 바이트를 제한한다.
type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	maxBytes  int
	truncated bool
}

func newCappedBuffer(maxBytes int) *cappedBuffer {
	return &cappedBuffer{maxBytes: maxBytes}
}

func (cb *cappedBuffer) Write(p []byte) (int, error) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.maxBytes <= 0 {
		return cb.buf.Write(p)
	}
	rem := cb.maxBytes - cb.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = cb.buf.Write(p)
		} else {
			_, _ = cb.buf.Write(p[:rem])
			cb.truncated = true
		}
	} else if len(p) > 0 {
		cb.truncated = true
	}
	return len(p), nil
}

func (cb *cappedBuffer) String() string {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	s := cb.buf.String()
	if cb.truncated {
		return s + "\n...[output capped]"
	}
	return s
}

type bgProcess struct {
	mu         sync.Mutex
	id         string
	conv       string // 명령을 시작한 대화
	callID     string // 명령을 시작한 도구 호출
	turnDone   bool   // 명령을 시작한 턴이 끝났다. Executor.procMu로 지킨다.
	cmd        *exec.Cmd
	pidfd      *os.File // 그룹을 가리키는 손잡이. 그룹이 비었거나 커널이 주지 않으면 nil이다.
	stdin      io.WriteCloser
	stdout     *cappedBuffer
	stderr     *cappedBuffer
	done       chan struct{}
	exitCode   int
	exited     bool
	finishedAt time.Time
}

// Executor는 macOS Gemini.app의 DesktopToolServiceImpl 전체 도구를 리눅스에서 실행한다.
type Executor struct {
	cfg               *config.Config
	authMgr           *auth.Manager
	uploader          *scotty.Uploader
	mcpReg            *mcp.Registry
	httpClient        *http.Client
	onFoldersChanged  func()
	computerUse       *computeruse.Guard
	chrome            *chrome.Controller
	stops             stopGate
	localAgentRunner  LocalAgentRunner
	localAgentTimeout time.Duration

	delegatedMu       sync.Mutex
	delegatedSessions map[string]struct{}
	delegatedOrder    []string
	delegatedChecker  func(string) bool

	procMu        sync.Mutex
	procs         map[string]*bgProcess
	startingProcs int
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = cmd.Process.Kill()
}

const (
	sysPidfdSendSignal      = 424 // 모든 아키텍처에서 같다
	pidfdSignalProcessGroup = 1 << 2
)

// signalGroup은 명령의 프로세스 그룹에 신호를 보낸다. 0이면 남은 프로세스가 있는지만 본다. p.mu를 쥐고 부른다.
// 그룹이 빈 뒤에 다른 프로세스가 같은 번호를 받을 수 있어 번호로는 보내지 않는다. pidfd는 처음 띄운 그 그룹만
// 가리키고, 확인과 신호가 커널 안에서 한 번에 일어난다. 리눅스 6.9보다 낮으면 EINVAL이다.
func (p *bgProcess) signalGroup(sig syscall.Signal) error {
	if p.pidfd == nil {
		return syscall.ESRCH
	}
	_, _, errno := syscall.Syscall6(sysPidfdSendSignal, p.pidfd.Fd(), uintptr(sig), 0, pidfdSignalProcessGroup, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// kill은 명령을 프로세스 그룹째 끝낸다. bash가 먼저 끝나고 자식만 남았어도 끝낸다.
// setsid나 systemd로 떨어져 나간 것은 사용자가 쓰는 편집기 같은 앱일 수 있어 건드리지 않는다.
func (p *bgProcess) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.signalGroup(syscall.SIGKILL)
	if !p.exited && (p.pidfd == nil || errors.Is(err, syscall.EINVAL)) {
		killProcessGroup(p.cmd)
	}
}

// alive는 bash나 그 그룹에 남은 자식이 아직 도는지 본다.
func (p *bgProcess) alive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.exited || p.signalGroup(0) == nil
}

// prunable은 목록에서 지워도 되는지 본다. 자식이 남았고 턴이 아직 안 끝났으면 중지가 찾을 수 있게 둔다.
func (p *bgProcess) prunable() bool { return p.turnDone || !p.alive() }

// Close는 실행 중인 모든 백그라운드 프로세스 그룹을 종료하고 정리한다.
func (e *Executor) Close() {
	e.procMu.Lock()
	procs := make([]*bgProcess, 0, len(e.procs))
	for _, p := range e.procs {
		procs = append(procs, p)
	}
	e.procs = make(map[string]*bgProcess)
	e.procMu.Unlock()

	for _, p := range procs {
		p.mu.Lock()
		if !p.exited {
			killProcessGroup(p.cmd)
		}
		if p.stdin != nil {
			_ = p.stdin.Close()
			p.stdin = nil
		}
		p.mu.Unlock()
	}
}

func (e *Executor) runningProcsLocked() int {
	n := 0
	for _, p := range e.procs {
		p.mu.Lock()
		running := !p.exited
		p.mu.Unlock()
		if running {
			n++
		}
	}
	return n
}

func NewExecutor(cfg *config.Config, authMgr *auth.Manager, uploader *scotty.Uploader, mcpReg *mcp.Registry) *Executor {
	return &Executor{
		cfg:        cfg,
		authMgr:    authMgr,
		uploader:   uploader,
		mcpReg:     mcpReg,
		httpClient: &http.Client{Timeout: 60 * time.Second},
		procs:      make(map[string]*bgProcess),

		computerUse: computeruse.NewGuard(cfg, NotifyDesktop),
	}
}

// ComputerUse는 화면 조작 도구를 지키는 문지기다.
func (e *Executor) ComputerUse() *computeruse.Guard {
	return e.computerUse
}

// NotifyDesktop은 앱 창이 가려져 있어도 사용자가 알 수 있게 데스크톱 알림을 띄운다.
func NotifyDesktop(title, body string) {
	if os.Getenv("GEMINI_DISABLE_NOTIFICATIONS") == "1" {
		return
	}
	bin, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, bin, "--app-name=Gemini", title, body).Run()
	}()
}

func (e *Executor) getHTTPClient() *http.Client {
	if e.httpClient != nil {
		return e.httpClient
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (e *Executor) pruneExitedProcsLocked() {
	now := time.Now()
	for id, p := range e.procs {
		p.mu.Lock()
		exited := p.exited
		fin := p.finishedAt
		p.mu.Unlock()
		if exited && !fin.IsZero() && now.Sub(fin) > procRetainTTL && p.prunable() {
			delete(e.procs, id)
		}
	}
	for len(e.procs) >= maxTrackedProcs {
		var oldestID string
		var oldestTime time.Time
		for id, p := range e.procs {
			p.mu.Lock()
			exited := p.exited
			fin := p.finishedAt
			p.mu.Unlock()
			if exited && (oldestID == "" || fin.Before(oldestTime)) && p.prunable() {
				oldestID = id
				oldestTime = fin
			}
		}
		if oldestID == "" {
			break
		}
		delete(e.procs, oldestID)
	}
}

func (e *Executor) SetOnFoldersChanged(fn func()) {
	e.onFoldersChanged = fn
}

// Declarations는 RegisterDeviceRequest.desktop_device_info.tool_declarations에 등록할 코어 도구 스키마를 반환한다.
func (e *Executor) Declarations() []proto.FunctionDecl {
	return []proto.FunctionDecl{
		{
			Name:        "run_command",
			Description: "Run any bash or shell command on the desktop machine, including system monitoring (top, free, ps, df, lscpu, /proc) and file/git/build/test commands. For commands expected to finish (builds, tests, linters), prefer a generous timeout_ms (default 60000, up to 300000) to avoid repeated command_status polling turns.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"command"},
				Properties: map[string]*proto.SchemaDef{
					"command":           {Type: proto.TypeString, Description: "Shell command to execute"},
					"CommandLine":       {Type: proto.TypeString, Description: "Shell command to execute"},
					"working_directory": {Type: proto.TypeString, Description: "Working directory path"},
					"timeout_ms":        {Type: proto.TypeInteger, Description: "Timeout in milliseconds before backgrounding (default 60000, max 300000)"},
				},
			},
		},
		{
			Name:        "command_status",
			Description: "Check the status and output of a background command.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"command_id"},
				Properties: map[string]*proto.SchemaDef{
					"command_id":   {Type: proto.TypeString, Description: "Command ID returned by run_command"},
					"wait_seconds": {Type: proto.TypeInteger, Description: "Seconds to wait before returning"},
				},
			},
		},
		{
			Name:        "send_command_input",
			Description: "Send stdin input or terminate a running background command.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"command_id"},
				Properties: map[string]*proto.SchemaDef{
					"command_id": {Type: proto.TypeString, Description: "Command ID"},
					"input":      {Type: proto.TypeString, Description: "Input text to write to stdin"},
					"terminate":  {Type: proto.TypeBoolean, Description: "Whether to terminate the command"},
					"wait_ms":    {Type: proto.TypeInteger, Description: "Milliseconds to wait after action"},
				},
			},
		},
		{
			Name:        "run_python",
			Description: "Execute Python 3 code locally.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"code"},
				Properties: map[string]*proto.SchemaDef{
					"code":              {Type: proto.TypeString, Description: "Python source code to execute"},
					"working_directory": {Type: proto.TypeString, Description: "Optional working directory"},
				},
			},
		},
		{
			Name:        "read_file",
			Description: "Read text contents of a local file.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"path"},
				Properties: map[string]*proto.SchemaDef{
					"path":       {Type: proto.TypeString, Description: "Absolute path to the file"},
					"start_line": {Type: proto.TypeInteger, Description: "1-based start line"},
					"end_line":   {Type: proto.TypeInteger, Description: "1-based end line"},
					"limit":      {Type: proto.TypeInteger, Description: "Max lines to read"},
				},
			},
		},
		{
			Name:        "view_file",
			Description: "Inspect a local file (if text, returns its content like read_file; if image/PDF/binary, attaches it for your multimodal inspection without uploading to Google Drive).",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"path"},
				Properties: map[string]*proto.SchemaDef{
					"path":       {Type: proto.TypeString, Description: "Absolute path to the file"},
					"start_line": {Type: proto.TypeInteger, Description: "1-based start line (for text files)"},
					"end_line":   {Type: proto.TypeInteger, Description: "1-based end line (for text files)"},
					"limit":      {Type: proto.TypeInteger, Description: "Max lines to read (for text files)"},
				},
			},
		},
		{
			Name:        "write_file",
			Description: "Write or overwrite a file on the local filesystem.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"path", "content"},
				Properties: map[string]*proto.SchemaDef{
					"path":    {Type: proto.TypeString, Description: "Absolute path to the file"},
					"content": {Type: proto.TypeString, Description: "Full text content to write"},
				},
			},
		},
		{
			Name:        "replace_file_content",
			Description: "Replace an exact substring in a file.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"path", "old_str", "new_str"},
				Properties: map[string]*proto.SchemaDef{
					"path":    {Type: proto.TypeString, Description: "Absolute path to the file"},
					"old_str": {Type: proto.TypeString, Description: "Existing text to replace"},
					"new_str": {Type: proto.TypeString, Description: "Replacement text"},
				},
			},
		},
		{
			Name:        "multi_replace_file_content",
			Description: "Apply multiple substring replacements to a file.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"path", "replacement_chunks"},
				Properties: map[string]*proto.SchemaDef{
					"path": {Type: proto.TypeString, Description: "Absolute path to the file"},
					"replacement_chunks": {
						Type: proto.TypeArray,
						Items: &proto.SchemaDef{
							Type:     proto.TypeObject,
							Required: []string{"old_str", "new_str"},
							Properties: map[string]*proto.SchemaDef{
								"old_str": {Type: proto.TypeString},
								"new_str": {Type: proto.TypeString},
							},
						},
					},
				},
			},
		},
		{
			Name:        "list_directory",
			Description: "List files and subdirectories in a directory.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"path"},
				Properties: map[string]*proto.SchemaDef{
					"path":          {Type: proto.TypeString, Description: "Directory path"},
					"DirectoryPath": {Type: proto.TypeString, Description: "Directory path"},
					"recursive":     {Type: proto.TypeBoolean, Description: "List recursively"},
					"max_depth":     {Type: proto.TypeInteger, Description: "Maximum recursion depth"},
				},
			},
		},
		{
			Name:        "list_dir",
			Description: "List files and subdirectories in a directory.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"DirectoryPath"},
				Properties: map[string]*proto.SchemaDef{
					"DirectoryPath": {Type: proto.TypeString, Description: "Absolute path to directory"},
					"path":          {Type: proto.TypeString, Description: "Directory path"},
				},
			},
		},
		{
			Name:        "find_by_name",
			Description: "Find files or directories matching a name pattern.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"pattern", "directory"},
				Properties: map[string]*proto.SchemaDef{
					"pattern":   {Type: proto.TypeString, Description: "Substring or glob pattern"},
					"directory": {Type: proto.TypeString, Description: "Base directory to search"},
					"max_depth": {Type: proto.TypeInteger, Description: "Max search depth"},
					"type":      {Type: proto.TypeString, Description: "file, directory, or any"},
				},
			},
		},
		{
			Name:        "grep_search",
			Description: "Search file contents for a text or regex query.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"query", "path"},
				Properties: map[string]*proto.SchemaDef{
					"query":            {Type: proto.TypeString, Description: "Search pattern"},
					"path":             {Type: proto.TypeString, Description: "File or directory path"},
					"is_regex":         {Type: proto.TypeBoolean, Description: "Whether query is a regex"},
					"case_insensitive": {Type: proto.TypeBoolean, Description: "Case-insensitive search (default true)"},
				},
			},
		},
		{
			Name:        "find_folders",
			Description: "Find folders on the computer matching a query.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"query"},
				Properties: map[string]*proto.SchemaDef{
					"query":     {Type: proto.TypeString, Description: "Folder name query"},
					"max_depth": {Type: proto.TypeInteger, Description: "Max search depth"},
				},
			},
		},
		{
			Name:        "connect_folders",
			Description: "Connect local folders so Gemini can access them.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"paths"},
				Properties: map[string]*proto.SchemaDef{
					"paths": {
						Type:  proto.TypeArray,
						Items: &proto.SchemaDef{Type: proto.TypeString},
					},
				},
			},
		},
		{
			Name:        "list_skills",
			Description: "List installed local skills.",
			Parameters:  &proto.SchemaDef{Type: proto.TypeObject},
		},
		{
			Name:        "ReadSkill",
			Description: "Read a skill's SKILL.md instructions by skill name.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"name"},
				Properties: map[string]*proto.SchemaDef{
					"name": {Type: proto.TypeString, Description: "Skill name"},
				},
			},
		},
		{
			Name:        "list_mcp",
			Description: "List configured MCP servers and their tools.",
			Parameters:  &proto.SchemaDef{Type: proto.TypeObject},
		},
		{
			Name:        "execute_mcp",
			Description: "Execute a tool on an MCP server.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"ToolName"},
				Properties: map[string]*proto.SchemaDef{
					"ServerName": {Type: proto.TypeString, Description: "MCP server ID"},
					"ToolName":   {Type: proto.TypeString, Description: "Tool name"},
					"Arguments":  {Type: proto.TypeObject, Description: "Tool arguments"},
				},
			},
		},
		{
			Name:        "ui_control",
			Description: "Execute Python GUI automation script (click, move_to, type_text, press_key, hotkey, scroll, open_app, screenshot, observe_window).",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"code"},
				Properties: map[string]*proto.SchemaDef{
					"code": {Type: proto.TypeString, Description: "Python UI automation code"},
				},
			},
		},
		{
			Name:        "upload_to_drive",
			Description: "Upload a local image, screenshot, PDF, or document to the user's Google Drive ONLY when the user explicitly asks to see, view, or share that file in the chat. NEVER upload source code, config files (e.g. pom.xml, .json, .yaml, .env), or files you are merely reading/inspecting during a task.",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"FilePath"},
				Properties: map[string]*proto.SchemaDef{
					"FilePath":                  {Type: proto.TypeString, Description: "Absolute path to the local file to upload"},
					"path":                      {Type: proto.TypeString, Description: "Absolute path to the local file to upload"},
					"ParentFolderId":            {Type: proto.TypeString, Description: "Optional Google Drive destination folder ID"},
					"FolderId":                  {Type: proto.TypeString, Description: "Optional Google Drive destination folder ID"},
					"FileName":                  {Type: proto.TypeString, Description: "Optional file name in Google Drive"},
					"ConvertToWorkspaceFormat":  {Type: proto.TypeBoolean, Description: "Whether to convert Office/tabular files to native Google Docs/Sheets/Slides format"},
					"IgnoreSharedFolderWarning": {Type: proto.TypeBoolean, Description: "Whether to ignore shared folder warnings"},
				},
			},
		},
		{
			Name:        "download_from_drive",
			Description: "Download a file from Google Drive to the local filesystem (defaults to a temporary directory if DestinationPath is omitted).",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"FileId"},
				Properties: map[string]*proto.SchemaDef{
					"FileId":              {Type: proto.TypeString, Description: "Google Drive file ID"},
					"DestinationPath":     {Type: proto.TypeString, Description: "Optional destination local file path (defaults to temp dir)"},
					"AbsolutePath":        {Type: proto.TypeString, Description: "Optional destination local file path"},
					"IgnoreBackupFailure": {Type: proto.TypeBoolean, Description: "Ignore backup failure"},
				},
			},
		},
		{
			Name:        "export_from_drive",
			Description: "Export a Google Workspace document from Google Drive to a local file (defaults to application/pdf and a temporary directory if omitted).",
			Parameters: &proto.SchemaDef{
				Type:     proto.TypeObject,
				Required: []string{"FileId"},
				Properties: map[string]*proto.SchemaDef{
					"FileId":          {Type: proto.TypeString, Description: "Google Drive file ID"},
					"DestinationPath": {Type: proto.TypeString, Description: "Optional destination local file path (defaults to temp dir)"},
					"AbsolutePath":    {Type: proto.TypeString, Description: "Optional destination local file path"},
					"MimeType":        {Type: proto.TypeString, Description: "Target export MIME type (default application/pdf)"},
				},
			},
		},
	}
}

// ExecuteCall은 단일 함수 호출을 처리하고 CallResponse를 반환한다.
func (e *Executor) ExecuteCall(ctx context.Context, call CallRequest, skipPostScreenshot bool) CallResponse {
	// "client:" 접두사 제거 (DesktopToolServiceImpl 동작과 동일)
	cleanName := strings.TrimPrefix(call.Name, "client:")
	res := CallResponse{
		ID:   call.ID,
		Name: call.Name, // 응답에는 원래 호출된 이름 유지
	}

	var (
		out         map[string]any
		attachments []scotty.BlobAttachment
		uiState     string
	)
	ctx, done, err := e.stops.begin(ctx, call.SessionID)
	if err != nil {
		res.Response = map[string]any{"error": err.Error()}
		return res
	}
	defer done()
	if actions, ok := computerActionsArgs(cleanName, call.Args); ok {
		out, attachments, uiState, err = runComputerActions(ctx, actions, skipPostScreenshot, e.stepFor(call.SessionID), e.awaitFront, nil)
	} else if web, ok := webActionsArgs(cleanName, call.Args); ok {
		out, err = e.runWebActions(ctx, call.SessionID, web)
	} else if localArgs, ok := localAgentArgs(cleanName, call.Args); ok {
		out, err = e.runLocalAgent(ctx, call.SessionID, localArgs)
	} else if cleanName == "ui_control" || cua.IsGranularTool(cleanName) {
		out, attachments, uiState, err = e.runComputerUse(ctx, call.SessionID, cleanName, call.Args, skipPostScreenshot)
	} else {
		out, attachments, uiState, err = e.dispatch(ctx, call.SessionID, call.ID, cleanName, call.Args)
	}
	if cause := context.Cause(ctx); errors.Is(cause, computeruse.ErrStopped) {
		err = cause
	}
	if err != nil {
		res.Response = map[string]any{"error": err.Error()}
		return res
	}
	res.Response = out
	res.Attachments = attachments
	res.UIState = uiState
	return res
}

func (e *Executor) dispatch(ctx context.Context, conv, callID, name string, args map[string]any) (map[string]any, []scotty.BlobAttachment, string, error) {
	switch name {
	case "run_command":
		r, err := e.toolRunCommand(ctx, conv, callID, args)
		return r, nil, "", err
	case "command_status":
		r, err := e.toolCommandStatus(ctx, args)
		return r, nil, "", err
	case "send_command_input":
		r, err := e.toolSendCommandInput(ctx, args)
		return r, nil, "", err
	case "run_python":
		r, err := e.toolRunPython(ctx, args)
		return r, nil, "", err
	case "read_file", "view_file_outline", "view_code_item":
		r, err := e.toolReadFile(args)
		return r, nil, "", err
	case "view_file":
		return e.toolViewFile(ctx, args)
	case "write_to_file":
		r, err := e.toolWriteToFile(args)
		return r, nil, "", err
	case "write_file", "create_file":
		r, err := e.toolWriteFile(args)
		return r, nil, "", err
	case "replace_file_content":
		r, err := e.toolReplaceFileContent(args)
		return r, nil, "", err
	case "multi_replace_file_content":
		r, err := e.toolMultiReplaceFileContent(args)
		return r, nil, "", err
	case "list_directory", "list_dir":
		r, err := e.toolListDirectory(args)
		return r, nil, "", err
	case "find_by_name":
		r, err := e.toolFindByName(args)
		return r, nil, "", err
	case "grep_search":
		r, err := e.toolGrepSearch(ctx, args)
		return r, nil, "", err
	case "find_folders":
		r, err := e.toolFindFolders(args)
		return r, nil, "", err
	case "connect_folders":
		r, err := e.toolConnectFolders(args)
		return r, nil, "", err
	case "list_skills":
		r, err := e.toolListSkills()
		return r, nil, "", err
	case "ReadSkill", "lookup_skill", "read_skill":
		r, err := e.toolReadSkill(args)
		return r, nil, "", err
	case "list_mcp":
		list := e.mcpReg.ListServersJSON()
		if servers, ok := list["mcp_servers"].([]map[string]any); ok {
			if e.computerUse.Advertise() {
				servers = append(servers, computerServerEntry())
			}
			if e.computerUse.AdvertiseWeb() {
				servers = append(servers, webServerEntry())
			}
			if e.localAgentRunner != nil {
				servers = append(servers, localAgentServerEntry())
			}
			list["mcp_servers"] = servers
		}
		return list, nil, "", nil
	case "execute_mcp":
		srv := strArg(args, "ServerName", "server_name", "server")
		tool := strArg(args, "ToolName", "tool_name", "tool")
		r, err := e.mcpReg.Execute(ctx, srv, tool, mcpArguments(args))
		return r, nil, "", err
	case "upload_to_drive":
		r, err := e.toolUploadToDrive(ctx, args)
		return r, nil, "", err
	case "download_from_drive":
		r, err := e.toolDownloadFromDrive(ctx, args)
		return r, nil, "", err
	case "export_from_drive":
		r, err := e.toolExportFromDrive(ctx, args)
		return r, nil, "", err
	default:
		// MCP 도구 직접 호출 라우팅 (git_*, obsidian_*, <server>__<tool>)
		r, err := e.mcpReg.Execute(ctx, "", name, args)
		return r, nil, "", err
	}
}

func (e *Executor) defaultWorkDir(args map[string]any) string {
	wd := strArg(args, "working_directory", "Cwd", "cwd", "directory")
	if wd != "" {
		return expandPath(wd)
	}
	if first := e.cfg.FirstConnectedFolder(); first != "" {
		return first
	}
	d, _ := os.Getwd()
	return d
}

func (e *Executor) toolRunCommand(ctx context.Context, conv, callID string, args map[string]any) (map[string]any, error) {
	cmdStr := strArg(args, "command", "CommandLine")
	if cmdStr == "" {
		return nil, fmt.Errorf("command 파라미터가 비어 있습니다")
	}
	wd := e.defaultWorkDir(args)
	timeoutMs := intArg(args, 60000, "timeout_ms", "WaitMsBeforeAsync")
	if timeoutMs <= 0 {
		timeoutMs = 60000
	}
	if timeoutMs > 300000 {
		timeoutMs = 300000
	}

	e.procMu.Lock()
	e.pruneExitedProcsLocked()
	if e.runningProcsLocked()+e.startingProcs >= maxRunningProcs {
		e.procMu.Unlock()
		return nil, fmt.Errorf("동시 실행 중인 백그라운드 명령이 최대 상한(%d개)에 도달했습니다", maxRunningProcs)
	}
	e.startingProcs++
	e.procMu.Unlock()

	cmd := exec.Command("bash", "-c", cmdStr)
	cmd.Dir = wd
	pidfd := -1
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, PidFD: &pidfd}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		e.procMu.Lock()
		e.startingProcs--
		e.procMu.Unlock()
		return nil, err
	}

	proc := &bgProcess{
		id:     newShortID(),
		conv:   conv,
		callID: callID,
		cmd:    cmd,
		stdin:  stdin,
		stdout: newCappedBuffer(maxBgOutputBytes),
		stderr: newCappedBuffer(maxBgOutputBytes),
		done:   make(chan struct{}),
	}
	cmd.Stdout = proc.stdout
	cmd.Stderr = proc.stderr

	if err := cmd.Start(); err != nil {
		e.procMu.Lock()
		e.startingProcs--
		e.procMu.Unlock()
		_ = stdin.Close()
		return nil, err
	}
	if pidfd >= 0 {
		proc.pidfd = os.NewFile(uintptr(pidfd), "pidfd")
	}

	e.procMu.Lock()
	e.startingProcs--
	e.pruneExitedProcsLocked()
	e.procs[proc.id] = proc
	e.procMu.Unlock()

	go func() {
		err := cmd.Wait()
		proc.mu.Lock()
		proc.exited = true
		proc.finishedAt = time.Now()
		if proc.stdin != nil {
			_ = proc.stdin.Close()
			proc.stdin = nil
		}
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				proc.exitCode = ee.ExitCode()
			} else {
				proc.exitCode = 1
			}
		}
		if proc.pidfd != nil && proc.signalGroup(0) != nil {
			_ = proc.pidfd.Close()
			proc.pidfd = nil
		}
		proc.mu.Unlock()
		close(proc.done)
	}()

	timer := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer timer.Stop()

	select {
	case <-proc.done:
		if ctx.Err() != nil { // 아래 타이머 쪽과 같은 까닭으로 남은 자식을 끝낸다
			proc.kill()
		}
		proc.mu.Lock()
		exitCode := proc.exitCode
		proc.mu.Unlock()
		return map[string]any{
			"status":    "completed",
			"exit_code": exitCode,
			"stdout":    truncateStr(proc.stdout.String(), 64000),
			"stderr":    truncateStr(proc.stderr.String(), 64000),
		}, nil
	case <-ctx.Done():
		proc.kill()
		return nil, ctx.Err()
	case <-timer.C:
		// 중지는 호출을 끊은 다음 목록에 있는 명령을 끝낸다. 목록에 오르기 전에 중지가 지나갔으면 여기서 안다.
		if err := ctx.Err(); err != nil {
			proc.kill()
			return nil, err
		}
		return map[string]any{
			"command_id": proc.id,
			"status":     "running",
			"stdout":     truncateStr(proc.stdout.String(), 64000),
			"stderr":     truncateStr(proc.stderr.String(), 64000),
		}, nil
	}
}

func (e *Executor) toolCommandStatus(ctx context.Context, args map[string]any) (map[string]any, error) {
	id := strArg(args, "command_id", "CommandId")
	waitSec := intArg(args, 5, "wait_seconds", "WaitDurationSeconds")
	if waitSec < 0 {
		waitSec = 0
	}
	if waitSec > 60 {
		waitSec = 60
	}

	e.procMu.Lock()
	proc := e.procs[id]
	e.procMu.Unlock()
	if proc == nil {
		return nil, fmt.Errorf("실행 중인 command_id=%q를 찾을 수 없습니다", id)
	}

	if waitSec > 0 {
		timer := time.NewTimer(time.Duration(waitSec) * time.Second)
		select {
		case <-proc.done:
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		timer.Stop()
	}

	proc.mu.Lock()
	exited := proc.exited
	exitCode := proc.exitCode
	proc.mu.Unlock()
	status := "running"
	if exited {
		status = "completed"
	}
	return map[string]any{
		"command_id": proc.id,
		"status":     status,
		"exit_code":  exitCode,
		"stdout":     truncateStr(proc.stdout.String(), 64000),
		"stderr":     truncateStr(proc.stderr.String(), 64000),
	}, nil
}

func (e *Executor) toolSendCommandInput(ctx context.Context, args map[string]any) (map[string]any, error) {
	id := strArg(args, "command_id", "CommandId")
	input := strArg(args, "input", "Input")
	terminate := boolArg(args, "terminate", "Terminate")
	waitMs := intArg(args, 500, "wait_ms", "WaitMs")

	e.procMu.Lock()
	proc := e.procs[id]
	e.procMu.Unlock()
	if proc == nil {
		return nil, fmt.Errorf("command_id=%q를 찾을 수 없습니다", id)
	}

	var stdin io.WriteCloser
	proc.mu.Lock()
	if terminate {
		if !proc.exited {
			killProcessGroup(proc.cmd)
		}
	} else if input != "" && !proc.exited {
		stdin = proc.stdin
	}
	proc.mu.Unlock()

	if stdin != nil {
		// 파이프 버퍼 포화 시 proc.mu를 점유한 채 데드락되지 않도록 락 밖에서 stdin에 기록한다.
		_, _ = io.WriteString(stdin, input)
	}

	if waitMs > 0 {
		timer := time.NewTimer(time.Duration(waitMs) * time.Millisecond)
		select {
		case <-proc.done:
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		timer.Stop()
	}
	return e.toolCommandStatus(ctx, map[string]any{"command_id": id, "wait_seconds": 0})
}

func (e *Executor) toolRunPython(ctx context.Context, args map[string]any) (map[string]any, error) {
	code := strArg(args, "code", "Code")
	wd := e.defaultWorkDir(args)
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cctx, "python3", "-c", code)
	cmd.Dir = wd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		killProcessGroup(cmd)
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	stdout := newCappedBuffer(maxBgOutputBytes)
	stderr := newCappedBuffer(maxBgOutputBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = 1
		}
	}
	return map[string]any{
		"stdout":    truncateStr(stdout.String(), 64000),
		"stderr":    truncateStr(stderr.String(), 64000),
		"exit_code": exitCode,
	}, nil
}

func isPathWithin(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

// resolvePathSafely는 경로를 절대경로화하고 EvalSymlinks로 정규화한다.
// 대상이 아직 존재하지 않으면 가장 가까운 기존 상위 디렉터리를 해석하되,
// 거치는 경로 중 심볼릭 링크(dangling symlink 포함)가 있으면 거부한다.
func resolvePathSafely(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.IndexByte(trimmed, 0) != -1 {
		return "", fmt.Errorf("유효하지 않은 경로입니다")
	}
	absPath, err := filepath.Abs(expandPath(trimmed))
	if err != nil {
		return "", fmt.Errorf("경로 정규화 실패: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil {
		return resolved, nil
	}

	cur := absPath
	var tail []string
	for {
		if fi, lerr := os.Lstat(cur); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("존재하지 않는 대상을 가리키는 심볼릭 링크는 허용되지 않습니다: %s", rawPath)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("상위 경로를 해석할 수 없습니다: %s", rawPath)
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolvedParent, rerr := filepath.EvalSymlinks(cur); rerr == nil {
			check := resolvedParent
			for _, seg := range tail {
				check = filepath.Join(check, seg)
				if fi, lerr := os.Lstat(check); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
					return "", fmt.Errorf("심볼릭 링크를 통한 경로 접근은 허용되지 않습니다: %s", rawPath)
				}
			}
			return check, nil
		}
	}
}

func resolvePathBestEffort(p string) string {
	abs, err := filepath.Abs(expandPath(p))
	if err != nil {
		return filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolvedParent, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{resolvedParent}, tail...)...)
		}
	}
}

func sensitivePathDenylist() []string {
	var list []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		list = append(list,
			filepath.Join(home, ".ssh"),
			filepath.Join(home, ".gnupg"),
			filepath.Join(home, ".aws"),
			filepath.Join(home, ".config", "gemini-remote"),
		)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		list = append(list, filepath.Join(xdg, "gemini-remote"))
	}
	return list
}

func isSensitivePath(rawAbs, resolved string) bool {
	for _, rawDeny := range sensitivePathDenylist() {
		denyAbs, err := filepath.Abs(rawDeny)
		if err == nil {
			if isPathWithin(denyAbs, rawAbs) || isPathWithin(denyAbs, resolved) {
				return true
			}
		}
		denyResolved := resolvePathBestEffort(rawDeny)
		if isPathWithin(denyResolved, rawAbs) || isPathWithin(denyResolved, resolved) {
			return true
		}
	}
	return false
}

func isForbiddenSystemFolder(p string) bool {
	clean := filepath.Clean(p)
	if clean == "/" {
		return true
	}
	for _, sysRoot := range []string{"/etc", "/usr", "/var", "/bin", "/sbin", "/proc", "/sys", "/dev"} {
		if isPathWithin(sysRoot, clean) {
			return true
		}
	}
	return false
}

// validatePathInWorkspace는 요청 경로가 민감 경로가 아니며 ConnectedFolders 중 하나 내부인지 검증한다.
func (e *Executor) validatePathInWorkspace(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.IndexByte(trimmed, 0) != -1 {
		return "", fmt.Errorf("유효하지 않은 경로입니다")
	}
	rawAbs, err := filepath.Abs(expandPath(trimmed))
	if err != nil {
		return "", fmt.Errorf("경로 정규화 실패: %w", err)
	}
	resolved, err := resolvePathSafely(trimmed)
	if err != nil {
		return "", err
	}
	if isSensitivePath(rawAbs, resolved) {
		return "", fmt.Errorf("보안상 민감한 경로에는 접근할 수 없습니다: %s", rawPath)
	}
	folders := e.cfg.CloneConnectedFolders()
	if len(folders) == 0 {
		return "", fmt.Errorf("연결된 폴더(ConnectedFolders)가 설정되지 않아 파일에 접근할 수 없습니다")
	}
	for _, folder := range folders {
		if strings.TrimSpace(folder) == "" {
			continue
		}
		rootResolved := resolvePathBestEffort(folder)
		if isPathWithin(rootResolved, resolved) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("연결된 폴더 밖의 경로는 접근할 수 없습니다: %s", rawPath)
}

func readRegularFileLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("일반 파일만 읽을 수 있습니다: %s", path)
	}
	if fi.Size() > maxBytes {
		return nil, fmt.Errorf("파일 크기가 허용 상한(%d바이트)을 초과했습니다: %d바이트", maxBytes, fi.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("파일 크기가 허용 상한(%d바이트)을 초과했습니다", maxBytes)
	}
	return data, nil
}

func readLimitedBody(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("응답 본문 크기가 허용 상한(%d바이트)을 초과했습니다", maxBytes)
	}
	return data, nil
}

func (e *Executor) toolReadFile(args map[string]any) (map[string]any, error) {
	p, err := e.validatePathInWorkspace(strArg(args, "path", "AbsolutePath"))
	if err != nil {
		return nil, err
	}
	data, err := readRegularFileLimited(p, maxReadFileBytes)
	if err != nil {
		return nil, err
	}
	return toolReadFileFromData(data, args), nil
}

func toolReadFileFromData(data []byte, args map[string]any) map[string]any {
	lines := strings.Split(string(data), "\n")
	totalLines := len(lines)

	startLine := intArg(args, 1, "start_line", "StartLine")
	if startLine < 1 {
		startLine = 1
	}
	endLine := intArg(args, totalLines, "end_line", "EndLine")
	limit := intArg(args, 800, "limit")
	if endLine <= 0 || endLine > totalLines {
		endLine = totalLines
	}
	if startLine > totalLines {
		return map[string]any{
			"content":     "",
			"total_lines": totalLines,
			"start_line":  startLine,
			"end_line":    totalLines,
			"truncated":   false,
		}
	}
	truncated := false
	if endLine-startLine+1 > limit {
		endLine = startLine + limit - 1
		truncated = true
	}
	slice := strings.Join(lines[startLine-1:endLine], "\n")
	return map[string]any{
		"content":     slice,
		"total_lines": totalLines,
		"start_line":  startLine,
		"end_line":    endLine,
		"truncated":   truncated,
	}
}

func isMultimodalBinary(mimeType, fileName string, data []byte) bool {
	ft := scotty.ClassifyFileType(mimeType, fileName)
	switch ft {
	case scotty.FileTypeImage, scotty.FileTypeVideo, scotty.FileTypeAudio,
		scotty.FileTypePDF, scotty.FileTypeZip, scotty.FileTypeExcel,
		scotty.FileTypeWord, scotty.FileTypePowerPoint, scotty.FileTypeODT, scotty.FileTypeHWP:
		return true
	}
	return bytes.IndexByte(data, 0) != -1
}

func (e *Executor) toolViewFile(ctx context.Context, args map[string]any) (map[string]any, []scotty.BlobAttachment, string, error) {
	p, err := e.validatePathInWorkspace(strArg(args, "path", "AbsolutePath"))
	if err != nil {
		return nil, nil, "", err
	}
	data, err := readRegularFileLimited(p, maxReadFileBytes)
	if err != nil {
		return nil, nil, "", err
	}
	mimeType := scotty.DetectMimeType(p, data)
	fileName := filepath.Base(p)

	// 텍스트/코드/설정 파일은 이미 읽은 메모리 버퍼로 바로 반환한다(중복 디스크 I/O 제거).
	if !isMultimodalBinary(mimeType, fileName, data) {
		return toolReadFileFromData(data, args), nil, "", nil
	}

	token, err := e.authMgr.AccessToken(ctx)
	if err != nil {
		return nil, nil, "", err
	}
	blob, err := e.uploader.Upload(ctx, token, fileName, mimeType, data, scotty.FileSourceToolGenerated)
	if err != nil {
		return nil, nil, "", err
	}
	res := map[string]any{
		"status":    "attached",
		"path":      p,
		"mime_type": mimeType,
		"size":      len(data),
	}
	return res, []scotty.BlobAttachment{*blob}, "", nil
}

func (e *Executor) toolWriteFile(args map[string]any) (map[string]any, error) {
	return e.writeFile(args, true)
}

// toolWriteToFile은 공식 write_to_file이다. Overwrite가 true가 아니면 이미 있는 파일을 건드리지 않는다.
func (e *Executor) toolWriteToFile(args map[string]any) (map[string]any, error) {
	return e.writeFile(args, boolArg(args, "Overwrite", "overwrite"))
}

func (e *Executor) writeFile(args map[string]any, overwrite bool) (map[string]any, error) {
	p, err := e.validatePathInWorkspace(strArg(args, "path", "TargetFile", "AbsolutePath"))
	if err != nil {
		return nil, err
	}
	content := strArg(args, "content", "Content")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if !overwrite {
		flag = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(p, flag, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("이미 있는 파일입니다: %s. 덮어쓰려면 Overwrite를 true로 하거나 다른 경로를 쓰세요", p)
	}
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"success":       true,
		"path":          p,
		"bytes_written": len(content),
	}, nil
}

func existingFilePerm(p string) os.FileMode {
	if fi, err := os.Stat(p); err == nil {
		if perm := fi.Mode().Perm(); perm != 0 {
			return perm
		}
	}
	return 0o644
}

func (e *Executor) toolListDirectory(args map[string]any) (map[string]any, error) {
	p, err := e.validatePathInWorkspace(strArg(args, "path", "DirectoryPath"))
	if err != nil {
		return nil, err
	}
	recursive := boolArg(args, "recursive", "Recursive")
	maxDepth := intArg(args, 0, "max_depth", "MaxDepth")
	if !recursive {
		entries, err := os.ReadDir(p)
		if err != nil {
			return nil, err
		}
		var out []map[string]any
		for _, ent := range entries {
			info, _ := ent.Info()
			size := int64(0)
			if info != nil {
				size = info.Size()
			}
			out = append(out, map[string]any{
				"name":         ent.Name(),
				"path":         filepath.Join(p, ent.Name()),
				"is_directory": ent.IsDir(),
				"size":         size,
			})
		}
		return map[string]any{"entries": out}, nil
	}

	if maxDepth <= 0 {
		maxDepth = 5
	}
	var out []map[string]any
	truncated := false
	const maxListEntries = 500
	walkErr := filepath.WalkDir(p, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			if path == p {
				return werr
			}
			return nil
		}
		rel, _ := filepath.Rel(p, path)
		if rel == "." {
			return nil
		}
		depth := strings.Count(rel, string(os.PathSeparator)) + 1
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if depth > maxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, _ := d.Info()
		size := int64(0)
		if info != nil {
			size = info.Size()
		}
		out = append(out, map[string]any{
			"name":         d.Name(),
			"rel_path":     rel,
			"path":         path,
			"is_directory": d.IsDir(),
			"size":         size,
		})
		if len(out) >= maxListEntries {
			truncated = true
			return io.EOF
		}
		if d.IsDir() && depth >= maxDepth {
			return filepath.SkipDir
		}
		return nil
	})
	if walkErr != nil && walkErr != io.EOF {
		return nil, walkErr
	}
	res := map[string]any{"entries": out}
	if truncated {
		res["truncated"] = true
	}
	return res, nil
}

func (e *Executor) toolFindByName(args map[string]any) (map[string]any, error) {
	pattern := strings.ToLower(strings.TrimSpace(strArg(args, "pattern", "Pattern")))
	dir, err := e.validatePathInWorkspace(strArg(args, "directory", "SearchDirectory", "path"))
	if err != nil {
		return nil, err
	}
	maxDepth := intArg(args, 6, "max_depth", "MaxDepth")
	if maxDepth <= 0 {
		maxDepth = 6
	}
	entryType := strings.ToLower(strings.TrimSpace(strArg(args, "type", "Type")))
	matches := []string{}
	truncated := false

	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		if rel == "." {
			return nil
		}
		depth := strings.Count(rel, string(os.PathSeparator)) + 1
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if depth > maxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		typeMatched := true
		switch entryType {
		case "file", "f":
			typeMatched = !d.IsDir()
		case "directory", "dir", "d":
			typeMatched = d.IsDir()
		}
		if typeMatched {
			nameLower := strings.ToLower(d.Name())
			matched := false
			if pattern == "" || pattern == "*" {
				matched = true
			} else if strings.ContainsAny(pattern, "*?[") {
				if ok, _ := filepath.Match(pattern, nameLower); ok {
					matched = true
				}
			} else if strings.Contains(nameLower, pattern) {
				matched = true
			}
			if matched {
				matches = append(matches, path)
				if len(matches) >= 200 {
					truncated = true
					return io.EOF
				}
			}
		}
		if d.IsDir() && depth >= maxDepth {
			return filepath.SkipDir
		}
		return nil
	})
	return map[string]any{"matches": matches, "truncated": truncated}, nil
}

func (e *Executor) toolFindFolders(args map[string]any) (map[string]any, error) {
	query := strings.ToLower(strArg(args, "query", "FolderPattern"))
	maxDepth := intArg(args, 3, "max_depth")
	home, _ := os.UserHomeDir()
	var folders []string

	_ = filepath.WalkDir(home, func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(home, path)
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		depth := strings.Count(rel, string(os.PathSeparator)) + 1
		if strings.Contains(strings.ToLower(d.Name()), query) {
			folders = append(folders, path)
			if len(folders) >= 50 {
				return io.EOF
			}
		}
		if depth >= maxDepth {
			return filepath.SkipDir
		}
		return nil
	})
	return map[string]any{"folders": folders}, nil
}

func (e *Executor) toolConnectFolders(args map[string]any) (map[string]any, error) {
	var paths []string
	if raw, ok := args["paths"].([]any); ok {
		for _, item := range raw {
			if s, ok := item.(string); ok {
				paths = append(paths, expandPath(s))
			}
		}
	}
	var connected, rejected []string
	addedAny := false
	for _, p := range paths {
		clean := filepath.Clean(p)
		if abs, err := filepath.Abs(clean); err == nil {
			clean = abs
		}
		resolved, rerr := filepath.EvalSymlinks(clean)
		if rerr != nil {
			rejected = append(rejected, p)
			continue
		}
		if isForbiddenSystemFolder(clean) || isForbiddenSystemFolder(resolved) || isSensitivePath(clean, resolved) {
			rejected = append(rejected, p)
			continue
		}
		if st, err := os.Stat(resolved); err == nil && st.IsDir() {
			connected = append(connected, resolved)
			if e.cfg.AddConnectedFolder(resolved) {
				addedAny = true
			}
		} else {
			rejected = append(rejected, p)
		}
	}
	if addedAny {
		_ = e.cfg.Save()
	}
	if len(connected) > 0 && e.onFoldersChanged != nil {
		go e.onFoldersChanged()
	}
	return map[string]any{
		"connected_folders": connected,
		"rejected_folders":  rejected,
	}, nil
}

func (e *Executor) skillDirs() []string {
	home, _ := os.UserHomeDir()
	return []string{
		filepath.Join(home, ".gemini", "config", "skills"),
		filepath.Join(home, ".gemini", "antigravity-cli", "builtin", "skills"),
	}
}

func (e *Executor) toolListSkills() (map[string]any, error) {
	var skills []map[string]any
	if e.localAgentRunner != nil {
		skills = append(skills, map[string]any{
			"name": localAgentSkillName,
			"path": "builtin:" + localAgentSkillName,
		})
	}
	for _, base := range e.skillDirs() {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			skillMD := filepath.Join(base, ent.Name(), "SKILL.md")
			if _, err := os.Stat(skillMD); err == nil {
				skills = append(skills, map[string]any{
					"name": ent.Name(),
					"path": skillMD,
				})
			}
		}
	}
	return map[string]any{"skills": skills}, nil
}

func isSafeSkillName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.IndexByte(name, 0) != -1 {
		return false
	}
	return filepath.Base(name) == name
}

func (e *Executor) toolReadSkill(args map[string]any) (map[string]any, error) {
	name := strings.TrimSpace(strArg(args, "name", "skill_name"))
	if !isSafeSkillName(name) {
		return nil, fmt.Errorf("유효하지 않은 스킬 이름입니다: %q", name)
	}
	if e.localAgentRunner != nil && name == localAgentSkillName {
		return map[string]any{
			"name":    localAgentSkillName,
			"content": localAgentSkillContent(),
			"path":    "builtin:" + localAgentSkillName,
		}, nil
	}
	for _, base := range e.skillDirs() {
		baseAbs, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		baseReal, err := filepath.EvalSymlinks(baseAbs)
		if err != nil {
			continue
		}
		skillMD := filepath.Join(baseAbs, name, "SKILL.md")
		rel, err := filepath.Rel(baseAbs, skillMD)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		skillReal, err := filepath.EvalSymlinks(skillMD)
		if err != nil {
			continue
		}
		if !isPathWithin(baseReal, skillReal) {
			return nil, fmt.Errorf("스킬 디렉터리 밖을 가리키는 심볼릭 링크는 허용되지 않습니다: %q", name)
		}
		if data, err := readRegularFileLimited(skillReal, maxReadFileBytes); err == nil {
			return map[string]any{
				"name":    name,
				"content": string(data),
				"path":    skillReal,
			}, nil
		}
	}
	return nil, fmt.Errorf("스킬 %q를 찾을 수 없습니다", name)
}

const (
	maxSkillDeclsCount = 24
	maxSkillReadBytes  = 8 * 1024
	maxSkillDescBytes  = 240
	maxSkillTotalBytes = 8 * 1024
)

// CollectSkillDeclarations는 로컬 스킬 디렉터리의 SKILL.md 메타데이터를 안전하게 수집해
// RegisterDeviceRequest.desktop_device_info.skill_declarations 형식으로 반환한다.
// RegisterDevice 페이로드 크기 제한을 지키기 위해 본문 전체는 포함하지 않고(온디맨드 ReadSkill 사용)
// namespace/name/description만 8KB 이내로 경량 등록한다.
func (e *Executor) CollectSkillDeclarations() []proto.SkillDeclarationInfo {
	var (
		out        []proto.SkillDeclarationInfo
		seen       = make(map[string]bool)
		totalBytes int
	)
	if e.localAgentRunner != nil {
		decl := localAgentSkillDecl()
		entrySize := len(decl.SkillNamespace) + len(decl.Name) + len(decl.Description)
		if len(out) < maxSkillDeclsCount && totalBytes+entrySize <= maxSkillTotalBytes {
			totalBytes += entrySize
			seen[localAgentSkillName] = true
			out = append(out, decl)
		}
	}
	for idx, base := range e.skillDirs() {
		namespace := "user"
		if idx > 0 {
			namespace = "builtin"
		}
		baseAbs, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		baseReal, err := filepath.EvalSymlinks(baseAbs)
		if err != nil {
			continue
		}
		entries, err := os.ReadDir(baseAbs)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if len(out) >= maxSkillDeclsCount || totalBytes >= maxSkillTotalBytes {
				return out
			}
			if !ent.IsDir() || !isSafeSkillName(ent.Name()) || seen[ent.Name()] {
				continue
			}
			skillMD := filepath.Join(baseAbs, ent.Name(), "SKILL.md")
			skillReal, err := filepath.EvalSymlinks(skillMD)
			if err != nil || !isPathWithin(baseReal, skillReal) {
				continue
			}
			data, err := readRegularFileLimited(skillReal, maxSkillReadBytes)
			if err != nil || len(data) == 0 {
				continue
			}
			name, desc := parseSkillFrontmatter(string(data))
			if name == "" {
				name = ent.Name()
			}
			if len(desc) > maxSkillDescBytes {
				desc = truncateUTF8Bytes(desc, maxSkillDescBytes)
			}
			entrySize := len(namespace) + len(name) + len(desc)
			if totalBytes+entrySize > maxSkillTotalBytes {
				return out
			}
			totalBytes += entrySize
			seen[ent.Name()] = true
			out = append(out, proto.SkillDeclarationInfo{
				SkillNamespace: namespace,
				Name:           name,
				Description:    desc,
			})
		}
	}
	return out
}

func parseSkillFrontmatter(content string) (name, desc string) {
	trimmed := strings.TrimPrefix(content, "\xef\xbb\xbf")
	if !strings.HasPrefix(trimmed, "---") {
		return "", ""
	}
	rest := trimmed[3:]
	rest = strings.TrimLeft(rest, " \t")
	if strings.HasPrefix(rest, "\r\n") {
		rest = rest[2:]
	} else if strings.HasPrefix(rest, "\n") {
		rest = rest[1:]
	} else {
		return "", ""
	}
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return "", ""
	}
	for _, line := range strings.Split(rest[:endIdx], "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "name:") && name == "" {
			name = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "name:")), `"'`)
		} else if strings.HasPrefix(line, "description:") && desc == "" {
			desc = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "description:")), `"'`)
		}
	}
	return name, desc
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		if maxBytes <= 0 {
			return ""
		}
		return s
	}
	end := maxBytes
	for end > 0 && (s[end]&0xC0) == 0x80 {
		end--
	}
	return s[:end]
}

func (e *Executor) uploadCUAScreenshot(ctx context.Context, imgBytes []byte, mimeType string) []scotty.BlobAttachment {
	if len(imgBytes) == 0 || e.authMgr == nil || e.uploader == nil {
		return nil
	}
	if mimeType == "" {
		mimeType = "image/jpeg"
	}
	fileName := "cua_screenshot.jpg"
	if mimeType == "image/png" {
		fileName = "cua_screenshot.png"
	}
	token, err := e.authMgr.AccessToken(ctx)
	if err != nil {
		return nil
	}
	blob, err := e.uploader.UploadOnce(ctx, token, fileName, mimeType, imgBytes, scotty.FileSourceToolGenerated)
	if err != nil && ctx.Err() == nil {
		blob, err = e.uploader.Upload(ctx, token, fileName, mimeType, imgBytes, scotty.FileSourceToolGenerated)
	}
	if err != nil || blob == nil {
		return nil
	}
	return []scotty.BlobAttachment{*blob}
}

// runComputerUse는 문지기의 허락을 받은 뒤에만 화면 조작 도구를 실행한다.
func (e *Executor) runComputerUse(ctx context.Context, sessionID, name string, args map[string]any, skipPostScreenshot bool) (map[string]any, []scotty.BlobAttachment, string, error) {
	if name == "run_applescript" || name == "run_script" {
		return e.toolGranularCUA(ctx, name, args, true) // 리눅스에는 없는 도구라 안내만 돌려준다
	}
	if name == "request_take_control" {
		kind := strings.TrimSpace(strArg(args, "kind", "Kind"))
		if kind == "" {
			kind = "other"
		}
		if err := e.computerUse.RequestTakeControl(ctx, sessionID, kind); err != nil && err != computeruse.ErrHandedBack {
			return nil, nil, "", err
		}
		out, attachments, uiState, err := e.runComputerUse(ctx, sessionID, "take_screenshot", map[string]any{}, skipPostScreenshot)
		if err != nil { // 화면을 못 보내도 사용자가 다시 맡긴 사실은 알려야 한다
			out = map[string]any{"screenshot_error": err.Error()}
		}
		out["status"], out["kind"] = "user_handed_back", kind
		return out, attachments, uiState, nil
	}

	permit, err := e.computerUse.Begin(ctx, sessionID, name, args)
	if err != nil {
		return nil, nil, "", err
	}
	defer permit.Done()
	var (
		out         map[string]any
		attachments []scotty.BlobAttachment
		uiState     string
	)
	switch {
	case name == "ui_control":
		out, attachments, uiState, err = e.toolUIControl(permit.Ctx, args, skipPostScreenshot)
	case permit.LaunchID != "":
		out, attachments, uiState, err = e.toolGranularCUA(permit.Ctx, "launch_desktop", map[string]any{"id": permit.LaunchID}, skipPostScreenshot)
		if out != nil {
			out["action"] = name
		}
	default:
		out, attachments, uiState, err = e.toolGranularCUA(permit.Ctx, name, args, skipPostScreenshot)
	}
	if permit.Ctx.Err() != nil && ctx.Err() == nil {
		// 사용자가 끊었다. 반쯤 된 결과 대신 이유를 알린다.
		if reason := e.computerUse.Interrupted(ctx, sessionID); reason != nil && reason != computeruse.ErrHandedBack {
			return nil, nil, "", reason
		}
		return nil, nil, "", computeruse.ErrCutShort
	}
	return out, attachments, uiState, err
}

// errViewHidden은 화면을 읽는 사이에 보내면 안 되는 앱이 나타났다는 뜻이다.
var errViewHidden = fmt.Errorf("SECURITY_BLOCKED: the screen cannot be read now because a hidden application is visible or the screen is locked. Ask the user and try again")

// hideBlockedView는 보내면 안 되는 앱이 보이면 동작 뒤의 화면을 지운다.
func (e *Executor) hideBlockedView(ctx context.Context, res *cua.ExecutionResult) {
	if !e.computerUse.ViewAllowed(ctx) {
		res.ScreenshotJPEG, res.UIState = nil, ""
		return
	}
	res.UIState = e.computerUse.RedactUIState(res.UIState)
}

func (e *Executor) toolUIControl(ctx context.Context, args map[string]any, skipPostScreenshot bool) (map[string]any, []scotty.BlobAttachment, string, error) {
	code := strArg(args, "code", "Code")
	res, err := cua.RunUIControl(ctx, code, !skipPostScreenshot)
	if err != nil {
		return nil, nil, "", err
	}
	e.hideBlockedView(ctx, res)
	attachments := e.uploadCUAScreenshot(ctx, res.ScreenshotJPEG, res.ScreenshotMime)
	return map[string]any{
		"stdout":    res.Stdout,
		"stderr":    res.Stderr,
		"exit_code": res.ExitCode,
	}, attachments, res.UIState, nil
}

// toolGranularCUA는 Gemini.app 1.150.3.1601 세분화 Computer Use(25개 도구) 호출을
// Linux Wayland/X11 CUA 백엔드로 브릿지한다.
func (e *Executor) toolGranularCUA(ctx context.Context, name string, args map[string]any, skipPostScreenshot bool) (map[string]any, []scotty.BlobAttachment, string, error) {
	switch name {
	case "get_clipboard":
		text, err := cua.GetClipboard(ctx)
		if err != nil {
			return nil, nil, "", err
		}
		return map[string]any{"text": text}, nil, "", nil

	case "set_clipboard":
		text := strArg(args, "Text", "text")
		if err := cua.SetClipboard(ctx, text); err != nil {
			return nil, nil, "", err
		}
		return map[string]any{"success": true, "length": len(text)}, nil, "", nil

	case "read_screen":
		uiState := cua.CollectUIState(ctx)
		if !e.computerUse.ViewAllowed(ctx) {
			return nil, nil, "", errViewHidden
		}
		uiState = e.computerUse.RedactUIState(uiState)
		return map[string]any{"ui_state": uiState}, nil, uiState, nil

	case "read_som":
		elems, uiState := cua.CollectSOMElements(ctx)
		if !e.computerUse.ViewAllowed(ctx) {
			return nil, nil, "", errViewHidden
		}
		return map[string]any{
			"elements": elems,
			"count":    len(elems),
		}, nil, e.computerUse.RedactUIState(uiState), nil

	case "take_screenshot":
		savePath := ""
		if raw := strings.TrimSpace(strArg(args, "save_path", "SavePath", "path")); raw != "" {
			validated, err := e.validatePathInWorkspace(raw)
			if err != nil {
				return nil, nil, "", err
			}
			savePath = validated
		}
		imgBytes, mimeType, err := cua.CaptureScreenshotBytes(ctx, savePath)
		if err != nil {
			return nil, nil, "", err
		}
		// 이름 읽기는 사진을 올리는 동안 함께 한다.
		var (
			uiState string
			reading sync.WaitGroup
		)
		reading.Go(func() { uiState = cua.CollectUIState(ctx) })
		attachments := e.uploadCUAScreenshot(ctx, imgBytes, mimeType)
		reading.Wait()
		if !e.computerUse.ViewAllowed(ctx) {
			uiState = ""
		}
		uiState = e.computerUse.RedactUIState(uiState)
		out := map[string]any{
			"success":   true,
			"mime_type": mimeType,
			"bytes":     len(imgBytes),
		}
		if savePath != "" {
			out["saved_path"] = savePath
		}
		return out, attachments, uiState, nil
	}

	code, err := cua.BuildGranularActionScript(name, args)
	if err != nil {
		return nil, nil, "", err
	}
	res, err := cua.RunUIControl(ctx, code, !skipPostScreenshot)
	if err != nil {
		return nil, nil, "", err
	}
	e.hideBlockedView(ctx, res)
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = fmt.Sprintf("%s exited with code %d", name, res.ExitCode)
		}
		return nil, nil, res.UIState, fmt.Errorf("%s failed: %s", name, msg)
	}
	attachments := e.uploadCUAScreenshot(ctx, res.ScreenshotJPEG, res.ScreenshotMime)
	return map[string]any{
		"success":   true,
		"action":    name,
		"stdout":    res.Stdout,
		"exit_code": res.ExitCode,
	}, attachments, res.UIState, nil
}

func (e *Executor) toolUploadToDrive(ctx context.Context, args map[string]any) (map[string]any, error) {
	rawPath := strArg(args, "FilePath", "path", "file_path", "AbsolutePath")
	if rawPath == "" {
		return nil, fmt.Errorf("Missing required parameter: FilePath")
	}
	filePath, err := e.validatePathInWorkspace(rawPath)
	if err != nil {
		return nil, err
	}
	data, err := readRegularFileLimited(filePath, maxUploadFileBytes)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("Cannot upload empty (0-byte) file '%s' to Google Drive.", filePath)
	}

	token, err := e.authMgr.AccessToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("No access token available for Drive operations: %w", err)
	}

	fileName := strArg(args, "FileName", "file_name", "name")
	if fileName == "" {
		fileName = filepath.Base(filePath)
	}
	folderID := strArg(args, "ParentFolderId", "FolderId", "folder_id", "parent_folder_id")
	mimeType := scotty.DetectMimeType(filePath, data)

	meta := map[string]any{
		"name": fileName,
	}
	if folderID != "" {
		meta["parents"] = []string{folderID}
	}
	if boolArg(args, "ConvertToWorkspaceFormat", "convert_to_workspace_format") {
		if wsMime := workspaceTargetMimeType(filePath, mimeType); wsMime != "" {
			meta["mimeType"] = wsMime
		}
	}
	metaJSON, _ := json.Marshal(meta)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	metaHdr := make(textproto.MIMEHeader)
	metaHdr.Set("Content-Type", "application/json; charset=UTF-8")
	metaPart, err := mw.CreatePart(metaHdr)
	if err != nil {
		return nil, err
	}
	_, _ = metaPart.Write(metaJSON)

	mediaHdr := make(textproto.MIMEHeader)
	mediaHdr.Set("Content-Type", mimeType)
	mediaPart, err := mw.CreatePart(mediaHdr)
	if err != nil {
		return nil, err
	}
	_, _ = mediaPart.Write(data)
	_ = mw.Close()

	uploadURL := "https://www.googleapis.com/upload/drive/v3/files?uploadType=multipart&fields=id,name,mimeType,webViewLink,webContentLink"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "multipart/related; boundary="+mw.Boundary())

	resp, err := e.getHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("Failed to upload file to Drive: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Failed to upload file to Drive (HTTP %d): %s", resp.StatusCode, string(respBody))
	}

	var parsed struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		MimeType       string `json:"mimeType"`
		WebViewLink    string `json:"webViewLink"`
		WebContentLink string `json:"webContentLink"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, err
	}
	if parsed.WebViewLink == "" && parsed.ID != "" {
		parsed.WebViewLink = fmt.Sprintf("https://drive.google.com/file/d/%s/view", parsed.ID)
	}
	return map[string]any{
		"success":         true,
		"drive_file_id":   parsed.ID,
		"file_id":         parsed.ID,
		"name":            parsed.Name,
		"mime_type":       parsed.MimeType,
		"web_view_link":   parsed.WebViewLink,
		"drive_url":       parsed.WebViewLink,
		"web_content_url": parsed.WebContentLink,
		"assistant_instruction": fmt.Sprintf(
			"Include this clickable Markdown link in your response so the user can open the file: [%s (Google Drive에서 보기)](%s)",
			parsed.Name, parsed.WebViewLink,
		),
	}, nil
}

func workspaceTargetMimeType(filePath, detectedMime string) string {
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".docx", ".doc", ".odt", ".rtf", ".txt", ".md":
		return "application/vnd.google-apps.document"
	case ".xlsx", ".xls", ".ods", ".csv", ".tsv":
		return "application/vnd.google-apps.spreadsheet"
	case ".pptx", ".ppt", ".odp":
		return "application/vnd.google-apps.presentation"
	}
	switch detectedMime {
	case "text/csv", "text/tab-separated-values":
		return "application/vnd.google-apps.spreadsheet"
	case "text/plain", "text/markdown", "application/rtf":
		return "application/vnd.google-apps.document"
	}
	return ""
}

func driveExportExtension(mimeType string) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "application/pdf":
		return ".pdf"
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return ".docx"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return ".xlsx"
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return ".pptx"
	case "text/csv":
		return ".csv"
	case "text/plain":
		return ".txt"
	case "text/html":
		return ".html"
	default:
		return ".bin"
	}
}

func sanitizeDriveTempName(fileID, ext string) string {
	var sb strings.Builder
	for _, r := range fileID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		}
		if sb.Len() >= 48 {
			break
		}
	}
	base := sb.String()
	if base == "" {
		base = "drive_file"
	}
	return base + ext
}

func (e *Executor) resolveDriveDestPath(rawDest, fileID, defaultExt string) (string, error) {
	if strings.TrimSpace(rawDest) != "" {
		return e.validatePathInWorkspace(rawDest)
	}
	dir := filepath.Join(os.TempDir(), "gemini-drive-downloads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, sanitizeDriveTempName(fileID, defaultExt)), nil
}

func (e *Executor) toolDownloadFromDrive(ctx context.Context, args map[string]any) (map[string]any, error) {
	fileID := strArg(args, "FileId", "file_id", "drive_file_id")
	rawDest := strArg(args, "DestinationPath", "AbsolutePath", "path", "TargetFile", "destination_path")
	if fileID == "" {
		return nil, fmt.Errorf("Missing required parameter: FileId")
	}
	destPath, err := e.resolveDriveDestPath(rawDest, fileID, "")
	if err != nil {
		return nil, err
	}
	token, err := e.authMgr.AccessToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("No access token available for Drive operations: %w", err)
	}

	dlURL := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s?alt=media", url.PathEscape(fileID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := e.getHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("Failed to download file from Drive: %w", err)
	}
	defer resp.Body.Close()
	data, err := readLimitedBody(resp.Body, maxDriveBodyBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Failed to download file from Drive (HTTP %d): %s", resp.StatusCode, string(data))
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(destPath, data, 0o600); err != nil {
		return nil, err
	}
	return map[string]any{
		"success":       true,
		"path":          destPath,
		"bytes_written": len(data),
	}, nil
}

func (e *Executor) toolExportFromDrive(ctx context.Context, args map[string]any) (map[string]any, error) {
	fileID := strArg(args, "FileId", "file_id", "drive_file_id")
	rawDest := strArg(args, "DestinationPath", "AbsolutePath", "path", "TargetFile", "destination_path")
	mimeType := strArg(args, "MimeType", "mime_type")
	if fileID == "" {
		return nil, fmt.Errorf("Missing required parameter: FileId")
	}
	if mimeType == "" {
		mimeType = "application/pdf"
	}
	destPath, err := e.resolveDriveDestPath(rawDest, fileID, driveExportExtension(mimeType))
	if err != nil {
		return nil, err
	}
	token, err := e.authMgr.AccessToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("No access token available for Drive operations: %w", err)
	}

	expURL := fmt.Sprintf("https://www.googleapis.com/drive/v3/files/%s/export?mimeType=%s",
		url.PathEscape(fileID), url.QueryEscape(mimeType))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, expURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := e.getHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("Failed to export file from Drive: %w", err)
	}
	defer resp.Body.Close()
	data, err := readLimitedBody(resp.Body, maxDriveBodyBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Failed to export file from Drive (HTTP %d): %s", resp.StatusCode, string(data))
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(destPath, data, 0o600); err != nil {
		return nil, err
	}
	return map[string]any{
		"success":       true,
		"path":          destPath,
		"mime_type":     mimeType,
		"bytes_written": len(data),
	}, nil
}

func strArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func intArg(args map[string]any, def int, keys ...string) int {
	for _, k := range keys {
		switch v := args[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case int64:
			return int(v)
		}
	}
	return def
}

func boolArg(args map[string]any, keys ...string) bool {
	return boolArgOr(args, false, keys...)
}

func boolArgOr(args map[string]any, def bool, keys ...string) bool {
	for _, k := range keys {
		if v, ok := args[k].(bool); ok {
			return v
		}
	}
	return def
}

var pathVarRe = regexp.MustCompile(`\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))`)

// expandPath는 경로 앞의 ~ 와 $HOME 같은 환경 변수를 푼다(공식 도구 설명이 경로에 환경 변수를 허용한다).
// 없는 변수는 그대로 둔다. Outer$Inner.class 처럼 이름에 $가 든 파일이 있기 때문이다.
func expandPath(p string) string {
	if strings.Contains(p, "$") {
		p = pathVarRe.ReplaceAllStringFunc(p, func(ref string) string {
			if v := os.Getenv(strings.Trim(ref, "${}")); v != "" {
				return v
			}
			return ref
		})
	}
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

func truncateStr(s string, maxLen int) string {
	// 단일 라인이 비정상적으로 긴 base64/바이너리 덤프인 경우 서버 대화방 컨텍스트 오염 방지
	for _, line := range strings.Split(s, "\n") {
		if len(line) > 4096 && !strings.ContainsAny(line[:4096], " \t") {
			return "[binary/base64 output omitted to prevent conversation context corruption — use view_file or upload_to_drive to view or share files]"
		}
	}
	if maxLen > 16000 {
		maxLen = 16000
	}
	if len(s) <= maxLen {
		return s
	}
	cut := maxLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n...[truncated]"
}

func newShortID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("cmd_%x", b[:])
}
