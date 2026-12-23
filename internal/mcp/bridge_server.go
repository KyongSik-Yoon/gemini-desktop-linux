package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
)

const (
	bridgeDefaultProtocolVersion = "2024-11-05"
	bridgeServerName             = "gemini-remote"
	bridgeServerVersion          = "1.4.0"

	// 첫 gemini_remote_run은 20~25초 내 일반 작업을 단일 턴으로 끝내고(장기 작업은 20~25초 사이 첫 브리핑),
	// 후속 gemini_remote_wait는 변화가 있을 때 45초, 변화가 없을 때 최대 75초까지 대기해
	// 불필요한 agy 턴 왕복을 줄이면서 3분 MCP 타임아웃을 안전하게 회피한다.
	bridgeDefaultRunWaitDuration     = 25 * time.Second
	bridgeRunEarlyReturnMinWait      = 20 * time.Second
	bridgeDefaultWaitDuration        = 45 * time.Second
	bridgeWaitIdleMaxDuration        = 75 * time.Second
	bridgeMaxWaitDuration            = 150 * time.Second
	bridgeMaxCompletedJobs           = 64
	bridgeDefaultRecoveryInterval    = 10 * time.Second
	bridgeSSEFallbackInterval        = 60 * time.Second
	bridgeDefaultRecoveryIdleTimeout = 15 * time.Minute
	bridgeDefaultRecoveryMaxWait     = 2 * time.Hour
	bridgeDefaultRecoverySettleDelay = 4 * time.Second
	bridgeProgressThrottle           = 1500 * time.Millisecond
	bridgeLiveStatusThrottle         = 1 * time.Second
	bridgeLiveStatusHeartbeat        = 15 * time.Second
	bridgeLiveStatusStaleTTL         = 2 * time.Minute
	bridgeDefaultDaemonSubTimeout    = 2 * time.Second
	bridgeDefaultLocalDaemonTimeout  = 500 * time.Millisecond
	bridgeMaxStreamedTextBytes       = 4 * 1024 * 1024
	bridgeMaxThoughtsBytes           = 256 * 1024
	bridgeMaxActivities              = 256
	bridgeMaxDaemonMCPDetails        = 256
)

// BridgeBackend abstracts the RobinService operations used by the MCP bridge server.
type BridgeBackend interface {
	GetUserStatus(ctx context.Context) (*proto.UserStatusResult, error)
	GetUsageInfo(ctx context.Context) (*proto.UsageInfo, error)
	ListDevices(ctx context.Context) ([]proto.RegisteredDeviceSummary, error)
	ListConversationTurns(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error)
	StreamQuery(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error)
}

// ResolveModel matches a model by ID, display title, or case-insensitive substring.
func ResolveModel(models []proto.BardModeOption, query string) (proto.BardModeOption, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return proto.BardModeOption{}, false
	}
	lowerQ := strings.ToLower(q)

	for _, m := range models {
		if strings.EqualFold(m.ID, q) {
			return m, true
		}
	}
	for _, m := range models {
		if strings.EqualFold(m.TitleForPicker, q) || strings.EqualFold(m.Title, q) || strings.EqualFold(m.ModeName, q) {
			return m, true
		}
	}
	for _, m := range models {
		if strings.Contains(strings.ToLower(m.ID), lowerQ) ||
			strings.Contains(strings.ToLower(m.TitleForPicker), lowerQ) ||
			strings.Contains(strings.ToLower(m.Title), lowerQ) {
			return m, true
		}
	}
	return proto.BardModeOption{}, false
}

type bridgeJobStatus string

const (
	bridgeJobRunning   bridgeJobStatus = "running"
	bridgeJobCompleted bridgeJobStatus = "completed"
	bridgeJobFailed    bridgeJobStatus = "failed"
	bridgeJobCancelled bridgeJobStatus = "cancelled"
)

type progressUpdate struct {
	Progress int
	Message  string
}

type daemonToolEvent struct {
	SessionID string `json:"session_id"`
	CallID    string `json:"call_id,omitempty"`
	ToolName  string `json:"tool_name"`
	ArgsBrief string `json:"args_brief,omitempty"`
	Phase     string `json:"phase"`
	Error     string `json:"error,omitempty"`
}

type bridgeJob struct {
	mu               sync.Mutex
	id               string
	clientConvID     string
	startedAt        time.Time
	lastActivityAt   time.Time
	finishedAt       time.Time
	status           bridgeJobStatus
	phase            string
	agentTask        bool
	conversationID   string
	modelAttr        string
	targetDevice     string
	statusText       string
	liveTool              string
	lastTool              string
	daemonMCPDetails      []string
	localSession          bool // 이 PC의 데몬이 도구 호출을 받을 준비를 마친 작업
	daemonObservedSession bool
	daemonReceivedCallIDs map[string]struct{}
	daemonCallsLost       bool // 도착한 호출 가운데 기록하지 못한 것이 있을 수 있음
	thoughts              strings.Builder
	streamedText          strings.Builder
	seenTools             map[string]int
	activities            []proto.RemoteToolActivity
	lastProgressMsg  string
	lastSnapshotKey  string
	progressEmitSeq  int
	progressSeq      uint64
	progressSubs     map[uint64]chan progressUpdate
	pendingLive      bool
	pendingLiveForce bool
	finalResult      bridgeToolCallResult
	errText          string
	done             chan struct{}
	cancel           context.CancelFunc
}

func truncateUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func truncateUTF8Suffix(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func (j *bridgeJob) appendStreamedTextLocked(s string) {
	if s == "" {
		return
	}
	rem := bridgeMaxStreamedTextBytes - j.streamedText.Len()
	if rem <= 0 {
		return
	}
	if len(s) > rem {
		s = truncateUTF8Prefix(s, rem)
	}
	j.streamedText.WriteString(s)
}

func (j *bridgeJob) setStreamedTextLocked(s string) {
	j.streamedText.Reset()
	if s == "" {
		return
	}
	if len(s) > bridgeMaxStreamedTextBytes {
		s = truncateUTF8Prefix(s, bridgeMaxStreamedTextBytes)
	}
	j.streamedText.WriteString(s)
}

func (j *bridgeJob) appendThoughtsLocked(s string) {
	if s == "" {
		return
	}
	if j.thoughts.Len()+len(s) <= bridgeMaxThoughtsBytes {
		j.thoughts.WriteString(s)
		return
	}
	combined := j.thoughts.String() + s
	j.thoughts.Reset()
	j.thoughts.WriteString(truncateUTF8Suffix(combined, bridgeMaxThoughtsBytes))
}

func (j *bridgeJob) setThoughtsLocked(s string) {
	j.thoughts.Reset()
	if s == "" {
		return
	}
	j.thoughts.WriteString(truncateUTF8Suffix(s, bridgeMaxThoughtsBytes))
}

func (j *bridgeJob) takePendingLiveSnapshotLocked(now time.Time) (liveStatusSnapshot, bool, bool) {
	if !j.pendingLive {
		return liveStatusSnapshot{}, false, false
	}
	force := j.pendingLiveForce
	j.pendingLive = false
	j.pendingLiveForce = false
	return j.liveStatusSnapshotLocked(now), force, true
}

const policyBlockedNotice = "기기 권한 문제가 아니라 Google 서버 정책 차단(PC 미도착) — 스크린샷 원문 제외 또는 대상 파일 경로·내용 명시 후 재시도"

func formatActivityBase(a proto.RemoteToolActivity) string {
	detail := strings.TrimSpace(a.Explanation)
	if detail == "" {
		detail = strings.TrimSpace(a.Summary)
	}
	name := strings.TrimSpace(a.Name)
	if name == "" && a.ToolName != "" {
		name = a.ToolName
	}
	if detail != "" && name != "" {
		return fmt.Sprintf("%s(%s)", name, detail)
	}
	if name != "" {
		return name
	}
	return detail
}

func formatActivity(a proto.RemoteToolActivity) string {
	base := formatActivityBase(a)
	if base == "" {
		return ""
	}
	if a.PolicyBlocked {
		return "[정책 차단] " + base
	}
	return base
}

func collectPolicyBlockedActivities(acts []proto.RemoteToolActivity) []string {
	var blocked []string
	for _, a := range acts {
		if !a.PolicyBlocked {
			continue
		}
		if label := formatActivityBase(a); label != "" {
			blocked = append(blocked, label)
		}
	}
	return blocked
}

func tailRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return "..." + strings.TrimSpace(string(r[len(r)-maxRunes:]))
}

func (j *bridgeJob) subscribeProgress() (uint64, <-chan progressUpdate) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.progressSubs == nil {
		j.progressSubs = make(map[uint64]chan progressUpdate)
	}
	j.progressSeq++
	id := j.progressSeq
	ch := make(chan progressUpdate, 1)
	j.progressSubs[id] = ch
	return id, ch
}

func (j *bridgeJob) unsubscribeProgress(id uint64) {
	j.mu.Lock()
	delete(j.progressSubs, id)
	j.mu.Unlock()
}

func (j *bridgeJob) emitProgressLocked(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" || msg == j.lastProgressMsg {
		return
	}
	j.lastProgressMsg = msg
	j.progressEmitSeq++
	upd := progressUpdate{
		Progress: j.progressEmitSeq,
		Message:  msg,
	}
	for _, ch := range j.progressSubs {
		select {
		case ch <- upd:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- upd:
			default:
			}
		}
	}
	j.pendingLive = true
	if j.progressEmitSeq == 1 {
		j.pendingLiveForce = true
	}
}

func (j *bridgeJob) hasBriefingLocked() bool {
	return strings.TrimSpace(j.statusText) != "" ||
		strings.TrimSpace(j.liveTool) != "" ||
		strings.TrimSpace(j.lastTool) != "" ||
		len(j.activities) > 0
}

func (j *bridgeJob) briefingKeyLocked() string {
	lastAct := ""
	if n := len(j.activities); n > 0 {
		lastAct = formatActivity(j.activities[n-1])
	}
	return fmt.Sprintf("%s|%s|%s|%s|%d|%s",
		j.phase,
		strings.TrimSpace(j.statusText),
		strings.TrimSpace(j.liveTool),
		strings.TrimSpace(j.lastTool),
		len(j.activities),
		lastAct,
	)
}

func (j *bridgeJob) liveSummaryLocked() string {
	if s := strings.TrimSpace(j.liveTool); s != "" {
		return s
	}
	if s := strings.TrimSpace(j.statusText); s != "" {
		return s
	}
	if n := len(j.activities); n > 0 {
		if s := formatActivity(j.activities[n-1]); s != "" {
			return s
		}
	}
	if s := strings.TrimSpace(j.lastTool); s != "" {
		return s
	}
	if s := tailRunes(j.thoughts.String(), 80); s != "" {
		return "사고 중: " + s
	}
	if j.phase == "recovering" {
		return "원격 응답 회수 중"
	}
	return "원격 작업 실행 중"
}

