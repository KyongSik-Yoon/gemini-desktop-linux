package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/chrome"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/cua"
	"github.com/sam/gemini-remote-linux/internal/live"
	"github.com/sam/gemini-remote-linux/internal/localapi"
	"github.com/sam/gemini-remote-linux/internal/mcp"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/punctual"
	"github.com/sam/gemini-remote-linux/internal/robin"
	"github.com/sam/gemini-remote-linux/internal/scotty"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

// Daemon은 RegisterDevice, 주기적 ReportClientPresence, Punctual WakeUp 수신, ExecuteRemoteTools 스트림을 총괄한다.
type Daemon struct {
	cfg           *config.Config
	authMgr       *auth.Manager
	executor      *tools.Executor
	mcpReg        *mcp.Registry
	robinCli      *robin.Client
	live          *live.Store
	chrome        *chrome.Controller
	watcher       *punctual.Watcher
	sessionRunner func(ctx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error
	closeOnce     sync.Once

	// 테스트 주입용 원격 RPC/재시도 훅 (nil이면 기본 robinCli·백오프 사용)
	registerDeviceFn       func(ctx context.Context) (*proto.RegisterDeviceResult, error)
	unregisterDeviceFn     func(ctx context.Context) error
	reportPresenceFn       func(ctx context.Context) error
	streamQueryFn          func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error)
	listTurnsFn            func(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error)
	initialRetryDelays     []time.Duration
	presenceInterval       time.Duration
	registerInterval       time.Duration
	hintRecoveryDelay      time.Duration
	hintRecoveryMinIdle    time.Duration
	hintRecoveryCooldown   time.Duration
	localAgentPollInterval time.Duration
	localAgentSettleDelay  time.Duration

	initialRegistering  atomic.Bool
	periodicRegInFlight atomic.Bool

	// showQuickBar는 작은 창을 띄운다. Serve 전(시험)에는 nil이라 아무것도 띄우지 않는다.
	showQuickBar func()
	screenBusy   atomic.Bool

	subagentRecorderMu sync.RWMutex
	subagentRecorder   func(parentConvID, childConvID, title string)
	subagentChecker    func(convID string) bool

	cfgMu          sync.RWMutex
	serveCtxMu     sync.RWMutex
	serveCtx       context.Context
	sessionMu      sync.Mutex
	sessionSeq     atomic.Uint64
	activeSessions map[string]*sessionEntry
	lastHintProbe  map[string]time.Time

	statusMu             sync.RWMutex
	currentTool          string
	currentToolArgs      string
	lastSyncUnix         int64
	recentEvents         []robin.ToolExecEvent
	subscribers          map[chan robin.ToolExecEvent]struct{}
	observedSessions     map[string]*observedSession
	observedSessionOrder []string
}

type sessionEntry struct {
	id                 uint64
	cancel             context.CancelFunc
	refreshCh          chan struct{}
	startedAt          time.Time
	routingToken       string
	proactive          bool
	isIdle             bool
	idleSince          time.Time
	hadToolCall        bool
	inToolCall         bool
	turnActive         bool
	activitySeq        uint64
	hintWatchdogActive bool
	hintWatchdogTimer  *time.Timer
	lastHintRecoveryAt time.Time
	pendingWakeUp      bool
	pendingToken       string
}

func (e *sessionEntry) stopHintWatchdogLocked() {
	if e == nil {
		return
	}
	if e.hintWatchdogTimer != nil {
		e.hintWatchdogTimer.Stop()
		e.hintWatchdogTimer = nil
	}
	e.hintWatchdogActive = false
}

func New(cfg *config.Config, authMgr *auth.Manager) *Daemon {
	uploader := scotty.NewUploader()
	mcpReg := mcp.NewRegistry(cfg)
	executor := tools.NewExecutor(cfg, authMgr, uploader, mcpReg)
	robinCli := robin.NewClient(cfg, authMgr, executor, mcpReg)
	watcher := punctual.NewWatcher(authMgr, cfg.DeviceID)
	d := &Daemon{
		cfg:            cfg,
		authMgr:        authMgr,
		executor:       executor,
		mcpReg:         mcpReg,
		robinCli:       robinCli,
		live:           live.NewStore(),
		watcher:        watcher,
		sessionRunner:  robinCli.ExecuteRemoteToolsSessionWithHooks,
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		subscribers:    make(map[chan robin.ToolExecEvent]struct{}),
	}
	executor.ComputerUse().SetLiveInfo(d.live.Info)
	d.chrome = executor.EnableChrome(mcpReg)
	if set := cfg.GetComputerUse(); set.Enabled && set.Chrome && d.chrome.Need() == "" {
		go d.chrome.Prepare()
	}
	executor.ComputerUse().SetA11y(cua.A11ySwitch{})
	executor.ComputerUse().SetOnChange(d.computerUseChanged)
	executor.SetLocalAgentRunner(d.runLocalAgentTask)
	executor.SetOnFoldersChanged(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := robinCli.RegisterDevice(ctx); err != nil {
			fmt.Printf("[daemon] 폴더 변경 후 RegisterDevice 경고: %v\n", err)
		} else {
			d.markSynced()
			fmt.Printf("[daemon] 연결 폴더 변경사항 서버 등록 완료 (%d개)\n", len(cfg.CloneConnectedFolders()))
		}
		d.notifyStatusChanged("folders_changed")
	})
	watcher.SetOnConnectionChange(func(connected bool) {
		d.notifyStatusChanged("punctual_connection")
	})
	return d
}

