package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

func TestSubscribeUnsubscribeAndRecordToolEventNoPanic(t *testing.T) {
	d := &Daemon{
		cfg:            &config.Config{},
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		subscribers:    make(map[chan robin.ToolExecEvent]struct{}),
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_, unsub := d.SubscribeRemoteEvents()
				d.recordToolEvent(robin.ToolExecEvent{
					ToolName: "run_command",
					Phase:    "started",
				})
				unsub()
			}
		}()
	}
	wg.Wait()
}

func TestPendingWakeUpSurvivesToolCall(t *testing.T) {
	d := &Daemon{
		cfg:            &config.Config{},
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		subscribers:    make(map[chan robin.ToolExecEvent]struct{}),
	}

	var mu sync.Mutex
	var tokens []string
	d.sessionRunner = func(ctx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
		mu.Lock()
		tokens = append(tokens, routingToken)
		callNum := len(tokens)
		mu.Unlock()
		if callNum == 1 {
			hooks.OnToolCallStart()
			// 도구 실행 도중 후속 WakeUp 도착 시뮬레이션
			d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
				SessionRoutingKey: routingKey,
				RoutingToken:      "tok-2",
			})
			hooks.OnToolCallEnd()
		}
		return nil
	}

	d.handleWakeUpEvent(context.Background(), &proto.WakeUpEvent{
		SessionRoutingKey: "rk-1",
		RoutingToken:      "tok-1",
	})

	mu.Lock()
	defer mu.Unlock()
	if len(tokens) != 2 || tokens[0] != "tok-1" || tokens[1] != "tok-2" {
		t.Fatalf("도구 실행 중 도착한 후속 WakeUp이 승계되어야 함: got %v", tokens)
	}
}

func TestSetRemoteEnabledConsistencyAndRollback(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)

	cfg := &config.Config{DeviceID: "DEV-TEST"}
	cfg.SetRemoteEnabled(false)

	// 1) RegisterDevice 실패 시 메모리와 config.json 모두 false를 유지해야 함
	d := &Daemon{
		cfg:            cfg,
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		subscribers:    make(map[chan robin.ToolExecEvent]struct{}),
		registerDeviceFn: func(ctx context.Context) (*proto.RegisterDeviceResult, error) {
			return nil, errors.New("rpc unavailable")
		},
		unregisterDeviceFn: func(ctx context.Context) error {
			return errors.New("unregister failed")
		},
		reportPresenceFn: func(ctx context.Context) error { return nil },
	}

	if err := d.SetRemoteEnabled(context.Background(), true); err == nil {
		t.Fatal("RegisterDevice 실패 시 에러를 반환해야 함")
	}
	if cfg.IsRemoteEnabled() {
		t.Fatal("RegisterDevice 실패 후 메모리 RemoteEnabled가 true로 변경되면 안 됨")
	}

	// 2) RegisterDevice 성공 시 true로 저장됨
	d.registerDeviceFn = func(ctx context.Context) (*proto.RegisterDeviceResult, error) {
		return &proto.RegisterDeviceResult{TargetSurface: 1}, nil
	}
	if err := d.SetRemoteEnabled(context.Background(), true); err != nil {
		t.Fatalf("SetRemoteEnabled(true) 실패: %v", err)
	}
	if !cfg.IsRemoteEnabled() {
		t.Fatal("SetRemoteEnabled(true) 성공 후 true여야 함")
	}

	// 3) UnregisterDevice 실패 시 true 상태가 유지되어야 함
	if err := d.SetRemoteEnabled(context.Background(), false); err == nil {
		t.Fatal("UnregisterDevice 실패 시 에러를 반환해야 함")
	}
	if !cfg.IsRemoteEnabled() {
		t.Fatal("UnregisterDevice 실패 후 메모리 RemoteEnabled가 false로 변경되면 안 됨")
	}

	// 4) RPC 성공 후 config.json 저장이 실패하면 메모리 상태가 이전 값으로 롤백되어야 함
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockerFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", blockerFile)
	d.unregisterDeviceFn = func(ctx context.Context) error { return nil }

	if err := d.SetRemoteEnabled(context.Background(), false); err == nil {
		t.Fatal("config.json 저장 실패 시 에러를 반환해야 함")
	}
	if !cfg.IsRemoteEnabled() {
		t.Fatal("config.json 저장 실패 시 메모리 RemoteEnabled가 기존 값(true)으로 롤백되어야 함")
	}
}