func (j *bridgeJob) appendActivitiesLocked(acts []proto.RemoteToolActivity) bool {
	if j.seenTools == nil {
		j.seenTools = make(map[string]int)
	}
	changed := false
	for _, a := range acts {
		if a.Name == "" && a.Explanation == "" && a.Summary == "" {
			continue
		}
		key := a.ID
		if key == "" {
			key = a.Name + "|" + a.Summary + "|" + a.Explanation
		}
		if idx, ok := j.seenTools[key]; ok {
			prev := j.activities[idx]
			if prev.Explanation == "" && a.Explanation != "" {
				j.activities[idx].Explanation = a.Explanation
				changed = true
			}
			if prev.Summary == "" && a.Summary != "" {
				j.activities[idx].Summary = a.Summary
				changed = true
			}
			if prev.Namespace == "" && a.Namespace != "" {
				j.activities[idx].Namespace = a.Namespace
				changed = true
			}
			if prev.ToolName == "" && a.ToolName != "" {
				j.activities[idx].ToolName = a.ToolName
				changed = true
			}
			if !prev.PolicyBlocked && a.PolicyBlocked {
				j.activities[idx].PolicyBlocked = true
				changed = true
			}
			continue
		}
		if len(j.activities) >= bridgeMaxActivities {
			continue
		}
		j.seenTools[key] = len(j.activities)
		j.activities = append(j.activities, a)
		changed = true
	}
	if changed {
		j.enrichMCPActivitiesLocked()
		j.lastActivityAt = time.Now()
		if len(j.activities) > 0 {
			j.emitProgressLocked(formatActivity(j.activities[len(j.activities)-1]))
		}
	}
	return changed
}

// enrichMCPActivitiesLocked는 서버가 상세 설명 없이 "Running MCP tool"로만 보고한 항목에
// 로컬 데몬 SSE에서 수집한 구체 MCP 도구명(예: git/git_show)을 순서대로 매칭해 보강한다.
func (j *bridgeJob) enrichMCPActivitiesLocked() {
	if len(j.daemonMCPDetails) == 0 {
		return
	}
	detailIdx := 0
	for i := range j.activities {
		if j.activities[i].Name != "Running MCP tool" {
			continue
		}
		if detailIdx < len(j.daemonMCPDetails) {
			if j.activities[i].Explanation == "" && j.activities[i].Summary == "" {
				j.activities[i].Summary = j.daemonMCPDetails[detailIdx]
			}
			detailIdx++
		}
	}
}

// annotatePolicyBlockedLocked는 이 PC로 보낸 작업에서 PC에 도착하지 않은 client 도구 호출을 표시한다.
// 도착 기록이 온전하지 않으면 도착한 호출까지 차단으로 보이므로 판단하지 않는다.
func (j *bridgeJob) annotatePolicyBlockedLocked() {
	if !j.localSession || !j.daemonObservedSession || j.daemonCallsLost {
		return
	}
	for i := range j.activities {
		if !j.activities[i].CanCheckArrival() {
			continue
		}
		if _, received := j.daemonReceivedCallIDs[j.activities[i].ID]; !received {
			j.activities[i].PolicyBlocked = true
		}
	}
}

func (j *bridgeJob) recordDaemonEventLocked(ev daemonToolEvent) {
	now := time.Now()
	switch ev.Phase {
	case "session_connected", "started", "finished", "error", "turn_completed":
		j.daemonObservedSession = true
		if callID := strings.TrimSpace(ev.CallID); callID != "" {
			if j.daemonReceivedCallIDs == nil {
				j.daemonReceivedCallIDs = make(map[string]struct{})
			}
			if len(j.daemonReceivedCallIDs) < bridgeMaxActivities {
				j.daemonReceivedCallIDs[callID] = struct{}{}
			} else if _, seen := j.daemonReceivedCallIDs[callID]; !seen {
				j.daemonCallsLost = true
			}
		}
	}
	switch ev.Phase {
	case "started":
		if ev.ToolName == "" || ev.ToolName == "list_mcp" || ev.ToolName == "remote_session" {
			return
		}
		label := ev.ToolName
		if ev.ArgsBrief != "" {
			label = fmt.Sprintf("%s: %s", ev.ToolName, ev.ArgsBrief)
		}
		j.liveTool = label
		j.lastTool = label
		if ev.ToolName == "execute_mcp" && ev.ArgsBrief != "" && len(j.daemonMCPDetails) < bridgeMaxDaemonMCPDetails {
			j.daemonMCPDetails = append(j.daemonMCPDetails, ev.ArgsBrief)
			j.enrichMCPActivitiesLocked()
		}
		j.lastActivityAt = now
		j.emitProgressLocked("실행 중: " + label)
	case "finished", "error":
		if ev.ToolName == "" || ev.ToolName == "list_mcp" || ev.ToolName == "remote_session" {
			return
		}
		if ev.ArgsBrief != "" {
			j.lastTool = fmt.Sprintf("%s: %s", ev.ToolName, ev.ArgsBrief)
		} else {
			j.lastTool = ev.ToolName
		}
		j.liveTool = ""
		j.lastActivityAt = now
		if ev.Phase == "error" && ev.Error != "" {
			j.emitProgressLocked(fmt.Sprintf("도구 오류(%s): %s", ev.ToolName, ev.Error))
		}
	case "turn_completed":
		j.liveTool = ""
		j.lastActivityAt = now
		j.emitProgressLocked("도구 실행 완료, 최종 응답 정리 중")
	case "session_ended":
		j.liveTool = ""
		j.lastActivityAt = now
	}
}

func (j *bridgeJob) snapshotRunning(now time.Time) bridgeToolCallResult {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.enrichMCPActivitiesLocked()
	j.lastSnapshotKey = j.briefingKeyLocked()

	elapsed := int(now.Sub(j.startedAt).Seconds())
	if elapsed < 0 {
		elapsed = 0
	}
	lastActSec := 0
	if !j.lastActivityAt.IsZero() {
		lastActSec = int(now.Sub(j.lastActivityAt).Seconds())
		if lastActSec < 0 {
			lastActSec = 0
		}
	}
	recent := make([]string, 0, min(len(j.activities), 5))
	startIdx := 0
	if len(j.activities) > 5 {
		startIdx = len(j.activities) - 5
	}
	for _, a := range j.activities[startIdx:] {
		if formatted := formatActivity(a); formatted != "" {
			recent = append(recent, formatted)
		}
	}

	payload := map[string]any{
		"status":                    string(bridgeJobRunning),
		"job_id":                    j.id,
		"phase":                     j.phase,
		"elapsed_seconds":           elapsed,
		"last_activity_seconds_ago": lastActSec,
		"partial_chars":             j.streamedText.Len(),
		"tools_count":               len(j.activities),
		"message":                   fmt.Sprintf("작업이 백그라운드에서 계속 실행 중입니다. 완료될 때까지 gemini_remote_wait(job_id=%q)를 호출해 이어서 대기하세요.", j.id),
	}
	if j.conversationID != "" {
		payload["conversation_id"] = j.conversationID
	}
	if j.modelAttr != "" {
		payload["model"] = j.modelAttr
	}
	if j.targetDevice != "" && j.agentTask {
		payload["device"] = j.targetDevice
	}
	if j.statusText != "" {
		payload["status_text"] = j.statusText
	}
	if j.liveTool != "" {
		payload["live_tool"] = j.liveTool
	}
	if j.lastTool != "" && j.lastTool != j.liveTool {
		payload["last_tool"] = j.lastTool
	}
	if thoughtsTail := tailRunes(j.thoughts.String(), 400); thoughtsTail != "" {
		payload["thoughts_tail"] = thoughtsTail
	}
	if len(recent) > 0 {
		payload["recent_tools"] = recent
	}
	if blocked := collectPolicyBlockedActivities(j.activities); len(blocked) > 0 {
		payload["policy_blocked_tools"] = blocked
		payload["policy_blocked_notice"] = policyBlockedNotice
	}
	b, _ := json.MarshalIndent(payload, "", "  ")
	return bridgeTextResult(string(b))
}

type liveStatusSnapshot struct {
	ClientConvID string
	JobID        string
	StartedAt    time.Time
	UpdatedAt    time.Time
	Phase        string
	Summary      string
	ToolsCount   int
}

// BridgeServer is a stdio JSON-RPC 2.0 MCP server delegating to gemini-remote.
type BridgeServer struct {
	backend              BridgeBackend
	loadConfig           func() (*config.Config, error)
	writeMu              sync.Mutex
	logLevel             atomic.Int32 // 0=disabled, 1=debug, 2=info, 3=notice, 4=warning, 5=error
	defaultRunWait       time.Duration
	runEarlyMinWait      time.Duration
	defaultWait          time.Duration
	waitIdleMax          time.Duration
	recoveryPollInterval time.Duration
	recoveryIdleTimeout  time.Duration
	recoveryMaxWait      time.Duration
	recoverySettleDelay  time.Duration
	daemonSocketPath     string
	daemonConnectTimeout time.Duration
	daemonHTTPMu         sync.Mutex
	daemonHTTPPath       string
	daemonHTTP           *http.Client
	subscribeHints       func(ctx context.Context, convID string) (<-chan struct{}, func())
	checkLocalDaemon     func(ctx context.Context) bool
	ensureLocalSession   func(ctx context.Context, routingKey string, temporary bool) bool
	getwd                func() (string, error)

	liveStatusMu       sync.Mutex
	liveStatusDir      string
	liveStatusLastSent map[string]time.Time
	liveStatusLastBody map[string]string

	jobsMu   sync.Mutex
	jobs     map[string]*bridgeJob
	jobOrder []string
	jobSeq   atomic.Uint64
}

// Close는 실행 중인 백그라운드 작업을 모두 취소하고 데몬 HTTP 커넥션 풀을 정리한다.
func (s *BridgeServer) Close() {
	s.cancelAllJobs()
	s.daemonHTTPMu.Lock()
	if s.daemonHTTP != nil {
		s.daemonHTTP.CloseIdleConnections()
		s.daemonHTTP = nil
		s.daemonHTTPPath = ""
	}
	s.daemonHTTPMu.Unlock()
}

// DefaultLiveStatusDir는 상태줄·외부 도구가 읽는 실시간 원격 작업 상태 파일 디렉터리를 반환한다.
func DefaultLiveStatusDir() string {
	if base := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); base != "" {
		return filepath.Join(base, "gemini-remote")
	}
	if base, err := os.UserCacheDir(); err == nil && strings.TrimSpace(base) != "" {
		return filepath.Join(base, "gemini-remote")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".cache", "gemini-remote")
	}
	return ""
}

// SetLiveStatusDir는 실시간 상태 파일 기록 디렉터리를 설정하고 잔여 stale 파일을 정리한다(빈 문자열이면 비활성).
func (s *BridgeServer) SetLiveStatusDir(dir string) {
	clean := strings.TrimSpace(dir)
	s.liveStatusMu.Lock()
	s.liveStatusDir = clean
	if clean != "" {
		s.cleanupStaleLiveStatusFilesLocked(time.Now())
	}
	s.liveStatusMu.Unlock()
}

func (s *BridgeServer) cleanupStaleLiveStatusFilesLocked(now time.Time) {
	if s.liveStatusDir == "" {
		return
	}
	entries, err := os.ReadDir(s.liveStatusDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		full := filepath.Join(s.liveStatusDir, name)
		if strings.HasSuffix(name, ".tmp") && strings.Contains(name, "mcp-live-status") {
			_ = os.Remove(full)
			continue
		}
		if strings.HasPrefix(name, "mcp-live-status") && strings.HasSuffix(name, ".txt") {
			if info, ierr := ent.Info(); ierr == nil && now.Sub(info.ModTime()) > bridgeLiveStatusStaleTTL {
				_ = os.Remove(full)
			}
		}
	}
}