func (d *Daemon) RobinClient() *robin.Client {
	return d.robinCli
}

// Close는 데몬이 소유한 도구 실행기와 MCP 레지스트리 리소스를 멱등하게 정리한다.
func (d *Daemon) Close() {
	if d == nil {
		return
	}
	d.closeOnce.Do(func() {
		if d.executor != nil {
			d.executor.Close()
		}
		if d.mcpReg != nil {
			d.mcpReg.Close()
		}
	})
}

func (d *Daemon) runSession(ctx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
	if d.sessionRunner != nil {
		return d.sessionRunner(ctx, routingKey, routingToken, hooks)
	}
	return d.robinCli.ExecuteRemoteToolsSessionWithHooks(ctx, routingKey, routingToken, hooks)
}

func (d *Daemon) doRegisterDevice(ctx context.Context) (*proto.RegisterDeviceResult, error) {
	if d.registerDeviceFn != nil {
		return d.registerDeviceFn(ctx)
	}
	return d.robinCli.RegisterDevice(ctx)
}

func (d *Daemon) doUnregisterDevice(ctx context.Context) error {
	if d.unregisterDeviceFn != nil {
		return d.unregisterDeviceFn(ctx)
	}
	return d.robinCli.UnregisterDevice(ctx)
}

func (d *Daemon) doReportPresence(ctx context.Context) error {
	if d.reportPresenceFn != nil {
		return d.reportPresenceFn(ctx)
	}
	return d.robinCli.ReportClientPresence(ctx)
}

const (
	defaultPresenceInterval = 2 * time.Minute
	defaultRegisterInterval = 5 * time.Minute
)

func (d *Daemon) getPresenceInterval() time.Duration {
	if d.presenceInterval > 0 {
		return d.presenceInterval
	}
	return defaultPresenceInterval
}

func (d *Daemon) getRegisterInterval() time.Duration {
	if d.registerInterval > 0 {
		return d.registerInterval
	}
	return defaultRegisterInterval
}

func (d *Daemon) registerWithBackoff(ctx context.Context) {
	d.initialRegistering.Store(true)
	defer d.initialRegistering.Store(false)

	delays := d.initialRetryDelays
	if len(delays) == 0 {
		delays = []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 60 * time.Second}
	}
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		d.cfgMu.RLock()
		enabled := d.cfg.IsRemoteEnabled()
		d.cfgMu.RUnlock()
		if !enabled {
			return
		}

		res, err := d.doRegisterDevice(ctx)
		if err == nil {
			d.markSynced()
			surface := int32(0)
			if res != nil {
				surface = res.TargetSurface
			}
			fmt.Printf("[daemon] 기기 등록 완료 (surface=%d)\n", surface)
			_ = d.doReportPresence(ctx)
			d.notifyStatusChanged("register_sync")
			return
		}
		if ctx.Err() != nil {
			return
		}

		delayIdx := attempt
		if delayIdx >= len(delays) {
			delayIdx = len(delays) - 1
		}
		delay := delays[delayIdx]
		attempt++
		fmt.Printf("[daemon] 초기 RegisterDevice 실패 (%v), %v 후 재시도...\n", err, delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (d *Daemon) runPresenceLoop(ctx context.Context) {
	presenceTicker := time.NewTicker(d.getPresenceInterval())
	defer presenceTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-presenceTicker.C:
			d.cfgMu.RLock()
			enabled := d.cfg.IsRemoteEnabled()
			d.cfgMu.RUnlock()
			if !enabled {
				continue
			}
			if err := d.doReportPresence(ctx); err != nil && ctx.Err() == nil {
				fmt.Printf("[daemon] ReportClientPresence 경고: %v\n", err)
			}
		}
	}
}

