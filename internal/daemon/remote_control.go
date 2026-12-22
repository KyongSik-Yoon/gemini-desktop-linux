package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/localapi"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

const (
	maxRecentToolEvents          = 30
	maxObservedSessions          = 64
	maxObservedCallIDsPerSession = 256
)

type observedSession struct {
	callIDs   map[string]struct{}
	callOrder []string
}

// RemoteStatus는 현재 이 PC 원격 제어 데몬의 실시간 상태 스냅샷을 반환한다.
func (d *Daemon) RemoteStatus() localapi.RemoteStatusSnapshot {
	d.sessionMu.Lock()
	sessions := make([]string, 0, len(d.activeSessions))
	var runningSessions []string
	for rk, entry := range d.activeSessions {
		sessions = append(sessions, rk)
		if entry != nil && !entry.isIdle && (entry.inToolCall || entry.turnActive) {
			runningSessions = append(runningSessions, rk)
		}
	}
	d.sessionMu.Unlock()
	sort.Strings(sessions)
	sort.Strings(runningSessions)

	d.statusMu.RLock()
	curTool := d.currentTool
	curArgs := d.currentToolArgs
	lastSync := d.lastSyncUnix
	events := make([]robin.ToolExecEvent, len(d.recentEvents))
	copy(events, d.recentEvents)
	d.statusMu.RUnlock()

	enabled := d.cfg.IsRemoteEnabled()
	folders := d.cfg.CloneConnectedFolders()
	cfgMCPs := d.cfg.CloneMCPServers()
	mcps := make([]localapi.RemoteMCPServerStatus, 0, len(cfgMCPs))
	for _, m := range cfgMCPs {
		mcps = append(mcps, localapi.RemoteMCPServerStatus{
			ServerID:    m.ServerID,
			DisplayName: m.DisplayName,
			Enabled:     m.Enabled,
		})
	}

	punctualConnected := false
	if d.watcher != nil {
		punctualConnected = d.watcher.IsConnected()
	}
	toolCount := 0
	if d.robinCli != nil {
		toolCount = d.robinCli.ToolCount()
	}

	return localapi.RemoteStatusSnapshot{
		DeviceID:          d.cfg.DeviceID,
		DeviceName:        d.cfg.DeviceName,
		RemoteEnabled:     enabled,
		PunctualConnected: punctualConnected,
		ActiveSessions:    sessions,
		RunningSessions:   runningSessions,
		CurrentTool:       curTool,
		CurrentToolArgs:   curArgs,
		ToolCount:         toolCount,
		ConnectedFolders:  folders,
		MCPServers:        mcps,
		RecentEvents:      events,
		LastSyncUnix:      lastSync,
		ComputerUse:       d.ComputerUse().State(),
	}
}

// SubscribeRemoteEvents는 원격 도구 실행 및 연결 상태 변경 이벤트 채널을 구독한다.
func (d *Daemon) SubscribeRemoteEvents() (<-chan robin.ToolExecEvent, func()) {
	ch := make(chan robin.ToolExecEvent, 32)
	d.statusMu.Lock()
	if d.subscribers == nil {
		d.subscribers = make(map[chan robin.ToolExecEvent]struct{})
	}
	d.subscribers[ch] = struct{}{}
	d.statusMu.Unlock()

	unsub := func() {
		d.statusMu.Lock()
		delete(d.subscribers, ch)
		d.statusMu.Unlock()
	}
	return ch, unsub
}

func (d *Daemon) recordObservedSessionLocked(sessionID, callID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	if d.observedSessions == nil {
		d.observedSessions = make(map[string]*observedSession)
	}
	obs, exists := d.observedSessions[sessionID]
	if !exists {
		if len(d.observedSessionOrder) >= maxObservedSessions {
			evict := d.observedSessionOrder[0]
			d.observedSessionOrder = d.observedSessionOrder[1:]
			delete(d.observedSessions, evict)
		}
		obs = &observedSession{
			callIDs: make(map[string]struct{}),
		}
		d.observedSessions[sessionID] = obs
		d.observedSessionOrder = append(d.observedSessionOrder, sessionID)
	}
	callID = strings.TrimSpace(callID)
	if callID == "" {
		return
	}
	if _, seen := obs.callIDs[callID]; seen {
		return
	}
	if len(obs.callOrder) >= maxObservedCallIDsPerSession {
		evictCall := obs.callOrder[0]
		obs.callOrder = obs.callOrder[1:]
		delete(obs.callIDs, evictCall)
	}
	obs.callIDs[callID] = struct{}{}
	obs.callOrder = append(obs.callOrder, callID)
}

// AnnotateToolActivities는 데몬이 실제로 연결·관찰한 세션에서 PC로 도착하지 않은
// client:* 도구 호출에 PolicyBlocked = true를 마킹한다.
// 관찰하지 않은 세션(재시작 이전 과거 대화·다른 기기), 비-client 도구, ID가 비어 있는 항목은 건드리지 않는다.
func (d *Daemon) AnnotateToolActivities(convID string, acts []proto.RemoteToolActivity) {
	convID = strings.TrimSpace(convID)
	if convID == "" || len(acts) == 0 {
		return
	}
	d.statusMu.RLock()
	obs := d.observedSessions[convID]
	if obs == nil {
		d.statusMu.RUnlock()
		return
	}
	for i := range acts {
		if !acts[i].IsClientTool() || acts[i].ID == "" {
			continue
		}
		if _, received := obs.callIDs[acts[i].ID]; !received {
			acts[i].PolicyBlocked = true
		}
	}
	d.statusMu.RUnlock()
}