// NewBridgeServer creates an MCP BridgeServer backed by the given BridgeBackend and config loader.
func NewBridgeServer(backend BridgeBackend, loadConfig func() (*config.Config, error)) *BridgeServer {
	if loadConfig == nil {
		loadConfig = config.LoadOrInit
	}
	sockPath, _ := config.SocketPath()
	return &BridgeServer{
		backend:              backend,
		loadConfig:           loadConfig,
		runEarlyMinWait:      bridgeRunEarlyReturnMinWait,
		defaultWait:          bridgeDefaultWaitDuration,
		waitIdleMax:          bridgeWaitIdleMaxDuration,
		recoveryPollInterval: bridgeDefaultRecoveryInterval,
		recoveryIdleTimeout:  bridgeDefaultRecoveryIdleTimeout,
		recoveryMaxWait:      bridgeDefaultRecoveryMaxWait,
		recoverySettleDelay:  bridgeDefaultRecoverySettleDelay,
		daemonSocketPath:     sockPath,
		liveStatusLastSent:   make(map[string]time.Time),
		liveStatusLastBody:   make(map[string]string),
		jobs:                 make(map[string]*bridgeJob),
		getwd:                os.Getwd,
	}
}

type bridgeRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type bridgeRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type bridgeRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *bridgeRPCError `json:"error,omitempty"`
}

type bridgeRPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type bridgeToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type bridgeToolCallMeta struct {
	ProgressToken  json.RawMessage `json:"progressToken,omitempty"`
	ConversationID string          `json:"antigravity.google/conversation_id,omitempty"`
}

type bridgeToolCallParams struct {
	Name      string              `json:"name"`
	Arguments json.RawMessage     `json:"arguments,omitempty"`
	Meta      *bridgeToolCallMeta `json:"_meta,omitempty"`
}

type bridgeToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type bridgeToolCallResult struct {
	Content []bridgeToolContent `json:"content"`
	IsError bool                `json:"isError,omitempty"`
}

func canonicalRPCID(raw json.RawMessage) string {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || string(b) == "null" {
		return ""
	}
	var v any
	if err := json.Unmarshal(b, &v); err == nil {
		if cb, err := json.Marshal(v); err == nil {
			return string(cb)
		}
	}
	return string(b)
}

type cancelledNotificationParams struct {
	RequestID json.RawMessage `json:"requestId"`
	Reason    string          `json:"reason,omitempty"`
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 requests from r and writes responses to w.
func (s *BridgeServer) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 8<<20)

	serveCtx, serveCancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var writeErrMu sync.Mutex
	var firstWriteErr error
	recordWriteErr := func(err error) {
		if err == nil {
			return
		}
		writeErrMu.Lock()
		if firstWriteErr == nil {
			firstWriteErr = err
		}
		writeErrMu.Unlock()
		serveCancel()
		s.cancelAllJobs()
	}

	var (
		inflightMu sync.Mutex
		inflight   = make(map[string]context.CancelFunc)
	)
	cancelInflight := func(rawID json.RawMessage) {
		key := canonicalRPCID(rawID)
		if key == "" {
			return
		}
		inflightMu.Lock()
		cancel := inflight[key]
		inflightMu.Unlock()
		if cancel != nil {
			cancel()
		}
	}

	// 서버 컨텍스트가 종료되면 남아 있는 백그라운드 작업을 모두 정리한다.
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-serveCtx.Done():
			s.cancelAllJobs()
		case <-stopWatch:
		}
	}()
	defer func() {
		serveCancel()
		s.cancelAllJobs()
		wg.Wait()
		close(stopWatch)
	}()

	emitNotify := func(method string, params any) {
		recordWriteErr(s.writeNotification(w, method, params))
	}

	for sc.Scan() {
		if serveCtx.Err() != nil {
			serveCancel()
			s.cancelAllJobs()
			wg.Wait()
			return serveCtx.Err()
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}

		var req bridgeRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			if werr := s.writeResponse(w, bridgeRPCResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &bridgeRPCError{Code: -32700, Message: fmt.Sprintf("JSON 파싱 오류: %v", err)},
			}); werr != nil {
				recordWriteErr(werr)
				wg.Wait()
				return werr
			}
			continue
		}

		if req.Method == "notifications/cancelled" {
			var cp cancelledNotificationParams
			if len(req.Params) > 0 && json.Unmarshal(req.Params, &cp) == nil {
				cancelInflight(cp.RequestID)
			}
			continue
		}

		// tools/call은 동시 처리해 장기 대기 중에도 ping·wait·cancel·status 호출이 막히지 않게 한다.
		if req.Method == "tools/call" {
			reqCtx, reqCancel := context.WithCancel(serveCtx)
			reqKey := canonicalRPCID(req.ID)
			if reqKey != "" {
				inflightMu.Lock()
				inflight[reqKey] = reqCancel
				inflightMu.Unlock()
			}
			wg.Add(1)
			go func(req bridgeRPCRequest, rctx context.Context, rcancel context.CancelFunc, rkey string) {
				defer func() {
					if rkey != "" {
						inflightMu.Lock()
						delete(inflight, rkey)
						inflightMu.Unlock()
					}
					rcancel()
					wg.Done()
				}()
				resp, send := s.handleRequest(rctx, req, emitNotify)
				if !send {
					return
				}
				recordWriteErr(s.writeResponse(w, resp))
			}(req, reqCtx, reqCancel, reqKey)
			continue
		}

		resp, send := s.handleRequest(serveCtx, req, emitNotify)
		if !send {
			continue
		}
		if err := s.writeResponse(w, resp); err != nil {
			recordWriteErr(err)
			wg.Wait()
			return err
		}
	}
	serveCancel()
	s.cancelAllJobs()
	wg.Wait()
	if err := sc.Err(); err != nil {
		return err
	}
	writeErrMu.Lock()
	defer writeErrMu.Unlock()
	return firstWriteErr
}

func (s *BridgeServer) writeResponse(w io.Writer, resp bridgeRPCResponse) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = w.Write(append(b, '\n'))
	return err
}

func (s *BridgeServer) writeNotification(w io.Writer, method string, params any) error {
	b, err := json.Marshal(bridgeRPCNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = w.Write(append(b, '\n'))
	return err
}

func parseMCPLogLevel(level string) int32 {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return 1
	case "info":
		return 2
	case "notice":
		return 3
	case "warning":
		return 4
	case "error", "critical", "alert", "emergency":
		return 5
	default:
		return 2
	}
}

func (s *BridgeServer) infoLoggingEnabled() bool {
	lvl := s.logLevel.Load()
	return lvl > 0 && lvl <= 2
}

func (s *BridgeServer) handleRequest(ctx context.Context, req bridgeRPCRequest, notify func(method string, params any)) (bridgeRPCResponse, bool) {
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "initialize":
		protoVer := bridgeDefaultProtocolVersion
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) == nil && strings.TrimSpace(p.ProtocolVersion) != "" {
			protoVer = strings.TrimSpace(p.ProtocolVersion)
		}
		return bridgeRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protoVer,
				"capabilities": map[string]any{
					"tools":   map[string]any{},
					"logging": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    bridgeServerName,
					"version": bridgeServerVersion,
				},
			},
		}, true

	case "notifications/initialized", "notifications/cancelled":
		return bridgeRPCResponse{}, false

	case "logging/setLevel":
		var p struct {
			Level string `json:"level"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &p)
		}
		s.logLevel.Store(parseMCPLogLevel(p.Level))
		if isNotification {
			return bridgeRPCResponse{}, false
		}
		return bridgeRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}, true

	case "ping":
		if isNotification {
			return bridgeRPCResponse{}, false
		}
		return bridgeRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}, true

	case "tools/list":
		return bridgeRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": s.toolDefinitions(),
			},
		}, true

	case "tools/call":
		var params bridgeToolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			if isNotification {
				return bridgeRPCResponse{}, false
			}
			return bridgeRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &bridgeRPCError{Code: -32602, Message: fmt.Sprintf("tools/call 인자 파싱 오류: %v", err)},
			}, true
		}
		res := s.callTool(ctx, params, notify)
		if isNotification {
			return bridgeRPCResponse{}, false
		}
		return bridgeRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}, true

	default:
		if isNotification {
			return bridgeRPCResponse{}, false
		}
		return bridgeRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &bridgeRPCError{Code: -32601, Message: fmt.Sprintf("지원하지 않는 메서드: %s", req.Method)},
		}, true
	}
}

func (s *BridgeServer) toolDefinitions() []bridgeToolDef {
	return []bridgeToolDef{
		{
			Name:        "gemini_remote_run",
			Description: "Delegate a task or prompt to the Gemini remote-PC agent/MCP quota. Uses adaptive inline wait (default 20-25s to complete short tasks in one turn or return the first briefing, or explicit wait_seconds up to 150s) and returns status='running' with progress (status_text, live_tool, last_tool, thoughts_tail, recent_tools) and a job_id before MCP client timeouts; continue awaiting with gemini_remote_wait.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"prompt": map[string]any{
						"type":        "string",
						"description": "The prompt or task to execute via gemini-remote.",
					},
					"model": map[string]any{
						"type":        "string",
						"description": "Optional Gemini model ID or display title (from gemini_remote_models). Uses configured default_model when omitted.",
					},
					"thinking_level": map[string]any{
						"type":        "string",
						"enum":        []string{"auto", "low", "medium", "high"},
						"description": "Optional thinking level override (auto, low, medium, high). Uses configured default_thinking_level when omitted.",
					},
					"conversation_id": map[string]any{
						"type":        "string",
						"description": "Optional existing conversation_id to continue a multi-turn session.",
					},
					"device_id": map[string]any{
						"type":        "string",
						"description": "Optional target remote device ID. Defaults to configured default_device_id or the local PC.",
					},
					"agent_task": map[string]any{
						"type":        "boolean",
						"description": "Whether to run in remote-PC agent/MCP mode (FeatureModeJanusRemy). Defaults to configured default_agent_task (true).",
					},
					"temporary": map[string]any{
						"type":        "boolean",
						"description": "Whether to run as a temporary conversation not saved in history.",
					},
					"file_paths": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "Optional local file paths to attach to the prompt.",
					},
					"wait_seconds": map[string]any{
						"type":        "integer",
						"minimum":     0,
						"maximum":     150,
						"description": "Optional fixed seconds to wait inline before returning a running job_id (omit for adaptive 20-25s inline wait, 0 = detach immediately, max 150).",
					},
					"working_directory": map[string]any{
						"type":        "string",
						"description": "Absolute path of the caller's current project/workspace. Pass it so the remote agent runs commands and resolves files there. Must be inside a connected folder. Defaults to the bridge process cwd when that is inside a connected folder.",
					},
					"computer_use": map[string]any{
						"type":        "string",
						"enum":        []string{computerUseAuto, computerUseFast, computerUseNormal},
						"description": "Set this to let Gemini see this computer's screen and use the mouse and keyboard for the prompt. auto follows the user's own setting. fast (about 10-40s, needs the user's API key and costs them a little) handles one self-contained request and cannot be combined with conversation_id, file_paths, model or thinking_level. normal goes through a Gemini chat. The user is asked before an app is used, unless they allowed it; only one task can use the screen at a time.",
					},
				},
				"required": []string{"prompt"},
			},
		},
		{
			Name:        "gemini_remote_wait",
			Description: "Wait for a background gemini_remote_run job to finish. Uses adaptive wait (45s when progress changed, up to 75s when idle and returning immediately on new progress, or explicit wait_seconds up to 150s). Returns the final response when done, or status='running' with status_text, live_tool, last_tool, thoughts_tail, and recent_tools.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"job_id": map[string]any{
						"type":        "string",
						"description": "Background job_id returned by gemini_remote_run.",
					},
					"wait_seconds": map[string]any{
						"type":        "integer",
						"minimum":     0,
						"maximum":     150,
						"description": "Optional fixed seconds to block waiting for completion (omit for adaptive 45-75s wait, 0 = status check only, max 150).",
					},
				},
				"required": []string{"job_id"},
			},
		},
		{
			Name:        "gemini_remote_cancel",
			Description: "Cancel an in-progress background gemini_remote_run job.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"job_id": map[string]any{
						"type":        "string",
						"description": "Background job_id to cancel.",
					},
				},
				"required": []string{"job_id"},
			},
		},
		{
			Name:        "gemini_remote_models",
			Description: "List available Gemini models for the logged-in account along with current gemini-remote MCP bridge default settings.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "gemini_remote_status",
			Description: "Inspect current gemini-remote MCP bridge settings, device identity, connected folders, and remote status.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "gemini_remote_devices",
			Description: "List registered remote desktop devices available for gemini_remote_run.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "gemini_remote_usage",
			Description: "Show current Gemini remote/app quota usage including 5-hour session usage, weekly limit, remaining percentage, and reset countdown.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
	}
}

func bridgeTextResult(text string) bridgeToolCallResult {
	return bridgeToolCallResult{
		Content: []bridgeToolContent{{Type: "text", Text: text}},
	}
}

func bridgeErrorResult(err error) bridgeToolCallResult {
	return bridgeToolCallResult{
		Content: []bridgeToolContent{{Type: "text", Text: err.Error()}},
		IsError: true,
	}
}

func (s *BridgeServer) callTool(ctx context.Context, params bridgeToolCallParams, notify func(method string, params any)) bridgeToolCallResult {
	var progressToken json.RawMessage
	clientConvID := ""
	if params.Meta != nil {
		if len(params.Meta.ProgressToken) > 0 && string(params.Meta.ProgressToken) != "null" {
			progressToken = params.Meta.ProgressToken
		}
		clientConvID = sanitizeLiveID(params.Meta.ConversationID)
	}
	switch params.Name {
	case "gemini_remote_run":
		return s.handleRun(ctx, params.Arguments, progressToken, clientConvID, notify)
	case "gemini_remote_wait":
		return s.handleWait(ctx, params.Arguments, progressToken, notify)
	case "gemini_remote_cancel":
		return s.handleCancel(params.Arguments)
	case "gemini_remote_models":
		return s.handleModels(ctx)
	case "gemini_remote_status":
		return s.handleStatus()
	case "gemini_remote_devices":
		return s.handleDevices(ctx)
	case "gemini_remote_usage":
		return s.handleUsage(ctx)
	default:
		return bridgeErrorResult(fmt.Errorf("알 수 없는 도구입니다: %s", params.Name))
	}
}

type bridgeRunArgs struct {
	Prompt         string   `json:"prompt"`
	Model          string   `json:"model,omitempty"`
	ThinkingLevel  string   `json:"thinking_level,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	DeviceID       string   `json:"device_id,omitempty"`
	AgentTask      *bool    `json:"agent_task,omitempty"`
	Temporary      *bool    `json:"temporary,omitempty"`
	FilePaths      []string `json:"file_paths,omitempty"`
	WaitSeconds    *int     `json:"wait_seconds,omitempty"`
	WorkingDir     string   `json:"working_directory,omitempty"`
	ComputerUse    string   `json:"computer_use,omitempty"`
}