func (d *Daemon) runPeriodicRegisterOnce(ctx context.Context) {
	if d.initialRegistering.Load() {
		return
	}
	d.cfgMu.RLock()
	enabled := d.cfg.IsRemoteEnabled()
	d.cfgMu.RUnlock()
	if !enabled {
		return
	}
	if !d.periodicRegInFlight.CompareAndSwap(false, true) {
		return
	}
	defer d.periodicRegInFlight.Store(false)

	if _, err := d.doRegisterDevice(ctx); err != nil {
		if ctx.Err() == nil {
			fmt.Printf("[daemon] 주기적 RegisterDevice 경고: %v\n", err)
		}
		return
	}
	d.markSynced()
	d.notifyStatusChanged("register_sync")
}

func (d *Daemon) runRegisterLoop(ctx context.Context) {
	registerTicker := time.NewTicker(d.getRegisterInterval())
	defer registerTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-registerTicker.C:
			d.runPeriodicRegisterOnce(ctx)
		}
	}
}

func (d *Daemon) startPeriodicLoops(ctx context.Context) {
	go d.runPresenceLoop(ctx)
	go d.runRegisterLoop(ctx)
}

// Serve는 데몬 메인 루프를 실행한다.
func (d *Daemon) Serve(ctx context.Context) error {
	defer d.Close()
	d.setServeCtx(ctx)
	defer d.setServeCtx(nil)
	d.showQuickBar = launchQuickBar
	fmt.Printf("[daemon] 리눅스 원격 제어 데몬 시작\n")

	// 오프라인·초기 네트워크 장애 시에도 로컬 UI 연결이 유지되도록 로컬 IPC 소켓 서버를 먼저 기동한다.
	if sockPath, err := config.SocketPath(); err == nil {
		apiSrv := localapi.NewServer(d.cfg, d.robinCli, sockPath)
		apiSrv.SetRemoteController(d)
		d.setSubagentRecorder(apiSrv.RecordSubagent)
		d.setSubagentChecker(apiSrv.IsSubagentConversation)
		go func() {
			if err := apiSrv.Serve(ctx); err != nil && ctx.Err() == nil {
				fmt.Printf("[daemon] 로컬 IPC 서버 경고: %v\n", err)
			}
		}()
	} else {
		fmt.Printf("[daemon] 로컬 소켓 경로 확인 실패: %v\n", err)
	}

	if d.cfg.IsRemoteEnabled() {
		d.initialRegistering.Store(true)
		go d.registerWithBackoff(ctx)
	} else {
		fmt.Printf("[daemon] 원격 제어 비활성화 상태로 시작 (기기 등록 대기)\n")
	}

	// 주기적 Presence 보고 및 재등록 루프 (서로 블로킹하지 않도록 독립 고루틴으로 실행)
	d.startPeriodicLoops(ctx)

	// Punctual WebChannel 실시간 감시 루프
	return d.watcher.Run(ctx, d.handleWakeUpEvent)
}

func (d *Daemon) handleWakeUpEvent(ctx context.Context, ev *proto.WakeUpEvent) {
	if ev == nil {
		return
	}
	if ev.RefreshDeviceStatus {
		if d.robinCli != nil {
			d.robinCli.InvalidateDevicesCache()
			go func() {
				syncCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				_, _ = d.robinCli.ListDevices(syncCtx)
				d.notifyStatusChanged("device_status_sync")
			}()
		} else {
			d.notifyStatusChanged("device_status_sync")
		}
		if ev.SessionRoutingKey == "" {
			return
		}
	}
	if ev.ScheduledTaskName != "" {
		fmt.Printf("[daemon] 예약 작업 완료 알림 수신: %s\n", ev.ScheduledTaskName)
		tools.NotifyDesktop("Gemini 예약 작업", ev.ScheduledTaskName)
		d.notifyStatusChanged("scheduled_task:" + ev.ScheduledTaskName)
	}
	if ev.IsClientSyncHint {
		d.notifyConversationUpdated(ev.SessionRoutingKey)
	}
	if ev.SessionRoutingKey == "" {
		return
	}
	enabled := d.cfg.IsRemoteEnabled()
	if !enabled {
		return
	}
	if ev.IsClientSyncHint {
		sessionCtx, entry, ok := d.tryStartSessionFromHint(ctx, ev.SessionRoutingKey)
		if !ok {
			return
		}
		defer d.releaseSession(ev.SessionRoutingKey, entry.id)
		fmt.Printf("[daemon] ClientSync 대화방 힌트로 세션 복구 시도 (routing_key=%s, seq=%d)\n", ev.SessionRoutingKey, entry.id)
		d.runSessionLoop(ctx, sessionCtx, ev.SessionRoutingKey, entry, "", false)
		return
	}

	sessionCtx, entry, ok := d.acquireWakeUpSession(ctx, ev.SessionRoutingKey, ev.RoutingToken)
	if !ok {
		return
	}
	defer d.releaseSession(ev.SessionRoutingKey, entry.id)
	fmt.Printf("[daemon] WakeUp 수신 -> 원격 도구 세션 시작 (routing_key=%s, seq=%d)\n", ev.SessionRoutingKey, entry.id)
	d.runSessionLoop(ctx, sessionCtx, ev.SessionRoutingKey, entry, ev.RoutingToken, false)
}