func (d *Daemon) recordToolEvent(ev robin.ToolExecEvent) {
	if ev.TimestampUnix == 0 {
		ev.TimestampUnix = time.Now().Unix()
	}

	if sid := strings.TrimSpace(ev.SessionID); sid != "" {
		switch ev.Phase {
		case "started":
			d.sessionMu.Lock()
			if entry := d.activeSessions[sid]; entry != nil {
				entry.isIdle = false
				entry.turnActive = true
			}
			d.sessionMu.Unlock()
		case "turn_completed", "session_ended":
			d.ComputerUse().EndTurn(sid)
			d.sessionMu.Lock()
			if entry := d.activeSessions[sid]; entry != nil {
				entry.turnActive = false
				entry.inToolCall = false
			}
			d.sessionMu.Unlock()
		}
	}

	d.statusMu.Lock()
	switch ev.Phase {
	case "session_connected", "started", "finished", "error", "turn_completed":
		d.recordObservedSessionLocked(ev.SessionID, ev.CallID)
	}
	switch ev.Phase {
	case "started":
		d.currentTool = ev.ToolName
		d.currentToolArgs = ev.ArgsBrief
	case "finished", "error", "session_ended", "turn_completed":
		if ev.Phase == "session_ended" || ev.Phase == "turn_completed" || d.currentTool == ev.ToolName {
			d.currentTool = ""
			d.currentToolArgs = ""
		}
	}
	// 상태 알림이나 세션 수명 이벤트가 아닌 실제 원격 도구 호출만 최근 이력에 보관
	if ev.Phase != "status_changed" && ev.ToolName != "remote_session" {
		d.recentEvents = append(d.recentEvents, ev)
		if len(d.recentEvents) > maxRecentToolEvents {
			d.recentEvents = d.recentEvents[len(d.recentEvents)-maxRecentToolEvents:]
		}
	}
	for ch := range d.subscribers {
		select {
		case ch <- ev:
		default:
		}
	}
	d.statusMu.Unlock()
}

func (d *Daemon) notifyStatusChanged(toolName string) {
	d.recordToolEvent(robin.ToolExecEvent{
		ToolName:      toolName,
		Phase:         "status_changed",
		TimestampUnix: time.Now().Unix(),
	})
}

func (d *Daemon) notifyConversationUpdated(convID string) {
	d.recordToolEvent(robin.ToolExecEvent{
		SessionID:     convID,
		ToolName:      "conversations_updated",
		Phase:         "status_changed",
		TimestampUnix: time.Now().Unix(),
	})
}

func (d *Daemon) markSynced() {
	d.statusMu.Lock()
	d.lastSyncUnix = time.Now().Unix()
	d.statusMu.Unlock()
}

func (d *Daemon) cancelAllSessions() {
	d.sessionMu.Lock()
	for rk, entry := range d.activeSessions {
		if entry != nil {
			entry.stopHintWatchdogLocked()
			if entry.cancel != nil {
				entry.cancel()
			}
		}
		delete(d.activeSessions, rk)
	}
	d.sessionMu.Unlock()

	d.statusMu.Lock()
	d.currentTool = ""
	d.currentToolArgs = ""
	d.statusMu.Unlock()
}

// SetRemoteEnabled는 이 PC의 원격 제어 수신 활성화 상태를 전환하고 서버에 즉시 반영한다.
func (d *Daemon) SetRemoteEnabled(ctx context.Context, enabled bool) error {
	d.registerMu.Lock()
	defer d.registerMu.Unlock()

	d.cfgMu.RLock()
	prevEnabled := d.cfg.IsRemoteEnabled()
	d.cfgMu.RUnlock()

	if enabled {
		if _, err := d.doRegisterDevice(ctx); err != nil {
			return fmt.Errorf("기기 등록 실패: %w", err)
		}
		d.cfgMu.Lock()
		d.cfg.SetRemoteEnabled(true)
		saveErr := d.cfg.Save()
		if saveErr != nil {
			d.cfg.SetRemoteEnabled(prevEnabled)
			d.cfgMu.Unlock()
			return fmt.Errorf("설정 저장 실패: %w", saveErr)
		}
		d.cfgMu.Unlock()

		_ = d.doReportPresence(ctx)
		d.markSynced()
		fmt.Printf("[daemon] 원격 제어 활성화 및 서버 등록 완료\n")
	} else {
		if err := d.doUnregisterDevice(ctx); err != nil {
			return fmt.Errorf("기기 등록 해제 실패: %w", err)
		}
		d.cfgMu.Lock()
		d.cfg.SetRemoteEnabled(false)
		saveErr := d.cfg.Save()
		if saveErr != nil {
			d.cfg.SetRemoteEnabled(prevEnabled)
			d.cfgMu.Unlock()
			return fmt.Errorf("설정 저장 실패: %w", saveErr)
		}
		d.cfgMu.Unlock()

		d.cancelAllSessions()
		d.markSynced()
		fmt.Printf("[daemon] 원격 제어 비활성화 및 서버 등록 해제 완료\n")
	}
	d.notifyStatusChanged("remote_toggle")
	return nil
}