type bridgeWaitArgs struct {
	JobID       string `json:"job_id"`
	WaitSeconds *int   `json:"wait_seconds,omitempty"`
}

type bridgeCancelArgs struct {
	JobID string `json:"job_id"`
}

type waitPolicy struct {
	baseWait     time.Duration
	earlyMinWait time.Duration
	idleMaxWait  time.Duration
}

func clampWaitSeconds(sec int) time.Duration {
	if sec <= 0 {
		return 0
	}
	d := time.Duration(sec) * time.Second
	if d > bridgeMaxWaitDuration {
		return bridgeMaxWaitDuration
	}
	return d
}

func (s *BridgeServer) resolveRunWaitPolicy(waitSeconds *int) waitPolicy {
	if waitSeconds != nil {
		return waitPolicy{baseWait: clampWaitSeconds(*waitSeconds)}
	}
	if s.defaultRunWait > 0 {
		early := s.runEarlyMinWait
		if early >= s.defaultRunWait {
			early = 0
		}
		return waitPolicy{baseWait: s.defaultRunWait, earlyMinWait: early}
	}
	// 테스트 등에서 defaultWait만 직접 오버라이드한 경우 고정 대기로 하위 호환을 유지한다.
	if s.defaultWait > 0 && s.defaultWait != bridgeDefaultWaitDuration {
		return waitPolicy{baseWait: s.defaultWait}
	}
	early := s.runEarlyMinWait
	if early >= bridgeDefaultRunWaitDuration {
		early = 0
	}
	return waitPolicy{
		baseWait:     bridgeDefaultRunWaitDuration,
		earlyMinWait: early,
	}
}

func (s *BridgeServer) resolveWaitPolicy(waitSeconds *int) waitPolicy {
	if waitSeconds != nil {
		return waitPolicy{baseWait: clampWaitSeconds(*waitSeconds)}
	}
	base := s.defaultWait
	if base <= 0 {
		base = bridgeDefaultWaitDuration
	}
	if base != bridgeDefaultWaitDuration && s.waitIdleMax == bridgeWaitIdleMaxDuration {
		return waitPolicy{baseWait: base}
	}
	idleMax := s.waitIdleMax
	if idleMax <= base {
		idleMax = 0
	}
	return waitPolicy{
		baseWait:    base,
		idleMaxWait: idleMax,
	}
}