func (d *Daemon) setServeCtx(ctx context.Context) {
	d.serveCtxMu.Lock()
	d.serveCtx = ctx
	d.serveCtxMu.Unlock()
}

func (d *Daemon) getServeCtx() context.Context {
	d.serveCtxMu.RLock()
	ctx := d.serveCtx
	d.serveCtxMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// EnsureProactiveSession은 로컬 기기 대상 ProcessQuery 실행 시 Punctual WakeUp을 기다리지 않고
// 해당 대화방의 ExecuteRemoteTools 스트림을 선제적으로 열어 둔다.
func (d *Daemon) EnsureProactiveSession(routingKey string) bool {
	routingKey = strings.TrimSpace(routingKey)
	if routingKey == "" {
		return false
	}
	if !d.cfg.IsRemoteEnabled() {
		return false
	}
	parentCtx := d.getServeCtx()
	if parentCtx.Err() != nil {
		return false
	}

	d.sessionMu.Lock()
	if prev, exists := d.activeSessions[routingKey]; exists && prev != nil {
		// 이미 연결·유지 중인 세션이 있으면 재사용하되, 유휴 상태일 때는 유령 스트림 복구 워치독을 걸어 둔다.
		if prev.isIdle && !prev.inToolCall {
			d.armIdleHintWatchdogLocked(routingKey, prev)
		}
		d.sessionMu.Unlock()
		return true
	}
	seq := d.sessionSeq.Add(1)
	sessionCtx, cancel := context.WithCancel(parentCtx)
	entry := &sessionEntry{
		id:        seq,
		cancel:    cancel,
		refreshCh: make(chan struct{}, 1),
		startedAt: time.Now(),
		proactive: true,
	}
	d.activeSessions[routingKey] = entry
	d.sessionMu.Unlock()

	go func() {
		defer d.releaseSession(routingKey, entry.id)
		fmt.Printf("[daemon] 로컬 세션 선제 연결 시작 (routing_key=%s, seq=%d)\n", routingKey, entry.id)
		d.runSessionLoop(parentCtx, sessionCtx, routingKey, entry, "", true)
	}()
	return true
}

const (
	defaultLocalAgentPollInterval = 2 * time.Second
	defaultLocalAgentSettleDelay  = 2 * time.Second
)

func (d *Daemon) setSubagentRecorder(fn func(parentConvID, childConvID, title string)) {
	d.subagentRecorderMu.Lock()
	d.subagentRecorder = fn
	d.subagentRecorderMu.Unlock()
}

func (d *Daemon) setSubagentChecker(fn func(convID string) bool) {
	d.subagentRecorderMu.Lock()
	d.subagentChecker = fn
	d.subagentRecorderMu.Unlock()
	if d.executor != nil {
		d.executor.SetDelegatedSessionChecker(fn)
	}
}

func (d *Daemon) recordSubagent(parentConvID, childConvID, title string) {
	d.subagentRecorderMu.RLock()
	fn := d.subagentRecorder
	d.subagentRecorderMu.RUnlock()
	if fn != nil {
		fn(parentConvID, childConvID, title)
	}
}

func (d *Daemon) isKnownSubagent(convID string) bool {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return false
	}
	if d.executor != nil && d.executor.IsDelegatedSession(convID) {
		return true
	}
	d.subagentRecorderMu.RLock()
	checker := d.subagentChecker
	d.subagentRecorderMu.RUnlock()
	return checker != nil && checker(convID)
}

func (d *Daemon) doStreamQuery(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
	if d.streamQueryFn != nil {
		return d.streamQueryFn(ctx, params, onChunk)
	}
	if d.robinCli == nil {
		return nil, fmt.Errorf("robin client is unavailable")
	}
	return d.robinCli.StreamQuery(ctx, params, onChunk)
}

func (d *Daemon) doListConversationTurns(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
	if d.listTurnsFn != nil {
		return d.listTurnsFn(ctx, conversationID, pageSize, pageToken)
	}
	if d.robinCli == nil {
		return nil, fmt.Errorf("robin client is unavailable")
	}
	return d.robinCli.ListConversationTurns(ctx, conversationID, pageSize, pageToken)
}

func isLocalAgentStreamEOF(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "eof") || strings.Contains(low, "stream terminated") || strings.Contains(low, "internal_error")
}