// ComputerUse는 화면 조작을 지키는 문지기다.
func (d *Daemon) ComputerUse() *computeruse.Guard {
	if d.executor == nil {
		return nil
	}
	return d.executor.ComputerUse()
}

// UpdateComputerUse는 컴퓨터 사용 설정을 저장하고, 켜짐이 바뀌면 서버에 바로 알린다.
func (d *Daemon) UpdateComputerUse(ctx context.Context, patch computeruse.SettingsPatch) error {
	before := d.cfg.GetComputerUse().Enabled
	if err := d.executor.ComputerUse().UpdateSettings(patch); err != nil {
		return err
	}
	if set := d.cfg.GetComputerUse(); !set.Enabled || !set.Chrome {
		d.chrome.Close()
	} else if patch.Chrome != nil && d.chrome.Need() == "" {
		go d.chrome.Prepare()
	}
	if d.cfg.GetComputerUse().Enabled == before || !d.cfg.IsRemoteEnabled() {
		return nil
	}
	// 저장은 이미 끝났고 문지기가 바로 막으므로, 등록이 실패해도 다음 주기 등록에 맡긴다.
	if _, err := d.doRegisterDevice(ctx); err != nil {
		fmt.Printf("[daemon] 컴퓨터 사용 설정 변경 후 RegisterDevice 경고: %v\n", err)
		return nil
	}
	d.markSynced()
	d.notifyStatusChanged("computer_use")
	return nil
}

// SyncRegistration은 현재 설정(허용 폴더·도구·MCP)을 서버에 즉시 재등록한다.
func (d *Daemon) SyncRegistration(ctx context.Context) error {
	d.cfgMu.RLock()
	enabled := d.cfg.IsRemoteEnabled()
	d.cfgMu.RUnlock()
	if !enabled {
		return fmt.Errorf("원격 제어가 꺼져 있습니다. 먼저 원격 연결을 켜세요")
	}
	if _, err := d.doRegisterDevice(ctx); err != nil {
		return fmt.Errorf("RegisterDevice 실패: %w", err)
	}
	_ = d.doReportPresence(ctx)
	d.markSynced()
	d.notifyStatusChanged("register_sync")
	return nil
}

func normalizeFolderPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fmt.Errorf("폴더 경로가 비어 있습니다")
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("잘못된 폴더 경로: %w", err)
	}
	return filepath.Clean(abs), nil
}

// AddConnectedFolder는 원격 허용 폴더를 추가·저장하고 원격 활성화 시 서버에 즉시 동기화한다.
func (d *Daemon) AddConnectedFolder(ctx context.Context, dir string) error {
	clean, err := normalizeFolderPath(dir)
	if err != nil {
		return err
	}
	st, err := os.Stat(clean)
	if err != nil {
		return fmt.Errorf("폴더를 찾을 수 없습니다 (%s): %w", clean, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("디렉터리가 아닙니다: %s", clean)
	}

	d.cfgMu.Lock()
	d.cfg.AddConnectedFolder(clean)
	enabled := d.cfg.IsRemoteEnabled()
	saveErr := d.cfg.Save()
	d.cfgMu.Unlock()
	if saveErr != nil {
		return fmt.Errorf("설정 저장 실패: %w", saveErr)
	}

	if enabled {
		if _, err := d.robinCli.RegisterDevice(ctx); err != nil {
			fmt.Printf("[daemon] 폴더 추가 후 RegisterDevice 경고: %v\n", err)
		} else {
			d.markSynced()
		}
	}
	d.notifyStatusChanged("folders_changed")
	return nil
}

// RemoveConnectedFolder는 원격 허용 폴더를 제거·저장하고 원격 활성화 시 서버에 즉시 동기화한다.
func (d *Daemon) RemoveConnectedFolder(ctx context.Context, dir string) error {
	clean, err := normalizeFolderPath(dir)
	if err != nil {
		return err
	}

	d.cfgMu.Lock()
	removed := d.cfg.RemoveConnectedFolder(clean, dir)
	if !removed {
		d.cfgMu.Unlock()
		return fmt.Errorf("목록에 없는 폴더입니다: %s", clean)
	}
	enabled := d.cfg.IsRemoteEnabled()
	saveErr := d.cfg.Save()
	d.cfgMu.Unlock()
	if saveErr != nil {
		return fmt.Errorf("설정 저장 실패: %w", saveErr)
	}

	if enabled {
		if _, err := d.robinCli.RegisterDevice(ctx); err != nil {
			fmt.Printf("[daemon] 폴더 삭제 후 RegisterDevice 경고: %v\n", err)
		} else {
			d.markSynced()
		}
	}
	d.notifyStatusChanged("folders_changed")
	return nil
}