// 스스로 도는 등록이 진행 중일 때 끄면, 늦게 도착한 등록이 방금 뺀 기기를 되살리면 안 된다.
func TestDisableDuringRegisterLeavesDeviceUnregistered(t *testing.T) {
	for name, register := range map[string]func(*Daemon, context.Context){
		"주기 등록": (*Daemon).runPeriodicRegisterOnce,
		"시작 등록": (*Daemon).registerWithBackoff,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			cfg := &config.Config{DeviceID: "DEV-TEST"}
			cfg.SetRemoteEnabled(true)

			var onServer atomic.Bool // 서버 목록에 이 기기가 있는지
			var regCalls atomic.Int32
			started, release := make(chan struct{}), make(chan struct{})
			d := &Daemon{
				cfg:            cfg,
				activeSessions: make(map[string]*sessionEntry),
				subscribers:    make(map[chan robin.ToolExecEvent]struct{}),
				registerDeviceFn: func(ctx context.Context) (*proto.RegisterDeviceResult, error) {
					if regCalls.Add(1) == 1 {
						close(started)
					}
					<-release
					onServer.Store(true)
					return &proto.RegisterDeviceResult{TargetSurface: 9}, nil
				},
				unregisterDeviceFn: func(ctx context.Context) error {
					onServer.Store(false)
					return nil
				},
				reportPresenceFn: func(ctx context.Context) error { return nil },
			}

			registered := make(chan struct{})
			go func() {
				register(d, context.Background())
				close(registered)
			}()
			<-started

			disabled := make(chan error, 1)
			go func() { disabled <- d.SetRemoteEnabled(context.Background(), false) }()
			time.Sleep(20 * time.Millisecond) // 끄기가 등록을 앞지를 틈을 준다
			close(release)
			<-registered
			if err := <-disabled; err != nil {
				t.Fatalf("SetRemoteEnabled(false) 실패: %v", err)
			}
			if onServer.Load() {
				t.Fatal("원격 제어를 껐는데 기기가 서버 목록에 되살아남")
			}

			register(d, context.Background())
			if got := regCalls.Load(); got != 1 {
				t.Fatalf("꺼진 상태에서 RegisterDevice가 호출됨: got=%d want=1", got)
			}
		})
	}
}