func sanitizeLiveID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(raw) && b.Len() < 80; i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func sanitizeSingleLine(s string, maxRunes int) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if r == ' ' {
			if prevSpace {
				continue
			}
			prevSpace = true
			b.WriteByte(' ')
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if maxRunes <= 0 {
		return out
	}
	runes := []rune(out)
	if len(runes) <= maxRunes {
		return out
	}
	if maxRunes <= 1 {
		return "…"
	}
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

func (s *BridgeServer) liveStatusFilePathLocked(clientConvID string) string {
	if s.liveStatusDir == "" {
		return ""
	}
	if id := sanitizeLiveID(clientConvID); id != "" {
		return filepath.Join(s.liveStatusDir, "mcp-live-status-"+id+".txt")
	}
	return filepath.Join(s.liveStatusDir, "mcp-live-status.txt")
}

func (s *BridgeServer) isJobRunning(jobID string) bool {
	if jobID == "" {
		return false
	}
	s.jobsMu.Lock()
	j := s.jobs[jobID]
	s.jobsMu.Unlock()
	if j == nil {
		return false
	}
	j.mu.Lock()
	running := j.status == bridgeJobRunning
	j.mu.Unlock()
	return running
}

func (s *BridgeServer) writeLiveStatusSnapshot(snap liveStatusSnapshot, force bool) {
	s.liveStatusMu.Lock()
	defer s.liveStatusMu.Unlock()
	if s.liveStatusDir == "" {
		return
	}
	// 종료·취소된 작업의 지연 스냅샷/하트비트가 삭제된 상태 파일을 되살리지 않도록 락 하에서 활성 여부를 재확인한다.
	if !s.isJobRunning(snap.JobID) {
		return
	}
	s.writeLiveStatusSnapshotLocked(snap, force)
}

func (s *BridgeServer) writeLiveStatusSnapshotLocked(snap liveStatusSnapshot, force bool) {
	path := s.liveStatusFilePathLocked(snap.ClientConvID)
	if path == "" {
		return
	}
	now := snap.UpdatedAt
	if now.IsZero() {
		now = time.Now()
	}
	body := fmt.Sprintf("%d\n%d\n%s\n%s\n%d\n%s\n%s\n",
		now.Unix(),
		snap.StartedAt.Unix(),
		sanitizeSingleLine(snap.Phase, 24),
		sanitizeSingleLine(snap.Summary, 160),
		snap.ToolsCount,
		sanitizeSingleLine(snap.JobID, 40),
		sanitizeLiveID(snap.ClientConvID),
	)
	if !force {
		if lastSent, ok := s.liveStatusLastSent[path]; ok && now.Sub(lastSent) < bridgeLiveStatusThrottle {
			return
		}
	}
	if s.liveStatusLastBody[path] == body && !force {
		return
	}
	if err := os.MkdirAll(s.liveStatusDir, 0o700); err != nil {
		return
	}
	tmpFile, err := os.CreateTemp(s.liveStatusDir, ".mcp-live-status-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return
	}
	if _, err := tmpFile.WriteString(body); err != nil {
		_ = tmpFile.Close()
		return
	}
	if err := tmpFile.Close(); err != nil {
		return
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return
	}
	committed = true
	if s.liveStatusLastSent == nil {
		s.liveStatusLastSent = make(map[string]time.Time)
	}
	if s.liveStatusLastBody == nil {
		s.liveStatusLastBody = make(map[string]string)
	}
	s.liveStatusLastSent[path] = now
	s.liveStatusLastBody[path] = body
}

func (s *BridgeServer) removeLiveStatusPathLocked(clientConvID string) {
	path := s.liveStatusFilePathLocked(clientConvID)
	if path == "" {
		return
	}
	_ = os.Remove(path)
	delete(s.liveStatusLastSent, path)
	delete(s.liveStatusLastBody, path)
}

func (s *BridgeServer) syncLiveStatusAfterDone(clientConvID string) {
	s.liveStatusMu.Lock()
	defer s.liveStatusMu.Unlock()
	if s.liveStatusDir == "" {
		return
	}
	var replacement *liveStatusSnapshot
	s.jobsMu.Lock()
	for i := len(s.jobOrder) - 1; i >= 0; i-- {
		j := s.jobs[s.jobOrder[i]]
		if j == nil {
			continue
		}
		j.mu.Lock()
		if j.status == bridgeJobRunning && j.clientConvID == clientConvID {
			snap := j.liveStatusSnapshotLocked(time.Now())
			replacement = &snap
			j.mu.Unlock()
			break
		}
		j.mu.Unlock()
	}
	s.jobsMu.Unlock()

	if replacement != nil {
		s.writeLiveStatusSnapshotLocked(*replacement, true)
		return
	}
	s.removeLiveStatusPathLocked(clientConvID)
}

func (j *bridgeJob) liveStatusSnapshotLocked(now time.Time) liveStatusSnapshot {
	return liveStatusSnapshot{
		ClientConvID: j.clientConvID,
		JobID:        j.id,
		StartedAt:    j.startedAt,
		UpdatedAt:    now,
		Phase:        j.phase,
		Summary:      j.liveSummaryLocked(),
		ToolsCount:   len(j.activities),
	}
}

func (s *BridgeServer) cancelAllJobs() {
	var convIDs []string
	s.jobsMu.Lock()
	for _, j := range s.jobs {
		j.mu.Lock()
		if j.status == bridgeJobRunning && j.cancel != nil {
			j.status = bridgeJobCancelled
			j.cancel()
			convIDs = append(convIDs, j.clientConvID)
		}
		j.mu.Unlock()
	}
	s.jobsMu.Unlock()
	for _, cid := range convIDs {
		s.syncLiveStatusAfterDone(cid)
	}
}

func (s *BridgeServer) pruneJobsLocked() {
	completed := 0
	for _, id := range s.jobOrder {
		j := s.jobs[id]
		if j == nil {
			continue
		}
		j.mu.Lock()
		isDone := j.status != bridgeJobRunning
		j.mu.Unlock()
		if isDone {
			completed++
		}
	}
	if completed <= bridgeMaxCompletedJobs {
		return
	}
	toDrop := completed - bridgeMaxCompletedJobs
	kept := make([]string, 0, len(s.jobOrder))
	for _, id := range s.jobOrder {
		j := s.jobs[id]
		if j == nil {
			continue
		}
		if toDrop > 0 {
			j.mu.Lock()
			isDone := j.status != bridgeJobRunning
			j.mu.Unlock()
			if isDone {
				delete(s.jobs, id)
				toDrop--
				continue
			}
		}
		kept = append(kept, id)
	}
	s.jobOrder = kept
}

func (s *BridgeServer) startJob(queryParams proto.ChatQueryParams, agentTask bool, deviceName, clientConvID string) *bridgeJob {
	jobCtx, cancel := context.WithCancel(context.Background())
	id := fmt.Sprintf("job_%d", s.jobSeq.Add(1))
	now := time.Now()
	cleanClientConvID := sanitizeLiveID(clientConvID)
	job := &bridgeJob{
		id:             id,
		clientConvID:   cleanClientConvID,
		startedAt:      now,
		lastActivityAt: now,
		status:         bridgeJobRunning,
		phase:          "streaming",
		agentTask:      agentTask,
		conversationID: queryParams.ConversationID,
		modelAttr:      queryParams.ModeVariantID,
		targetDevice:   deviceName,
		localSession:   queryParams.TargetIsLocalSession,
		seenTools:      make(map[string]int),
		done:           make(chan struct{}),
		cancel:         cancel,
	}

	s.jobsMu.Lock()
	if s.jobs == nil {
		s.jobs = make(map[string]*bridgeJob)
	}
	s.jobs[id] = job
	s.jobOrder = append(s.jobOrder, id)
	s.jobsMu.Unlock()

	job.mu.Lock()
	initSnap := job.liveStatusSnapshotLocked(now)
	job.mu.Unlock()
	s.writeLiveStatusSnapshot(initSnap, true)

	go func() {
		defer cancel()
		defer close(job.done)

		// 장기 실행 중 상태줄의 stale 판정을 막기 위해 주기적으로 상태 파일 타임스탬프를 갱신한다.
		hbStop := make(chan struct{})
		go func() {
			ticker := time.NewTicker(bridgeLiveStatusHeartbeat)
			defer ticker.Stop()
			for {
				select {
				case <-hbStop:
					return
				case <-jobCtx.Done():
					return
				case tickNow := <-ticker.C:
					job.mu.Lock()
					running := job.status == bridgeJobRunning
					var snap liveStatusSnapshot
					if running {
						snap = job.liveStatusSnapshotLocked(tickNow)
					}
					job.mu.Unlock()
					if running {
						s.writeLiveStatusSnapshot(snap, true)
					}
				}
			}
		}()
		defer close(hbStop)

		var (
			liveHints <-chan struct{}
			turnDone  atomic.Bool
			sseAlive  atomic.Bool
		)
		if (agentTask || queryParams.FastComputerUse) && s.subscribeHints == nil && strings.TrimSpace(s.daemonSocketPath) != "" {
			hints := make(chan struct{}, 1)
			liveHints = hints
			// 데몬 소켓 지연/장애가 StreamQuery 시작을 블로킹하지 않도록 비동기로 SSE 구독을 연결한다.
			go func() {
				defer func() {
					sseAlive.Store(false)
					close(hints)
				}()
				evCh, unsub := s.subscribeDaemonEvents(jobCtx)
				if evCh == nil {
					return
				}
				defer unsub()
				sseAlive.Store(true)
				for ev := range evCh {
					job.mu.Lock()
					wantConv := job.conversationID
					matchConv := wantConv != "" && ev.SessionID == wantConv
					if queryParams.FastComputerUse { // 대화 번호가 없다. 화면은 한 번에 한 작업만 쓴다
						matchConv = strings.HasPrefix(ev.SessionID, fastSessionPrefix)
					}
					isHint := ev.ToolName == "conversations_updated" && (ev.SessionID == "" || matchConv)
					isTurnDone := matchConv && (ev.Phase == "turn_completed" || ev.Phase == "session_ended")
					if matchConv {
						job.recordDaemonEventLocked(ev)
					} else if isHint {
						job.lastActivityAt = time.Now()
					}
					snap, forceSnap, hasSnap := job.takePendingLiveSnapshotLocked(time.Now())
					job.mu.Unlock()

					if hasSnap {
						s.writeLiveStatusSnapshot(snap, forceSnap)
					}
					if isTurnDone {
						turnDone.Store(true)
					}
					if isHint || isTurnDone {
						select {
						case hints <- struct{}{}:
						default:
						}
					}
				}
				// 작업 도중 데몬이 다시 켜지면 구독이 끊기고, 그 뒤에 도착한 호출은 여기서 볼 수 없다.
				job.mu.Lock()
				job.daemonCallsLost = true
				job.mu.Unlock()
			}()
		}

		proactiveRequested := queryParams.ConversationID != ""
		stream := s.backend.StreamQuery
		if queryParams.FastComputerUse {
			stream = s.streamFastComputerUse
		}
		final, err := stream(jobCtx, queryParams, func(ch proto.ChatStreamChunk) error {
			if queryParams.TargetIsLocalSession && !proactiveRequested {
				if cid := strings.TrimSpace(ch.ConversationID); cid != "" {
					proactiveRequested = true
					go s.ensureDaemonSession(jobCtx, cid, queryParams.Temporary)
				}
			}
			now := time.Now()
			job.mu.Lock()
			if ch.Delta != "" {
				job.appendStreamedTextLocked(ch.Delta)
				job.lastActivityAt = now
			} else if ch.Text != "" {
				job.setStreamedTextLocked(ch.Text)
				job.lastActivityAt = now
			}
			if ch.ThoughtsDelta != "" {
				job.appendThoughtsLocked(ch.ThoughtsDelta)
				job.lastActivityAt = now
				if tail := tailRunes(job.thoughts.String(), 120); tail != "" {
					job.emitProgressLocked("사고 중: " + tail)
				}
			} else if ch.Thoughts != "" {
				job.setThoughtsLocked(ch.Thoughts)
				job.lastActivityAt = now
				if tail := tailRunes(ch.Thoughts, 120); tail != "" {
					job.emitProgressLocked("사고 중: " + tail)
				}
			}
			if st := strings.TrimSpace(ch.StatusText); st != "" && st != job.statusText {
				job.statusText = st
				job.lastActivityAt = now
				job.emitProgressLocked(st)
			}
			if ch.ConversationID != "" {
				job.conversationID = ch.ConversationID
			}
			if ch.ModelAttribution != "" {
				job.modelAttr = ch.ModelAttribution
			}
			if ch.TargetDeviceName != "" {
				job.targetDevice = ch.TargetDeviceName
			}
			job.appendActivitiesLocked(ch.ToolActivities)
			snap, forceSnap, hasSnap := job.takePendingLiveSnapshotLocked(now)
			job.mu.Unlock()
			if hasSnap {
				s.writeLiveStatusSnapshot(snap, forceSnap)
			}
			return nil
		})

		// StreamQuery 가 3분 안팎에 빈 응답이나 조기 EOF 로 닫혀도 서버 백그라운드 에이전트는 계속 실행될 수 있으므로
		// agent_task 이고 conversation_id 가 확보된 경우 ListConversationTurns 로 최종 응답을 자동 복구한다.
		job.mu.Lock()
		if final != nil {
			if final.ConversationID != "" {
				job.conversationID = final.ConversationID
			}
			if final.ModelAttribution != "" {
				job.modelAttr = final.ModelAttribution
			}
			if final.TargetDeviceName != "" {
				job.targetDevice = final.TargetDeviceName
			}
			if st := strings.TrimSpace(final.StatusText); st != "" {
				job.statusText = st
			}
			if final.Thoughts != "" && job.thoughts.Len() == 0 {
				job.setThoughtsLocked(final.Thoughts)
			}
			job.appendActivitiesLocked(final.ToolActivities)
		}
		body := ""
		if final != nil && final.Text != "" {
			body = final.Text
		}
		if body == "" {
			body = job.streamedText.String()
		}
		if final != nil && strings.TrimSpace(body) == "" {
			// 카드만 온 답이다. 카드 주소는 글에서 빠졌으므로 여기서 돌려준다. 비워 두면 글이 올 때까지 헛되이 기다린다.
			for _, card := range final.ActionCards {
				body = strings.TrimSpace(body + "\n" + card.URL)
			}
		}
		convID := job.conversationID
		isCancelled := job.status == bridgeJobCancelled
		postSnap, postForce, hasPostSnap := job.takePendingLiveSnapshotLocked(time.Now())
		job.mu.Unlock()
		if hasPostSnap {
			s.writeLiveStatusSnapshot(postSnap, postForce)
		}

		shouldRecover := agentTask && convID != "" && !isCancelled && !errors.Is(err, context.Canceled) &&
			((err == nil && strings.TrimSpace(body) == "") || (err != nil && isStreamEOFError(err)))
		if shouldRecover {
			now := time.Now()
			job.mu.Lock()
			job.phase = "recovering"
			job.lastActivityAt = now
			recSnap := job.liveStatusSnapshotLocked(now)
			job.mu.Unlock()
			s.writeLiveStatusSnapshot(recSnap, true)

			recBody, recErr := s.recoverAgentTurn(jobCtx, job, convID, queryParams.ParentRequestID, liveHints, &turnDone, &sseAlive)
			if recErr == nil && strings.TrimSpace(recBody) != "" {
				body = recBody
				err = nil
			} else if recErr != nil {
				err = recErr
			}
		}

		job.mu.Lock()
		job.finishedAt = time.Now()
		job.liveTool = ""
		if err != nil {
			if job.status == bridgeJobCancelled || errors.Is(err, context.Canceled) {
				job.status = bridgeJobCancelled
				job.errText = "작업이 취소되었습니다"
				job.finalResult = bridgeErrorResult(fmt.Errorf("작업이 취소되었습니다 (job_id=%s)", job.id))
			} else {
				job.status = bridgeJobFailed
				job.errText = err.Error()
				job.finalResult = bridgeErrorResult(err)
			}
		} else {
			job.status = bridgeJobCompleted
			job.annotatePolicyBlockedLocked()
			job.finalResult = formatRunResult(body, job.conversationID, job.modelAttr, job.targetDevice, job.agentTask, job.activities)
		}
		// 완료 후 중간 스트림 버퍼를 해제해 완료 작업 캐시의 메모리 점유를 억제한다.
		job.streamedText.Reset()
		job.thoughts.Reset()
		job.seenTools = nil
		job.activities = nil
		job.daemonMCPDetails = nil
		job.daemonReceivedCallIDs = nil
		job.mu.Unlock()

		s.jobsMu.Lock()
		s.pruneJobsLocked()
		s.jobsMu.Unlock()
		s.syncLiveStatusAfterDone(cleanClientConvID)
	}()

	return job
}

func isStreamEOFError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "eof") || strings.Contains(low, "stream terminated") || strings.Contains(low, "internal_error")
}