func (d *Daemon) recoverLocalAgentTurn(ctx context.Context, convID, parentReqID, initialText, initialStatus string) (tools.LocalAgentResult, error) {
	pollInterval := d.localAgentPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultLocalAgentPollInterval
	}
	settleDelay := d.localAgentSettleDelay
	if settleDelay == 0 {
		settleDelay = defaultLocalAgentSettleDelay
	} else if settleDelay < 0 {
		settleDelay = 0
	}

	lastText := initialText
	lastStatus := initialStatus
	var textStableSince time.Time

	for {
		turns, err := d.doListConversationTurns(ctx, convID, 1, "")
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return tools.LocalAgentResult{
					ConversationID: convID,
					Text:           lastText,
					StatusText:     lastStatus,
					TimedOut:       true,
					StillRunning:   true,
				}, nil
			}
			if ctx.Err() != nil {
				return tools.LocalAgentResult{}, ctx.Err()
			}
			if robin.IsPermanentError(err) {
				return tools.LocalAgentResult{}, err
			}
		} else if turns != nil && len(turns.Turns) > 0 {
			turn := turns.Turns[0]
			if parentReqID == "" || turn.RequestID != parentReqID {
				if st := strings.TrimSpace(turn.StatusText); st != "" {
					lastStatus = st
				}
				if turn.Aborted {
					return tools.LocalAgentResult{}, fmt.Errorf("local agent turn aborted (conversation_id=%s)", convID)
				}
				if strings.TrimSpace(turn.ModelText) != "" {
					switch turn.CompletenessState {
					case proto.CompletenessComplete:
						return tools.LocalAgentResult{
							ConversationID: convID,
							Text:           turn.ModelText,
							StatusText:     lastStatus,
						}, nil
					case proto.CompletenessPartial:
						lastText = turn.ModelText
						textStableSince = time.Time{}
					default:
						if turn.ModelText != lastText || textStableSince.IsZero() {
							lastText = turn.ModelText
							textStableSince = time.Now()
							if settleDelay == 0 {
								return tools.LocalAgentResult{
									ConversationID: convID,
									Text:           turn.ModelText,
									StatusText:     lastStatus,
								}, nil
							}
						} else if time.Since(textStableSince) >= settleDelay {
							return tools.LocalAgentResult{
								ConversationID: convID,
								Text:           turn.ModelText,
								StatusText:     lastStatus,
							}, nil
						}
					}
				}
			}
		}

		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return tools.LocalAgentResult{
					ConversationID: convID,
					Text:           lastText,
					StatusText:     lastStatus,
					TimedOut:       true,
					StillRunning:   true,
				}, nil
			}
			return tools.LocalAgentResult{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func (d *Daemon) runLocalAgentTask(ctx context.Context, req tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
	d.cfgMu.RLock()
	remoteEnabled := d.cfg.IsRemoteEnabled()
	deviceID := strings.TrimSpace(d.cfg.DeviceID)
	deviceName := d.cfg.DeviceName
	d.cfgMu.RUnlock()

	if !remoteEnabled {
		return tools.LocalAgentResult{}, fmt.Errorf("remote control is disabled")
	}
	if deviceID == "" {
		return tools.LocalAgentResult{}, fmt.Errorf("device id is not configured")
	}
	if d.robinCli == nil && d.streamQueryFn == nil && d.listTurnsFn == nil {
		return tools.LocalAgentResult{}, fmt.Errorf("robin client is unavailable")
	}
	convID := strings.TrimSpace(req.ConversationID)
	prompt := strings.TrimSpace(req.Prompt)
	if convID != "" && !d.isKnownSubagent(convID) {
		return tools.LocalAgentResult{}, fmt.Errorf("conversation_id %q is not a known delegated subagent session", convID)
	}
	proactiveStarted := false
	recordedConvID := ""
	lastConvID := convID
	lastText := ""
	var lastState int32
	lastStatusText := ""
	attachChild := func(cid string) {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			return
		}
		lastConvID = cid
		if d.executor != nil {
			d.executor.MarkDelegatedSession(cid)
		}
		if !proactiveStarted {
			proactiveStarted = true
			d.EnsureProactiveSession(cid)
		}
		if recordedConvID != cid {
			recordedConvID = cid
			d.recordSubagent(req.ParentSessionID, cid, req.Title)
		}
	}
	if convID != "" {
		attachChild(convID)
		if prompt == "" {
			return d.recoverLocalAgentTurn(ctx, convID, "", "", "")
		}
	}
	params := proto.ChatQueryParams{
		ConversationID:       convID,
		Text:                 prompt,
		AgentTask:            true,
		TargetDeviceID:       deviceID,
		TargetDeviceName:     deviceName,
		TargetIsLocalSession: true,
	}
	if convID != "" {
		if turns, err := d.doListConversationTurns(ctx, convID, 1, ""); err == nil && turns != nil && len(turns.Turns) > 0 {
			params.ParentRequestID = turns.Turns[0].RequestID
			params.ParentResponseID = turns.Turns[0].ResponseID
		}
	}
	final, err := d.doStreamQuery(ctx, params, func(chunk proto.ChatStreamChunk) error {
		attachChild(chunk.ConversationID)
		if chunk.Text != "" {
			lastText = chunk.Text
		}
		if chunk.CompletenessState != 0 {
			lastState = chunk.CompletenessState
		}
		if chunk.StatusText != "" {
			lastStatusText = chunk.StatusText
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && lastConvID != "" {
			return tools.LocalAgentResult{
				ConversationID: lastConvID,
				Text:           lastText,
				StatusText:     lastStatusText,
				TimedOut:       true,
				StillRunning:   true,
			}, nil
		}
		if isLocalAgentStreamEOF(err) && lastConvID != "" && ctx.Err() == nil {
			return d.recoverLocalAgentTurn(ctx, lastConvID, params.ParentRequestID, lastText, lastStatusText)
		}
		return tools.LocalAgentResult{}, err
	}
	if final != nil {
		attachChild(final.ConversationID)
		if final.Text != "" {
			lastText = final.Text
		}
		if final.CompletenessState != 0 {
			lastState = final.CompletenessState
		}
		if final.StatusText != "" {
			lastStatusText = final.StatusText
		}
	}
	incomplete := strings.TrimSpace(lastText) == "" || lastState == proto.CompletenessPartial
	if incomplete && lastConvID != "" {
		if ctx.Err() != nil {
			return tools.LocalAgentResult{
				ConversationID: lastConvID,
				Text:           lastText,
				StatusText:     lastStatusText,
				TimedOut:       errors.Is(ctx.Err(), context.DeadlineExceeded),
				StillRunning:   true,
			}, nil
		}
		return d.recoverLocalAgentTurn(ctx, lastConvID, params.ParentRequestID, lastText, lastStatusText)
	}
	return tools.LocalAgentResult{
		ConversationID: lastConvID,
		Text:           lastText,
		StatusText:     lastStatusText,
	}, nil
}

func (d *Daemon) runSessionLoop(parentCtx, sessionCtx context.Context, routingKey string, entry *sessionEntry, initialToken string, proactive bool) {
	hooks := robin.SessionHooks{
		Proactive: proactive,
		OnToolCallStart: func() {
			d.sessionMu.Lock()
			if !entry.hadToolCall {
				// 초기 핸드셰이크 중 보류된 동일 턴 WakeUp은 첫 도구 호출 시작으로 이미 처리되었으므로 소거한다.
				entry.pendingWakeUp = false
				entry.pendingToken = ""
			}
			entry.activitySeq++
			entry.hadToolCall = true
			entry.inToolCall = true
			entry.turnActive = true
			entry.isIdle = false
			entry.idleSince = time.Time{}
			entry.stopHintWatchdogLocked()
			d.sessionMu.Unlock()
		},
		OnToolCallEnd: func() {
			d.sessionMu.Lock()
			entry.inToolCall = false
			d.sessionMu.Unlock()
		},
		OnIdle: func(idle bool) {
			d.sessionMu.Lock()
			entry.isIdle = idle
			if idle {
				entry.turnActive = false
				entry.idleSince = time.Now()
			} else {
				entry.idleSince = time.Time{}
				entry.stopHintWatchdogLocked()
			}
			d.sessionMu.Unlock()
		},
		OnToolEvent: func(ev robin.ToolExecEvent) {
			d.recordToolEvent(ev)
		},
		RefreshCh: entry.refreshCh,
	}

	currentToken := initialToken
	for {
		err := d.runSession(sessionCtx, routingKey, currentToken, hooks)
		d.sessionMu.Lock()
		hadToolCall := entry.hadToolCall
		resumePending := entry.pendingWakeUp && parentCtx.Err() == nil && sessionCtx.Err() == nil
		nextToken := entry.pendingToken
		if resumePending {
			entry.pendingWakeUp = false
			entry.pendingToken = ""
			entry.startedAt = time.Now()
			if nextToken != "" {
				entry.routingToken = nextToken
			}
		}
		d.sessionMu.Unlock()

		if err != nil {
			if currentToken == "" && !hadToolCall {
				fmt.Printf("[daemon] 대화방 힌트 세션 종료 (routing_key=%s): %v\n", routingKey, err)
			} else {
				fmt.Printf("[daemon] 원격 도구 세션 오류 (routing_key=%s): %v\n", routingKey, err)
			}
		}
		if !resumePending {
			if hadToolCall {
				if err != nil {
					tools.NotifyDesktop("Gemini 원격 작업 오류", "원격 도구 실행 중 오류가 발생했습니다.")
				} else {
					tools.NotifyDesktop("Gemini 원격 작업 완료", "원격 도구 실행이 완료되었습니다.")
				}
				d.notifyStatusChanged("conversations_updated")
			}
			return
		}
		fmt.Printf("[daemon] 보류된 후속 WakeUp 승계 실행 (routing_key=%s, seq=%d)\n", routingKey, entry.id)
		currentToken = nextToken
	}
}

// notifyDesktop은 notify-send가 설치된 리눅스 데스크톱 환경에 비동기 알림을 표시한다.

const (
	defaultHintRecoveryDelay    = 2 * time.Second
	defaultHintRecoveryMinIdle  = 5 * time.Second
	defaultHintRecoveryCooldown = 30 * time.Second
)

func (d *Daemon) getHintRecoveryDelay() time.Duration {
	if d.hintRecoveryDelay > 0 {
		return d.hintRecoveryDelay
	}
	return defaultHintRecoveryDelay
}

func (d *Daemon) getHintRecoveryMinIdle() time.Duration {
	if d.hintRecoveryMinIdle > 0 {
		return d.hintRecoveryMinIdle
	}
	return defaultHintRecoveryMinIdle
}

func (d *Daemon) getHintRecoveryCooldown() time.Duration {
	if d.hintRecoveryCooldown > 0 {
		return d.hintRecoveryCooldown
	}
	return defaultHintRecoveryCooldown
}

// armIdleHintWatchdogLocked는 유휴 상태 세션에서 ClientSync 대화방 힌트가 도착했을 때,
// 짧은 유예 시간 내에 도구 호출이 전혀 오지 않으면 유령 스트림으로 간주해 정상 갱신을 요청한다.
func (d *Daemon) armIdleHintWatchdogLocked(routingKey string, entry *sessionEntry) {
	if entry == nil || !entry.isIdle || entry.inToolCall || entry.refreshCh == nil {
		return
	}
	if entry.hintWatchdogActive {
		return
	}
	now := time.Now()
	if !entry.idleSince.IsZero() && now.Sub(entry.idleSince) < d.getHintRecoveryMinIdle() {
		return
	}
	if !entry.lastHintRecoveryAt.IsZero() && now.Sub(entry.lastHintRecoveryAt) < d.getHintRecoveryCooldown() {
		return
	}

	delay := d.getHintRecoveryDelay()
	snapshotSeq := entry.activitySeq
	entryID := entry.id
	entry.hintWatchdogActive = true
	entry.hintWatchdogTimer = time.AfterFunc(delay, func() {
		d.sessionMu.Lock()
		cur, exists := d.activeSessions[routingKey]
		if !exists || cur == nil || cur.id != entryID {
			d.sessionMu.Unlock()
			return
		}
		cur.hintWatchdogActive = false
		cur.hintWatchdogTimer = nil
		if !cur.isIdle || cur.inToolCall || cur.activitySeq != snapshotSeq {
			d.sessionMu.Unlock()
			return
		}
		cur.lastHintRecoveryAt = time.Now()
		refreshCh := cur.refreshCh
		d.sessionMu.Unlock()

		fmt.Printf("[daemon] 유휴 스트림에서 ClientSync 힌트 후 %v 무응답 -> 스트림 갱신 요청 (routing_key=%s, seq=%d)\n", delay, routingKey, entryID)
		select {
		case refreshCh <- struct{}{}:
		default:
		}
	})
}

func (d *Daemon) tryStartSessionFromHint(parent context.Context, routingKey string) (context.Context, *sessionEntry, bool) {
	d.sessionMu.Lock()
	defer d.sessionMu.Unlock()
	if prev, exists := d.activeSessions[routingKey]; exists && prev != nil {
		d.armIdleHintWatchdogLocked(routingKey, prev)
		return nil, nil, false
	}
	now := time.Now()
	if len(d.lastHintProbe) > 64 {
		for k, ts := range d.lastHintProbe {
			if now.Sub(ts) > time.Minute {
				delete(d.lastHintProbe, k)
			}
		}
	}
	if last, ok := d.lastHintProbe[routingKey]; ok && now.Sub(last) < 3*time.Second {
		return nil, nil, false
	}
	d.lastHintProbe[routingKey] = now
	seq := d.sessionSeq.Add(1)
	sessionCtx, cancel := context.WithCancel(parent)
	entry := &sessionEntry{
		id:        seq,
		cancel:    cancel,
		refreshCh: make(chan struct{}, 1),
		startedAt: time.Now(),
	}
	d.activeSessions[routingKey] = entry
	return sessionCtx, entry, true
}

func (d *Daemon) acquireWakeUpSession(parent context.Context, routingKey, routingToken string) (context.Context, *sessionEntry, bool) {
	d.sessionMu.Lock()
	defer d.sessionMu.Unlock()
	if prev, exists := d.activeSessions[routingKey]; exists && prev != nil {
		// 멀티턴 유휴 대기 중이거나 15초 이상 응답 없는 무토큰 세션일 때만 기존 세션을 교체한다.
		// 초기 핸드셰이크/도구 실행 중인 세션을 덮어쓰면 서버가 첫 스트림으로 보낸 첫 턴 도구 호출이 유실된다.
		shouldReplace := prev.isIdle || (!prev.inToolCall && !prev.hadToolCall && prev.routingToken == "" && routingToken != "" && time.Since(prev.startedAt) >= 15*time.Second)
		if !shouldReplace {
			prev.pendingWakeUp = true
			if routingToken != "" {
				prev.pendingToken = routingToken
			}
			fmt.Printf("[daemon] 활성/핸드셰이크 세션 보호 -> 후속 WakeUp 보류 (routing_key=%s, seq=%d, idle=%v)\n", routingKey, prev.id, prev.isIdle)
			return nil, nil, false
		}
		fmt.Printf("[daemon] 유휴 대기 스트림 교체 -> 새 WakeUp 세션 시작 (routing_key=%s, prev_seq=%d)\n", routingKey, prev.id)
		prev.stopHintWatchdogLocked()
		prev.cancel()
	}
	seq := d.sessionSeq.Add(1)
	sessionCtx, cancel := context.WithCancel(parent)
	entry := &sessionEntry{
		id:           seq,
		cancel:       cancel,
		refreshCh:    make(chan struct{}, 1),
		startedAt:    time.Now(),
		routingToken: routingToken,
	}
	d.activeSessions[routingKey] = entry
	return sessionCtx, entry, true
}

func (d *Daemon) releaseSession(routingKey string, seq uint64) {
	released := false
	d.sessionMu.Lock()
	if cur, exists := d.activeSessions[routingKey]; exists && cur.id == seq {
		cur.stopHintWatchdogLocked()
		cur.cancel()
		delete(d.activeSessions, routingKey)
		released = true
	}
	d.sessionMu.Unlock()
	if released {
		d.recordToolEvent(robin.ToolExecEvent{
			SessionID:     routingKey,
			ToolName:      "remote_session",
			Phase:         "session_ended",
			TimestampUnix: time.Now().Unix(),
		})
	}
}

// escapeSystemdQuotedValue는 systemd 유닛의 큰따옴표("...") 값 내부에서
// 백슬래시(\), 큰따옴표("), 지정자(%), 개행 문자를 안전하게 이스케이프한다.
func escapeSystemdQuotedValue(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '%':
			b.WriteString(`%%`)
		case '\r', '\n':
			// 유닛 파일 줄바꿈 인젝션 방지
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func renderSystemdUserServiceUnit(exePath, pathEnv string) string {
	return fmt.Sprintf(`[Unit]
Description=Gemini Remote Control Daemon for Linux (macOS Gemini.app compatible)
After=network-online.target graphical-session.target
Wants=network-online.target

[Service]
Type=simple
ExecStart="%s" serve
Restart=always
RestartSec=5
Environment="PATH=%s"

[Install]
WantedBy=default.target
`, escapeSystemdQuotedValue(exePath), escapeSystemdQuotedValue(pathEnv))
}

// InstallSystemdUserService는 ~/.config/systemd/user/gemini-remote.service 유닛을 생성하고 활성화한다.
func InstallSystemdUserService() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", err
	}
	exePath, err = filepath.EvalSymlinks(exePath)
	if err != nil {
		return "", err
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return "", err
	}
	unitPath := filepath.Join(unitDir, "gemini-remote.service")

	unitContent := renderSystemdUserServiceUnit(exePath, os.Getenv("PATH"))

	if err := os.WriteFile(unitPath, []byte(unitContent), 0o644); err != nil {
		return "", err
	}

	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	if out, err := exec.Command("systemctl", "--user", "enable", "--now", "gemini-remote.service").CombinedOutput(); err != nil {
		return unitPath, fmt.Errorf("유닛 파일 생성 완료(%s), systemctl 활성화 경고: %v (%s)", unitPath, err, string(out))
	}
	return unitPath, nil
}

// UninstallSystemdUserService는 systemd 사용자 서비스를 중지하고 제거한다.
func UninstallSystemdUserService() error {
	_ = exec.Command("systemctl", "--user", "disable", "--now", "gemini-remote.service").Run()
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", "gemini-remote.service")
	_ = os.Remove(unitPath)
	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	return nil
}

// StatusSystemdUserService는 systemd 사용자 서비스 상태를 반환한다.
func StatusSystemdUserService() (string, error) {
	out, err := exec.Command("systemctl", "--user", "status", "--no-pager", "gemini-remote.service").CombinedOutput()
	return string(out), err
}