func TestAnnotateToolActivitiesAndFalsePositivePrevention(t *testing.T) {
	cfg := &config.Config{DeviceID: "DEV-OBS", DeviceName: "LinuxBox"}
	d := &Daemon{
		cfg:            cfg,
		activeSessions: make(map[string]*sessionEntry),
		subscribers:    make(map[chan robin.ToolExecEvent]struct{}),
	}

	// 1) 관찰하지 않은 세션(과거 대화/다른 기기)은 오탐하지 않아야 한다.
	pastActs := []proto.RemoteToolActivity{
		{ID: "call_old_1", Name: "write_to_file", Namespace: "client", ToolName: "write_to_file"},
	}
	d.AnnotateToolActivities("c_past", pastActs)
	if pastActs[0].PolicyBlocked {
		t.Fatal("관찰하지 않은 과거 세션에서 PolicyBlocked가 오탐됨")
	}

	// 2) status_changed(conversations_updated)만 수신한 세션도 관찰 세션으로 간주하면 안 된다.
	d.notifyConversationUpdated("c_other_dev")
	otherActs := []proto.RemoteToolActivity{
		{ID: "call_other_1", Name: "run_command", Namespace: "client", ToolName: "run_command"},
	}
	d.AnnotateToolActivities("c_other_dev", otherActs)
	if otherActs[0].PolicyBlocked {
		t.Fatal("status_changed만 수신한 다른 기기 세션에서 PolicyBlocked가 오탐됨")
	}

	// 3) 실제 ExecuteRemoteTools 연결 및 도구 호출을 관찰한 세션:
	//    수신된 call_id는 통과, 미수신 client:* 호출만 PolicyBlocked=true 마킹.
	d.recordToolEvent(robin.ToolExecEvent{
		SessionID: "c_live",
		ToolName:  "remote_session",
		Phase:     "session_connected",
	})
	d.recordToolEvent(robin.ToolExecEvent{
		SessionID: "c_live",
		CallID:    "call_ok",
		ToolName:  "view_file",
		Phase:     "started",
	})

	acts := []proto.RemoteToolActivity{
		{ID: "call_ok", Name: "view_file", Namespace: "client", ToolName: "view_file"},
		{ID: "call_blocked", Name: "write_to_file", Namespace: "client", ToolName: "write_to_file"},
		{ID: "call_search", Name: "Google Search", Namespace: "google", ToolName: "search"},
		{ID: "", Name: "run_command", Namespace: "client", ToolName: "run_command"},
	}
	d.AnnotateToolActivities("c_live", acts)
	if acts[0].PolicyBlocked {
		t.Fatal("실제 수신된 call_ok는 차단으로 표시되면 안 됨")
	}
	if !acts[1].PolicyBlocked {
		t.Fatal("관찰 세션에서 미수신된 client:* call_blocked는 PolicyBlocked=true여야 함")
	}
	if acts[2].PolicyBlocked {
		t.Fatal("비-client 네임스페이스 도구(Google Search)는 차단으로 표시되면 안 됨")
	}
	if acts[3].PolicyBlocked {
		t.Fatal("ID가 비어 있는 항목은 오탐 방지를 위해 차단으로 표시되면 안 됨")
	}

	// 4) 메모리 상한(세션 수 / 세션당 call_id 수) bounded 유지 검증
	for i := 0; i < maxObservedSessions+10; i++ {
		d.recordToolEvent(robin.ToolExecEvent{
			SessionID: "c_bound_" + string(rune('A'+i%26)) + "_" + time.Duration(i).String(),
			Phase:     "session_connected",
		})
	}
	d.statusMu.RLock()
	sessCount := len(d.observedSessions)
	d.statusMu.RUnlock()
	if sessCount > maxObservedSessions {
		t.Fatalf("관찰 세션 수 상한 초과: got=%d max=%d", sessCount, maxObservedSessions)
	}

	for i := 0; i < maxObservedCallIDsPerSession+20; i++ {
		d.recordToolEvent(robin.ToolExecEvent{
			SessionID: "c_call_bound",
			CallID:    "cid_" + time.Duration(i).String(),
			Phase:     "started",
		})
	}
	d.statusMu.RLock()
	callCount := len(d.observedSessions["c_call_bound"].callIDs)
	d.statusMu.RUnlock()
	if callCount > maxObservedCallIDsPerSession {
		t.Fatalf("세션당 call_id 수 상한 초과: got=%d max=%d", callCount, maxObservedCallIDsPerSession)
	}
}

func TestRemoteStatusRunningSessionsExcludesIdleStreams(t *testing.T) {
	cfg := &config.Config{DeviceID: "DEV-RUN", DeviceName: "LinuxBox"}
	d := &Daemon{
		cfg: cfg,
		activeSessions: map[string]*sessionEntry{
			"c_dummy_idle":    {id: 1, isIdle: true, hadToolCall: true, turnActive: false},
			"c_dummy_probing": {id: 2, isIdle: false, hadToolCall: false, inToolCall: false, turnActive: false},
			"c_dummy_running": {id: 3, isIdle: false, hadToolCall: true, inToolCall: false, turnActive: true},
			"c_dummy_tool":    {id: 4, isIdle: false, hadToolCall: true, inToolCall: true, turnActive: true},
		},
		subscribers: make(map[chan robin.ToolExecEvent]struct{}),
	}

	snap := d.RemoteStatus()
	if len(snap.ActiveSessions) != 4 {
		t.Fatalf("ActiveSessions 4건 기대, got=%v", snap.ActiveSessions)
	}
	if len(snap.RunningSessions) != 2 || snap.RunningSessions[0] != "c_dummy_running" || snap.RunningSessions[1] != "c_dummy_tool" {
		t.Fatalf("유휴/프로브 세션은 제외되고 실행 중 2건만 포함되어야 함: got=%v", snap.RunningSessions)
	}

	// turn_completed 수신 시 즉시 RunningSessions에서 해제되어야 한다.
	d.recordToolEvent(robin.ToolExecEvent{
		SessionID: "c_dummy_running",
		ToolName:  "remote_session",
		Phase:     "turn_completed",
	})
	snapAfter := d.RemoteStatus()
	if len(snapAfter.RunningSessions) != 1 || snapAfter.RunningSessions[0] != "c_dummy_tool" {
		t.Fatalf("turn_completed 후 c_dummy_running이 해제되어야 함: got=%v", snapAfter.RunningSessions)
	}
}