func (s *BridgeServer) getDaemonHTTPClient(sock string) *http.Client {
	s.daemonHTTPMu.Lock()
	defer s.daemonHTTPMu.Unlock()
	if s.daemonHTTP != nil && s.daemonHTTPPath == sock {
		return s.daemonHTTP
	}
	if s.daemonHTTP != nil {
		s.daemonHTTP.CloseIdleConnections()
	}
	s.daemonHTTPPath = sock
	s.daemonHTTP = newDaemonUnixHTTPClient(sock)
	return s.daemonHTTP
}

func (s *BridgeServer) checkDaemonLocalReady(ctx context.Context) bool {
	if s.checkLocalDaemon != nil {
		return s.checkLocalDaemon(ctx)
	}
	sock := strings.TrimSpace(s.daemonSocketPath)
	if sock == "" {
		return false
	}
	reqCtx, cancel := context.WithTimeout(ctx, bridgeDefaultLocalDaemonTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://unix/v1/remote/status", nil)
	if err != nil {
		return false
	}
	resp, err := s.getDaemonHTTPClient(sock).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return false
	}
	var st struct {
		RemoteEnabled bool `json:"remote_enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&st); err != nil {
		return false
	}
	return st.RemoteEnabled
}

// ensureDaemonSession은 데몬에게 이 대화의 도구 스트림을 열게 한다. 임시 대화이면 그것도 알려서,
// 데몬이 그 내용을 계정에 저장되는 도우미 대화로 넘기지 않게 한다.
func (s *BridgeServer) ensureDaemonSession(ctx context.Context, routingKey string, temporary bool) bool {
	rk := strings.TrimSpace(routingKey)
	if rk == "" {
		return false
	}
	if s.ensureLocalSession != nil {
		return s.ensureLocalSession(ctx, rk, temporary)
	}
	sock := strings.TrimSpace(s.daemonSocketPath)
	if sock == "" {
		return false
	}
	body, err := json.Marshal(map[string]any{"routing_key": rk, "temporary": temporary})
	if err != nil {
		return false
	}
	reqCtx, cancel := context.WithTimeout(ctx, bridgeDefaultLocalDaemonTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://unix/v1/remote/sessions/ensure", bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.getDaemonHTTPClient(sock).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return false
	}
	var res struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res); err != nil {
		return false
	}
	return res.OK
}

func (s *BridgeServer) subscribeDaemonEvents(ctx context.Context) (<-chan daemonToolEvent, func()) {
	sock := strings.TrimSpace(s.daemonSocketPath)
	if sock == "" {
		return nil, func() {}
	}
	connectTimeout := s.daemonConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = bridgeDefaultDaemonSubTimeout
	}
	subCtx, cancel := context.WithCancel(ctx)
	client := s.getDaemonHTTPClient(sock)
	req, err := http.NewRequestWithContext(subCtx, http.MethodGet, "http://unix/v1/remote/events", nil)
	if err != nil {
		cancel()
		return nil, func() {}
	}
	// 연결/응답 헤더 대기가 길어지면 SSE 구독을 포기하고 본문 스트림은 유지한다.
	connectTimer := time.AfterFunc(connectTimeout, cancel)
	resp, err := client.Do(req)
	if !connectTimer.Stop() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		cancel()
		return nil, func() {}
	}
	if err != nil {
		cancel()
		return nil, func() {}
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		cancel()
		return nil, func() {}
	}

	events := make(chan daemonToolEvent, 32)
	go func() {
		defer resp.Body.Close()
		defer close(events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 16*1024), 1<<20)
		curEvent := ""
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				curEvent = ""
				continue
			}
			if strings.HasPrefix(line, "event:") {
				curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
				continue
			}
			if curEvent != "tool" || !strings.HasPrefix(line, "data:") {
				continue
			}
			raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			var ev daemonToolEvent
			if json.Unmarshal([]byte(raw), &ev) != nil {
				continue
			}
			select {
			case events <- ev:
			case <-subCtx.Done():
				return
			}
		}
	}()

	return events, cancel
}

func (s *BridgeServer) recoverAgentTurn(
	ctx context.Context,
	job *bridgeJob,
	convID, parentReqID string,
	liveHints <-chan struct{},
	turnDone *atomic.Bool,
	sseAlive *atomic.Bool,
) (string, error) {
	pollInterval := s.recoveryPollInterval
	if pollInterval <= 0 {
		pollInterval = bridgeDefaultRecoveryInterval
	}
	idleTimeout := s.recoveryIdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = bridgeDefaultRecoveryIdleTimeout
	}
	maxWait := s.recoveryMaxWait
	if maxWait <= 0 {
		maxWait = bridgeDefaultRecoveryMaxWait
	}
	settleDelay := s.recoverySettleDelay
	if settleDelay < 0 {
		settleDelay = 0
	}

	now := time.Now()
	absDeadline := now.Add(maxWait)
	lastActivity := now

	hints := liveHints
	if hints == nil && s.subscribeHints != nil {
		h, unsub := s.subscribeHints(ctx, convID)
		defer unsub()
		hints = h
	}

	var (
		lastText        string
		textStableSince time.Time
		lastStatus      string
		lastThoughts    string
		lastToolCount   int
		consecutiveErrs int
	)

	for {
		now = time.Now()
		turns, err := s.backend.ListConversationTurns(ctx, convID, 1, "")
		if err != nil {
			consecutiveErrs++
			job.mu.Lock()
			if job.lastActivityAt.After(lastActivity) {
				lastActivity = job.lastActivityAt
			}
			job.mu.Unlock()
		} else {
			consecutiveErrs = 0
			if turns != nil && len(turns.Turns) > 0 {
				turn := turns.Turns[0]
				if parentReqID == "" || turn.RequestID != parentReqID {
					progressed := false
					job.mu.Lock()
					if turn.ModelAttribution != "" {
						job.modelAttr = turn.ModelAttribution
					}
					if st := strings.TrimSpace(turn.StatusText); st != "" && st != lastStatus {
						lastStatus = st
						job.statusText = st
						job.lastActivityAt = now
						job.emitProgressLocked(st)
						progressed = true
					}
					if turn.Thoughts != "" && turn.Thoughts != lastThoughts {
						lastThoughts = turn.Thoughts
						job.setThoughtsLocked(turn.Thoughts)
						job.lastActivityAt = now
						if tail := tailRunes(turn.Thoughts, 120); tail != "" {
							job.emitProgressLocked("사고 중: " + tail)
						}
						progressed = true
					}
					if job.appendActivitiesLocked(turn.ToolActivities) {
						progressed = true
					}
					if len(turn.ToolActivities) > lastToolCount {
						lastToolCount = len(turn.ToolActivities)
						progressed = true
					}
					if turn.ModelText != "" {
						job.setStreamedTextLocked(turn.ModelText)
					}
					if job.lastActivityAt.After(lastActivity) {
						lastActivity = job.lastActivityAt
					}
					snap, forceSnap, hasSnap := job.takePendingLiveSnapshotLocked(now)
					job.mu.Unlock()
					if hasSnap {
						s.writeLiveStatusSnapshot(snap, forceSnap)
					}

					if progressed {
						lastActivity = now
					}

					// 중단된 턴은 부분 텍스트가 남아 있더라도 완료로 오판하지 않고 즉시 중단 오류를 반환한다.
					if turn.Aborted {
						return "", fmt.Errorf("원격 작업이 중단되었습니다 (conversation_id=%s)", convID)
					}
					if trimmed := strings.TrimSpace(turn.ModelText); trimmed != "" {
						switch turn.CompletenessState {
						case proto.CompletenessComplete:
							return turn.ModelText, nil
						case proto.CompletenessPartial:
							// 서버가 명시적으로 부분 생성(PARTIAL) 상태이므로 완료될 때까지 계속 대기한다.
							if turn.ModelText != lastText {
								lastText = turn.ModelText
								lastActivity = now
							}
							textStableSince = time.Time{}
						default:
							// CompletenessState가 생략된 저장 턴은 첫 감지 직후 잘린 스냅샷일 수 있으므로
							// 텍스트가 더 이상 변하지 않고 settleDelay 동안 안정화된 뒤 확정 반환한다.
							if turn.ModelText != lastText {
								lastText = turn.ModelText
								textStableSince = now
								lastActivity = now
								if settleDelay == 0 {
									return turn.ModelText, nil
								}
							} else {
								need := settleDelay
								if turnDone != nil && turnDone.Load() && need > time.Second {
									need = time.Second
								}
								if need <= 0 || now.Sub(textStableSince) >= need {
									return turn.ModelText, nil
								}
							}
						}
					}
				}
			} else {
				job.mu.Lock()
				if job.lastActivityAt.After(lastActivity) {
					lastActivity = job.lastActivityAt
				}
				job.mu.Unlock()
			}
		}

		if now.After(absDeadline) || now.Sub(lastActivity) >= idleTimeout {
			if strings.TrimSpace(lastText) != "" {
				return lastText, nil
			}
			return "", fmt.Errorf("원격 작업 응답 대기 시간이 초과되었습니다 (conversation_id=%s, 유휴 %v) — 원격 데몬에서 작업이 계속 진행 중일 수 있습니다", convID, now.Sub(lastActivity).Round(time.Second))
		}

		waitStep := pollInterval
		if consecutiveErrs > 0 {
			shift := consecutiveErrs
			if shift > 4 {
				shift = 4
			}
			backoff := pollInterval << shift
			if backoff > bridgeSSEFallbackInterval {
				backoff = bridgeSSEFallbackInterval
			}
			if backoff > waitStep {
				waitStep = backoff
			}
		} else if strings.TrimSpace(lastText) != "" {
			// 응답 생성 중이거나 안정화 확인 중에는 빠르게 재조회해 완료 직후 지연을 줄인다.
			fastStep := 2 * time.Second
			if settleDelay > 0 && settleDelay/2 < fastStep {
				fastStep = settleDelay / 2
			}
			if fastStep < 10*time.Millisecond {
				fastStep = 10 * time.Millisecond
			}
			if fastStep < waitStep {
				waitStep = fastStep
			}
		} else if hints != nil && (sseAlive == nil || sseAlive.Load() || s.subscribeHints != nil) && waitStep < bridgeSSEFallbackInterval {
			waitStep = bridgeSSEFallbackInterval
		}

		timer := time.NewTimer(waitStep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case _, ok := <-hints:
			timer.Stop()
			if !ok {
				// SSE 연결이 끊어지면 기존 폴링 주기로 폴백한다.
				hints = nil
			} else {
				lastActivity = time.Now()
			}
		case <-timer.C:
		}
	}
}

func (s *BridgeServer) waitForJob(
	ctx context.Context,
	job *bridgeJob,
	policy waitPolicy,
	progressToken json.RawMessage,
	notify func(method string, params any),
) bridgeToolCallResult {
	select {
	case <-job.done:
		job.mu.Lock()
		res := job.finalResult
		job.mu.Unlock()
		return res
	default:
	}

	if policy.baseWait <= 0 {
		return job.snapshotRunning(time.Now())
	}

	job.mu.Lock()
	prevSnapKey := job.lastSnapshotKey
	job.mu.Unlock()

	var (
		progCh   <-chan progressUpdate
		lastSent time.Time
	)
	wantProgress := notify != nil && (len(progressToken) > 0 || s.infoLoggingEnabled())
	needWatch := wantProgress || policy.earlyMinWait > 0 || policy.idleMaxWait > policy.baseWait
	if needWatch {
		subID, ch := job.subscribeProgress()
		defer job.unsubscribeProgress(subID)
		progCh = ch
	}

	sendUpdate := func(upd progressUpdate) {
		if !wantProgress || strings.TrimSpace(upd.Message) == "" {
			return
		}
		now := time.Now()
		if !lastSent.IsZero() && now.Sub(lastSent) < bridgeProgressThrottle {
			return
		}
		lastSent = now
		if len(progressToken) > 0 {
			notify("notifications/progress", map[string]any{
				"progressToken": progressToken,
				"progress":      upd.Progress,
				"message":       upd.Message,
			})
		}
		if s.infoLoggingEnabled() {
			notify("notifications/message", map[string]any{
				"level":  "info",
				"logger": bridgeServerName,
				"data":   upd.Message,
			})
		}
	}

	baseTimer := time.NewTimer(policy.baseWait)
	defer baseTimer.Stop()

	var (
		earlyTimer   *time.Timer
		earlyCh      <-chan time.Time
		earlyReached bool
	)
	if policy.earlyMinWait > 0 && policy.earlyMinWait < policy.baseWait {
		earlyTimer = time.NewTimer(policy.earlyMinWait)
		defer earlyTimer.Stop()
		earlyCh = earlyTimer.C
	}

	var (
		idleExtTimer *time.Timer
		idleExtCh    <-chan time.Time
		inIdleExt    bool
	)
	defer func() {
		if idleExtTimer != nil {
			idleExtTimer.Stop()
		}
	}()

	hasBriefing := func() bool {
		job.mu.Lock()
		ok := job.hasBriefingLocked()
		job.mu.Unlock()
		return ok
	}
	briefingChanged := func() bool {
		job.mu.Lock()
		changed := job.briefingKeyLocked() != prevSnapKey
		job.mu.Unlock()
		return changed
	}

	for {
		select {
		case <-job.done:
			job.mu.Lock()
			res := job.finalResult
			job.mu.Unlock()
			return res
		case upd := <-progCh:
			sendUpdate(upd)
			if earlyReached && hasBriefing() {
				return job.snapshotRunning(time.Now())
			}
			if inIdleExt && briefingChanged() {
				return job.snapshotRunning(time.Now())
			}
		case <-earlyCh:
			earlyCh = nil
			earlyReached = true
			if hasBriefing() {
				return job.snapshotRunning(time.Now())
			}
		case <-baseTimer.C:
			if policy.idleMaxWait > policy.baseWait && !briefingChanged() {
				inIdleExt = true
				idleExtTimer = time.NewTimer(policy.idleMaxWait - policy.baseWait)
				idleExtCh = idleExtTimer.C
				continue
			}
			return job.snapshotRunning(time.Now())
		case <-idleExtCh:
			return job.snapshotRunning(time.Now())
		case <-ctx.Done():
			return job.snapshotRunning(time.Now())
		}
	}
}

func formatRunResult(body, convID, modelAttr, targetDev string, agentTask bool, activities []proto.RemoteToolActivity) bridgeToolCallResult {
	var out strings.Builder
	out.WriteString(strings.TrimSpace(body))
	if out.Len() == 0 {
		out.WriteString("(빈 응답)")
	}

	if blocked := collectPolicyBlockedActivities(activities); len(blocked) > 0 {
		out.WriteString("\n\n⚠ 서버 정책 차단 감지 (PC 미도착): ")
		out.WriteString(strings.Join(blocked, ", "))
		out.WriteString("\n원인/해결: ")
		out.WriteString(policyBlockedNotice)
	}

	var meta []string
	if convID != "" {
		meta = append(meta, "conversation_id="+convID)
	}
	if modelAttr != "" {
		meta = append(meta, "model="+modelAttr)
	}
	if targetDev != "" && agentTask {
		meta = append(meta, "device="+targetDev)
	}
	if len(activities) > 0 {
		names := make([]string, 0, len(activities))
		for _, a := range activities {
			if formatted := formatActivity(a); formatted != "" {
				names = append(names, formatted)
			}
		}
		if len(names) > 0 {
			meta = append(meta, "tools="+strings.Join(names, ", "))
		}
	}
	if len(meta) > 0 {
		out.WriteString("\n\n[")
		out.WriteString(strings.Join(meta, " | "))
		out.WriteString("]")
	}
	return bridgeTextResult(out.String())
}

func (s *BridgeServer) handleWait(ctx context.Context, rawArgs json.RawMessage, progressToken json.RawMessage, notify func(method string, params any)) bridgeToolCallResult {
	var args bridgeWaitArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return bridgeErrorResult(fmt.Errorf("인자 파싱 실패: %w", err))
		}
	}
	jobID := strings.TrimSpace(args.JobID)
	if jobID == "" {
		return bridgeErrorResult(fmt.Errorf("job_id 인자가 비어 있습니다"))
	}

	s.jobsMu.Lock()
	job := s.jobs[jobID]
	s.jobsMu.Unlock()
	if job == nil {
		return bridgeErrorResult(fmt.Errorf("작업을 찾을 수 없습니다: %s", jobID))
	}
	return s.waitForJob(ctx, job, s.resolveWaitPolicy(args.WaitSeconds), progressToken, notify)
}

func (s *BridgeServer) handleCancel(rawArgs json.RawMessage) bridgeToolCallResult {
	var args bridgeCancelArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return bridgeErrorResult(fmt.Errorf("인자 파싱 실패: %w", err))
		}
	}
	jobID := strings.TrimSpace(args.JobID)
	if jobID == "" {
		return bridgeErrorResult(fmt.Errorf("job_id 인자가 비어 있습니다"))
	}

	s.jobsMu.Lock()
	job := s.jobs[jobID]
	s.jobsMu.Unlock()
	if job == nil {
		return bridgeErrorResult(fmt.Errorf("작업을 찾을 수 없습니다: %s", jobID))
	}

	job.mu.Lock()
	prev := job.status
	clientConvID := job.clientConvID
	if job.status == bridgeJobRunning && job.cancel != nil {
		job.status = bridgeJobCancelled
		job.cancel()
	}
	cur := job.status
	job.mu.Unlock()
	s.syncLiveStatusAfterDone(clientConvID)

	b, _ := json.MarshalIndent(map[string]any{
		"job_id":          jobID,
		"previous_status": string(prev),
		"status":          string(cur),
	}, "", "  ")
	return bridgeTextResult(string(b))
}

func (s *BridgeServer) handleRun(ctx context.Context, rawArgs json.RawMessage, progressToken json.RawMessage, clientConvID string, notify func(method string, params any)) bridgeToolCallResult {
	var args bridgeRunArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return bridgeErrorResult(fmt.Errorf("인자 파싱 실패: %w", err))
		}
	}
	if strings.TrimSpace(args.Prompt) == "" {
		return bridgeErrorResult(fmt.Errorf("prompt 인자가 비어 있습니다"))
	}

	cfg, err := s.loadConfig()
	if err != nil {
		return bridgeErrorResult(fmt.Errorf("설정 로드 실패: %w", err))
	}
	if mode := strings.ToLower(strings.TrimSpace(args.ComputerUse)); mode != "" {
		fast, err := s.pickComputerUse(ctx, mode, args)
		if err != nil {
			return bridgeErrorResult(err)
		}
		args.Prompt = withComputerUseMention(args.Prompt)
		if fast {
			job := s.startJob(proto.ChatQueryParams{Text: args.Prompt, FastComputerUse: true}, false, cfg.DeviceName, clientConvID)
			return s.waitForJob(ctx, job, s.resolveRunWaitPolicy(args.WaitSeconds), progressToken, notify)
		}
		// 화면은 이 PC의 것이므로 기본 기기가 다른 PC로 되어 있어도 여기로 보낸다.
		here := true
		args.AgentTask, args.DeviceID = &here, cfg.DeviceID
	}
	bridge := cfg.GetMCPBridge()

	agentTask := bridge.EffectiveAgentTask()
	if args.AgentTask != nil {
		agentTask = *args.AgentTask
	}
	temporary := bridge.DefaultTemporary
	if args.Temporary != nil {
		temporary = *args.Temporary
	}

	deviceID := strings.TrimSpace(args.DeviceID)
	if deviceID == "" {
		deviceID = strings.TrimSpace(bridge.DefaultDeviceID)
	}
	if deviceID == "" && agentTask {
		deviceID = strings.TrimSpace(cfg.DeviceID)
	}
	deviceName := ""
	if strings.EqualFold(deviceID, cfg.DeviceID) {
		deviceName = cfg.DeviceName
	}

	modelQuery := strings.TrimSpace(args.Model)
	if modelQuery == "" {
		modelQuery = strings.TrimSpace(bridge.DefaultModel)
	}
	if strings.EqualFold(modelQuery, "auto") {
		modelQuery = ""
	}

	thinkingRaw := strings.TrimSpace(args.ThinkingLevel)
	if thinkingRaw == "" {
		thinkingRaw = strings.TrimSpace(bridge.DefaultThinkingLevel)
	}
	_, thinkingVal, err := config.NormalizeThinkingLevel(thinkingRaw)
	if err != nil {
		return bridgeErrorResult(err)
	}

	promptText := args.Prompt
	// 원격 도구는 이 PC(로컬 데몬)에서 실행될 때만 호출자 프로젝트 경로가 의미가 있다.
	if agentTask && strings.EqualFold(deviceID, cfg.DeviceID) {
		wd, werr := s.resolveWorkingDir(cfg, args.WorkingDir)
		if werr != nil {
			return bridgeErrorResult(werr)
		}
		promptText = withWorkingDirContext(promptText, wd)
	}

	queryParams := proto.ChatQueryParams{
		Text:           promptText,
		ConversationID: strings.TrimSpace(args.ConversationID),
		Temporary:      temporary,
		AgentTask:      agentTask,
		FilePaths:      args.FilePaths,
	}
	if agentTask {
		queryParams.TargetDeviceID = deviceID
		queryParams.TargetDeviceName = deviceName
	}

	// 모델·멀티턴 부모 턴·대상 기기 메타데이터·로컬 데몬 선제 세션 준비는 상호 독립적이므로 병렬 실행한다.
	wantLocalSession := agentTask &&
		strings.EqualFold(deviceID, cfg.DeviceID) &&
		cfg.IsRemoteEnabled() &&
		os.Getenv("GEMINI_DISABLE_LOCAL_SESSION") != "1"
	var (
		preWG             sync.WaitGroup
		statusRes         *proto.UserStatusResult
		statusErr         error
		turnsRes          *proto.ListConversationTurnsResult
		devsRes           []proto.RegisteredDeviceSummary
		localSessionReady bool
	)
	if modelQuery != "" {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			statusRes, statusErr = s.backend.GetUserStatus(ctx)
		}()
	}
	if queryParams.ConversationID != "" {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			if turns, terr := s.backend.ListConversationTurns(ctx, queryParams.ConversationID, 1, ""); terr == nil {
				turnsRes = turns
			}
		}()
	}
	if agentTask && deviceID != "" {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			if devs, derr := s.backend.ListDevices(ctx); derr == nil {
				devsRes = devs
			}
		}()
	}
	if wantLocalSession {
		preWG.Add(1)
		go func() {
			defer preWG.Done()
			if queryParams.ConversationID != "" {
				localSessionReady = s.ensureDaemonSession(ctx, queryParams.ConversationID, queryParams.Temporary)
			} else {
				localSessionReady = s.checkDaemonLocalReady(ctx)
			}
		}()
	}
	preWG.Wait()

	supportsThinking := true
	if modelQuery != "" {
		if statusErr != nil {
			return bridgeErrorResult(fmt.Errorf("모델 목록 조회 실패: %w", statusErr))
		}
		if statusRes != nil {
			if matched, ok := ResolveModel(statusRes.Models, modelQuery); ok {
				queryParams.ModeCategory = matched.ModeCategory
				queryParams.ModeVariantID = matched.ID
				supportsThinking = matched.SupportsThinking
			} else {
				return bridgeErrorResult(fmt.Errorf("모델을 찾을 수 없습니다: %q (gemini_remote_models로 사용 가능한 모델을 확인하세요)", modelQuery))
			}
		} else {
			return bridgeErrorResult(fmt.Errorf("모델을 찾을 수 없습니다: %q (gemini_remote_models로 사용 가능한 모델을 확인하세요)", modelQuery))
		}
	}
	if supportsThinking && thinkingVal != 0 {
		queryParams.ThinkingLevel = thinkingVal
	}

	if turnsRes != nil && len(turnsRes.Turns) > 0 {
		queryParams.ParentRequestID = turnsRes.Turns[0].RequestID
		queryParams.ParentResponseID = turnsRes.Turns[0].ResponseID
	}
	if agentTask && deviceID != "" && len(devsRes) > 0 {
		for _, dev := range devsRes {
			if strings.EqualFold(dev.DeviceID, deviceID) {
				if queryParams.TargetDeviceName == "" {
					queryParams.TargetDeviceName = dev.DeviceName
				}
				if deviceName == "" {
					deviceName = dev.DeviceName
				}
				if !localSessionReady {
					queryParams.TargetDeliveryToken = dev.DeliveryToken
				}
				queryParams.TargetDesktopInfoRaw = dev.RawDesktopInfo
				break
			}
		}
	}
	if localSessionReady {
		queryParams.TargetIsLocalSession = true
		queryParams.TargetDeliveryToken = ""
	}

	job := s.startJob(queryParams, agentTask, deviceName, clientConvID)
	return s.waitForJob(ctx, job, s.resolveRunWaitPolicy(args.WaitSeconds), progressToken, notify)
}

// resolveWorkingDir는 호출자 프로젝트 경로를 정한다. 명시 인자가 연결 폴더 밖이면 오류,
// 인자가 없으면 브릿지 프로세스 cwd를 쓰되 연결 폴더 밖이면 조용히 생략한다("" 반환).
func (s *BridgeServer) resolveWorkingDir(cfg *config.Config, explicit string) (string, error) {
	folders := cfg.CloneConnectedFolders()
	within := func(p string) (string, bool) {
		abs, err := filepath.Abs(expandHomePath(p))
		if err != nil {
			return "", false
		}
		for _, f := range folders {
			if strings.TrimSpace(f) != "" && isWithinRoot(expandHomePath(f), abs) {
				return abs, true
			}
		}
		return "", false
	}

	if p := strings.TrimSpace(explicit); p != "" {
		if strings.IndexByte(p, 0) != -1 {
			return "", fmt.Errorf("유효하지 않은 working_directory입니다")
		}
		abs, ok := within(p)
		if !ok {
			return "", fmt.Errorf("working_directory가 연결된 폴더 밖입니다: %s (gemini-remote folders add로 연결하세요)", p)
		}
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			return "", fmt.Errorf("working_directory가 존재하는 디렉터리가 아닙니다: %s", abs)
		}
		return abs, nil
	}
	if s.getwd == nil {
		return "", nil
	}
	wd, err := s.getwd()
	if err != nil || strings.TrimSpace(wd) == "" {
		return "", nil
	}
	abs, ok := within(wd)
	if !ok {
		return "", nil
	}
	// 연결 폴더 루트 자체(예: ~/dev/git-repo)는 특정 프로젝트가 아니므로 생략한다.
	for _, f := range folders {
		if fa, err := filepath.Abs(expandHomePath(f)); err == nil && filepath.Clean(fa) == filepath.Clean(abs) {
			return "", nil
		}
	}
	return abs, nil
}

// withWorkingDirContext는 원격 에이전트가 호출자 프로젝트를 알 수 있도록 프롬프트 앞에 작업 디렉터리 맥락을 붙인다.
func withWorkingDirContext(prompt, wd string) string {
	if wd == "" {
		return prompt
	}
	return "[Workspace context] The user's current project directory is " + wd + ". " +
		"Treat it as the working directory: pass it as working_directory for command tools and resolve relative file paths against it.\n\n" +
		prompt
}

func (s *BridgeServer) handleModels(ctx context.Context) bridgeToolCallResult {
	cfg, _ := s.loadConfig()
	var bridge config.MCPBridgeConfig
	if cfg != nil {
		bridge = cfg.GetMCPBridge()
	}

	status, err := s.backend.GetUserStatus(ctx)
	if err != nil {
		return bridgeErrorResult(err)
	}

	payload := map[string]any{
		"tier":                   status.Tier,
		"default_model":          bridge.DefaultModel,
		"default_thinking_level": bridge.DefaultThinkingLevel,
		"models":                 status.Models,
	}
	b, _ := json.MarshalIndent(payload, "", "  ")
	return bridgeTextResult(string(b))
}

func (s *BridgeServer) handleStatus() bridgeToolCallResult {
	cfg, err := s.loadConfig()
	if err != nil {
		return bridgeErrorResult(err)
	}
	bridge := cfg.GetMCPBridge()
	payload := map[string]any{
		"device_id":         cfg.DeviceID,
		"device_name":       cfg.DeviceName,
		"remote_enabled":    cfg.IsRemoteEnabled(),
		"connected_folders": cfg.CloneConnectedFolders(),
		"mcp_bridge": map[string]any{
			"default_model":          bridge.DefaultModel,
			"default_thinking_level": bridge.DefaultThinkingLevel,
			"default_device_id":      bridge.DefaultDeviceID,
			"default_agent_task":     bridge.EffectiveAgentTask(),
			"default_temporary":      bridge.DefaultTemporary,
		},
	}
	b, _ := json.MarshalIndent(payload, "", "  ")
	return bridgeTextResult(string(b))
}

func (s *BridgeServer) handleDevices(ctx context.Context) bridgeToolCallResult {
	devs, err := s.backend.ListDevices(ctx)
	if err != nil {
		return bridgeErrorResult(err)
	}
	b, _ := json.MarshalIndent(map[string]any{"devices": devs}, "", "  ")
	return bridgeTextResult(string(b))
}

// UsageBucketSummary는 단일 사용량 버킷(5시간 세션/주간 한도)의 계산된 요약 정보다.
type UsageBucketSummary struct {
	BucketType       int32   `json:"bucket_type"`
	Window           string  `json:"window"`
	Label            string  `json:"label"`
	UsedPercent      float64 `json:"used_percent"`
	RemainingPercent float64 `json:"remaining_percent"`
	RemainingVal     int64   `json:"remaining_val,omitempty"`
	MaxVal           int64   `json:"max_val,omitempty"`
	ResetAtUnix      int64   `json:"reset_at_unix,omitempty"`
	ResetAt          string  `json:"reset_at,omitempty"`
	ResetIn          string  `json:"reset_in,omitempty"`
}

// UsageSummary는 계정 쿼터 사용량 전체 요약이다.
type UsageSummary struct {
	Buckets    []UsageBucketSummary `json:"buckets"`
	NoticeText string               `json:"notice_text,omitempty"`
	SupportURL string               `json:"support_url,omitempty"`
}

func formatResetCountdown(d time.Duration) string {
	if d <= 0 {
		return "곧 초기화"
	}
	totalMins := int64(math.Ceil(d.Minutes()))
	days := totalMins / (60 * 24)
	hours := (totalMins % (60 * 24)) / 60
	mins := totalMins % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%d일 %d시간 후", days, hours)
	case hours > 0:
		return fmt.Sprintf("%d시간 %d분 후", hours, mins)
	default:
		return fmt.Sprintf("%d분 후", mins)
	}
}

// SummarizeUsage는 proto.UsageInfo를 사용률·잔여율·초기화 남은 시간 포함 요약으로 변환한다.
func SummarizeUsage(info *proto.UsageInfo, now time.Time) UsageSummary {
	sum := UsageSummary{
		Buckets: []UsageBucketSummary{},
	}
	if info == nil {
		return sum
	}
	sum.NoticeText = info.NoticeText
	sum.SupportURL = info.SupportURL

	for _, b := range info.Buckets {
		ratio := float64(b.UsedRatio)
		if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		usedPct := math.Round(ratio*1000) / 10
		remPct := math.Round((100.0-usedPct)*10) / 10
		if remPct < 0 {
			remPct = 0
		}

		win := "other"
		switch b.BucketType {
		case 1:
			win = "session_5h"
		case 2:
			win = "weekly"
		}

		item := UsageBucketSummary{
			BucketType:       b.BucketType,
			Window:           win,
			Label:            b.Label,
			UsedPercent:      usedPct,
			RemainingPercent: remPct,
			RemainingVal:     b.RemainingVal,
			MaxVal:           b.MaxVal,
			ResetAtUnix:      b.ResetAtUnix,
		}
		if b.ResetAtUnix > 0 {
			rt := time.Unix(b.ResetAtUnix, 0).In(now.Location())
			item.ResetAt = rt.Format("2006-01-02 15:04 MST")
			item.ResetIn = formatResetCountdown(rt.Sub(now))
		}
		sum.Buckets = append(sum.Buckets, item)
	}
	return sum
}

// FormatUsageText는 UsageSummary를 터미널/챗에서 읽기 좋은 텍스트 표로 포맷한다.
func FormatUsageText(sum UsageSummary) string {
	if len(sum.Buckets) == 0 {
		return "표시할 사용량 한도 정보가 없습니다."
	}
	var out strings.Builder
	out.WriteString("Gemini 원격/앱 쿼터 사용량\n")
	for _, b := range sum.Buckets {
		filled := int(math.Round(b.UsedPercent / 10.0))
		if filled < 0 {
			filled = 0
		}
		if filled > 10 {
			filled = 10
		}
		bar := strings.Repeat("#", filled) + strings.Repeat("-", 10-filled)

		kindTag := b.Label
		switch b.BucketType {
		case 1:
			kindTag = fmt.Sprintf("5시간 세션 (%s)", b.Label)
		case 2:
			kindTag = fmt.Sprintf("주간 한도 (%s)", b.Label)
		}

		out.WriteString(fmt.Sprintf("  - %s: [%s] 사용 %.1f%% / 남음 %.1f%%", kindTag, bar, b.UsedPercent, b.RemainingPercent))
		if b.MaxVal > 0 {
			out.WriteString(fmt.Sprintf(" (%d/%d 남음)", b.RemainingVal, b.MaxVal))
		}
		if b.ResetAt != "" {
			out.WriteString(fmt.Sprintf(" · 초기화: %s (%s)", b.ResetAt, b.ResetIn))
		}
		out.WriteByte('\n')
	}
	if strings.TrimSpace(sum.NoticeText) != "" {
		out.WriteString("  안내: " + strings.TrimSpace(sum.NoticeText) + "\n")
	}
	return strings.TrimRight(out.String(), "\n")
}

func (s *BridgeServer) handleUsage(ctx context.Context) bridgeToolCallResult {
	info, err := s.backend.GetUsageInfo(ctx)
	if err != nil {
		return bridgeErrorResult(fmt.Errorf("사용량 한도 조회 실패: %w", err))
	}
	sum := SummarizeUsage(info, time.Now())
	b, _ := json.MarshalIndent(map[string]any{
		"summary_text": FormatUsageText(sum),
		"usage":        sum,
	}, "", "  ")
	return bridgeTextResult(string(b))
}
