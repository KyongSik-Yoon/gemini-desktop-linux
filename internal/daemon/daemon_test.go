package daemon

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

func TestHandleWakeUpPreservesHandshakeSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var runCount atomic.Int32
	hintStarted := make(chan struct{})
	finishHint := make(chan struct{})
	hintDone := make(chan struct{})
	var hintCanceled atomic.Bool

	d := &Daemon{
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			n := runCount.Add(1)
			if n == 1 {
				close(hintStarted)
				select {
				case <-sCtx.Done():
					hintCanceled.Store(true)
					return sCtx.Err()
				case <-finishHint:
					if hooks.OnToolCallStart != nil {
						hooks.OnToolCallStart()
					}
					if hooks.OnToolCallEnd != nil {
						hooks.OnToolCallEnd()
					}
					return nil
				}
			}
			return nil
		},
	}

	go func() {
		d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
			SessionRoutingKey: "c_race1",
			IsClientSyncHint:  true,
		})
		close(hintDone)
	}()

	<-hintStarted

	// 힌트 세션 시작 직후 도착한 WakeUp은 기존 세션을 취소하지 않고 보존해야 한다.
	d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
		SessionRoutingKey: "c_race1",
		RoutingToken:      "tok_first",
	})

	if hintCanceled.Load() {
		t.Fatal("초기 핸드셰이크 중인 힌트 세션이 후속 WakeUp에 의해 취소되었습니다")
	}
	if got := runCount.Load(); got != 1 {
		t.Fatalf("세션 실행 횟수 불일치: got=%d, want=1", got)
	}

	close(finishHint)
	<-hintDone

	if got := runCount.Load(); got != 1 {
		t.Fatalf("도구 호출을 완료한 세션 뒤에 불필요한 재실행이 발생했습니다: runCount=%d", got)
	}
}

func TestHandleWakeUpResumesPendingAfterEarlyExit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var calls []string
	firstStarted := make(chan struct{})
	allowFirstExit := make(chan struct{})
	secondDone := make(chan struct{})

	d := &Daemon{
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			mu.Lock()
			calls = append(calls, routingToken)
			idx := len(calls)
			mu.Unlock()
			if idx == 1 {
				close(firstStarted)
				<-allowFirstExit
				// 도구 호출 없이(connected=false 모사) 조기 종료
				return nil
			}
			close(secondDone)
			return nil
		},
	}

	doneFirstGoroutine := make(chan struct{})
	go func() {
		d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
			SessionRoutingKey: "c_early1",
			IsClientSyncHint:  true,
		})
		close(doneFirstGoroutine)
	}()

	<-firstStarted
	d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
		SessionRoutingKey: "c_early1",
		RoutingToken:      "tok_pending_99",
	})
	close(allowFirstExit)

	select {
	case <-secondDone:
	case <-time.After(time.Second):
		t.Fatal("조기 종료된 힌트 세션 이후 보류된 WakeUp(tok_pending_99)이 승계 실행되지 않았습니다")
	}
	<-doneFirstGoroutine

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || calls[0] != "" || calls[1] != "tok_pending_99" {
		t.Fatalf("실행 토큰 이력 불일치: %v", calls)
	}
}

func TestHandleWakeUpReplacesIdleSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	enteredIdle := make(chan struct{})
	firstCanceled := make(chan struct{})
	secondDone := make(chan struct{})
	var mu sync.Mutex
	var calls []string

	d := &Daemon{
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			mu.Lock()
			calls = append(calls, routingToken)
			idx := len(calls)
			mu.Unlock()
			if idx == 1 {
				if hooks.OnToolCallStart != nil {
					hooks.OnToolCallStart()
				}
				if hooks.OnToolCallEnd != nil {
					hooks.OnToolCallEnd()
				}
				if hooks.OnIdle != nil {
					hooks.OnIdle(true)
				}
				close(enteredIdle)
				<-sCtx.Done()
				close(firstCanceled)
				return sCtx.Err()
			}
			close(secondDone)
			return nil
		},
	}

	go d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
		SessionRoutingKey: "c_idle1",
		RoutingToken:      "tok_turn1",
	})

	<-enteredIdle

	go d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
		SessionRoutingKey: "c_idle1",
		RoutingToken:      "tok_turn2",
	})

	select {
	case <-firstCanceled:
	case <-time.After(time.Second):
		t.Fatal("유휴 대기 세션이 새 WakeUp 수신 시 취소되지 않았습니다")
	}
	select {
	case <-secondDone:
	case <-time.After(time.Second):
		t.Fatal("유휴 대기 세션 교체 후 새 WakeUp 세션이 실행되지 않았습니다")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 || calls[0] != "tok_turn1" || calls[1] != "tok_turn2" {
		t.Fatalf("실행 순서 불일치: %v", calls)
	}
}

func TestRegisterWithBackoffRecoversAndReportsPresence(t *testing.T) {
	var regAttempts atomic.Int32
	var presenceCalls atomic.Int32

	d := &Daemon{
		cfg:                &config.Config{},
		activeSessions:     make(map[string]*sessionEntry),
		lastHintProbe:      make(map[string]time.Time),
		subscribers:        make(map[chan robin.ToolExecEvent]struct{}),
		initialRetryDelays: []time.Duration{5 * time.Millisecond, 10 * time.Millisecond},
		registerDeviceFn: func(ctx context.Context) (*proto.RegisterDeviceResult, error) {
			n := regAttempts.Add(1)
			if n < 3 {
				return nil, errors.New("offline")
			}
			return &proto.RegisterDeviceResult{TargetSurface: 9, DeliveryAddress: "secret-addr"}, nil
		},
		reportPresenceFn: func(ctx context.Context) error {
			presenceCalls.Add(1)
			return nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	d.registerWithBackoff(ctx)

	if got := regAttempts.Load(); got != 3 {
		t.Fatalf("RegisterDevice 재시도 횟수 불일치: got=%d want=3", got)
	}
	if got := presenceCalls.Load(); got != 1 {
		t.Fatalf("등록 성공 후 Presence 보고가 1회 호출되어야 함: got=%d", got)
	}
	if d.RemoteStatus().LastSyncUnix == 0 {
		t.Fatal("등록 성공 후 LastSyncUnix가 갱신되어야 함")
	}
}

func TestSessionSeqIsolatedPerDaemonInstance(t *testing.T) {
	d1 := &Daemon{
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
	}
	d2 := &Daemon{
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func(k string) {
			defer wg.Done()
			_, e, ok := d1.acquireWakeUpSession(context.Background(), k, "t")
			if ok {
				d1.releaseSession(k, e.id)
			}
		}("rk-a-" + string(rune('0'+i)))
		go func(k string) {
			defer wg.Done()
			_, e, ok := d2.acquireWakeUpSession(context.Background(), k, "t")
			if ok {
				d2.releaseSession(k, e.id)
			}
		}("rk-b-" + string(rune('0'+i)))
	}
	wg.Wait()

	if d1.sessionSeq.Load() != 4 || d2.sessionSeq.Load() != 4 {
		t.Fatalf("인스턴스별 sessionSeq가 독립적으로 4여야 함: d1=%d d2=%d", d1.sessionSeq.Load(), d2.sessionSeq.Load())
	}
}

func TestDaemonCloseIdempotent(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	cfg := &config.Config{
		DeviceID:   "TEST-DEV-CLOSE",
		DeviceName: "TestLinux",
	}
	d := New(cfg, auth.NewManager())
	if d.executor == nil || d.mcpReg == nil {
		t.Fatal("New()는 executor와 mcpReg를 Daemon 필드에 보관해야 합니다")
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d.Close()
		}()
	}
	wg.Wait()
	// 재호출 및 nil 필드 인스턴스에서도 패닉 없이 멱등해야 한다.
	d.Close()
	(&Daemon{}).Close()
	var nilDaemon *Daemon
	nilDaemon.Close()
}

func TestRenderSystemdUserServiceUnitEscaping(t *testing.T) {
	exePath := `/opt/my "quoted"\dir/100%bin/gemini-remote`
	pathEnv := `/usr/local/bin:/home/user/dir with space:/opt/a"b\c%d` + "\nInjected=1"

	unit := renderSystemdUserServiceUnit(exePath, pathEnv)

	wantExec := `ExecStart="/opt/my \"quoted\"\\dir/100%%bin/gemini-remote" serve`
	if !strings.Contains(unit, wantExec) {
		t.Fatalf("ExecStart 이스케이프 불일치:\nwant=%s\ngot:\n%s", wantExec, unit)
	}
	wantEnv := `Environment="PATH=/usr/local/bin:/home/user/dir with space:/opt/a\"b\\c%%dInjected=1"`
	if !strings.Contains(unit, wantEnv) {
		t.Fatalf("Environment PATH 이스케이프 불일치:\nwant=%s\ngot:\n%s", wantEnv, unit)
	}
	if strings.Contains(unit, "\nInjected=1") {
		t.Fatalf("개행 문자가 유닛 지시문으로 주입되었습니다:\n%s", unit)
	}
}

func TestIdleHintWatchdogTriggersRefreshOnSilentStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	enteredIdle := make(chan struct{})
	refreshReceived := make(chan struct{}, 2)

	d := &Daemon{
		activeSessions:       make(map[string]*sessionEntry),
		lastHintProbe:        make(map[string]time.Time),
		hintRecoveryDelay:    60 * time.Millisecond,
		hintRecoveryMinIdle:  20 * time.Millisecond,
		hintRecoveryCooldown: 500 * time.Millisecond,
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			if hooks.OnIdle != nil {
				hooks.OnIdle(true)
			}
			close(enteredIdle)
			for {
				select {
				case <-sCtx.Done():
					return sCtx.Err()
				case <-hooks.RefreshCh:
					refreshReceived <- struct{}{}
				}
			}
		},
	}

	done := make(chan struct{})
	go func() {
		d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
			SessionRoutingKey: "c_ghost1",
			RoutingToken:      "tok_1",
		})
		close(done)
	}()

	<-enteredIdle
	// minIdle(20ms) 경과 대기 후 ClientSync 힌트 4건 연속 수신 모사
	time.Sleep(35 * time.Millisecond)
	for i := 0; i < 4; i++ {
		d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
			SessionRoutingKey: "c_ghost1",
			IsClientSyncHint:  true,
		})
	}

	select {
	case <-refreshReceived:
	case <-time.After(time.Second):
		t.Fatal("유휴 스트림에서 ClientSync 힌트 후 무응답인데 RefreshCh 갱신 신호가 오지 않았습니다")
	}

	// 쿨다운 내 추가 힌트에는 중복 발동하지 않아야 한다.
	d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
		SessionRoutingKey: "c_ghost1",
		IsClientSyncHint:  true,
	})
	select {
	case <-refreshReceived:
		t.Fatal("쿨다운 이내 중복 힌트에 대해 RefreshCh가 두 번 발동했습니다")
	case <-time.After(150 * time.Millisecond):
	}

	cancel()
	<-done
}

func TestIdleHintWatchdogCanceledWhenToolCallArrives(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	enteredIdle := make(chan struct{})
	triggerTool := make(chan struct{})
	refreshReceived := make(chan struct{}, 1)

	d := &Daemon{
		activeSessions:       make(map[string]*sessionEntry),
		lastHintProbe:        make(map[string]time.Time),
		hintRecoveryDelay:    100 * time.Millisecond,
		hintRecoveryMinIdle:  10 * time.Millisecond,
		hintRecoveryCooldown: 500 * time.Millisecond,
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			if hooks.OnIdle != nil {
				hooks.OnIdle(true)
			}
			close(enteredIdle)
			for {
				select {
				case <-sCtx.Done():
					return sCtx.Err()
				case <-triggerTool:
					if hooks.OnToolCallStart != nil {
						hooks.OnToolCallStart()
					}
					if hooks.OnToolCallEnd != nil {
						hooks.OnToolCallEnd()
					}
				case <-hooks.RefreshCh:
					refreshReceived <- struct{}{}
				}
			}
		},
	}

	done := make(chan struct{})
	go func() {
		d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
			SessionRoutingKey: "c_healthy1",
			RoutingToken:      "tok_1",
		})
		close(done)
	}()

	<-enteredIdle
	time.Sleep(25 * time.Millisecond)
	d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
		SessionRoutingKey: "c_healthy1",
		IsClientSyncHint:  true,
	})

	// 워치독 만료(100ms) 전에 도구 호출이 정상 도착
	time.Sleep(30 * time.Millisecond)
	close(triggerTool)

	select {
	case <-refreshReceived:
		t.Fatal("도구 호출이 정상 도착했는데도 유휴 힌트 워치독이 RefreshCh를 발동했습니다")
	case <-time.After(180 * time.Millisecond):
	}

	cancel()
	<-done
}

func TestIdleHintWatchdogIgnoresImmediatePostTurnSyncHint(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	enteredIdle := make(chan struct{})
	refreshReceived := make(chan struct{}, 1)

	d := &Daemon{
		activeSessions:       make(map[string]*sessionEntry),
		lastHintProbe:        make(map[string]time.Time),
		hintRecoveryDelay:    50 * time.Millisecond,
		hintRecoveryMinIdle:  200 * time.Millisecond,
		hintRecoveryCooldown: 500 * time.Millisecond,
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			if hooks.OnIdle != nil {
				hooks.OnIdle(true)
			}
			close(enteredIdle)
			select {
			case <-sCtx.Done():
				return sCtx.Err()
			case <-hooks.RefreshCh:
				refreshReceived <- struct{}{}
				<-sCtx.Done()
				return sCtx.Err()
			}
		},
	}

	done := make(chan struct{})
	go func() {
		d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
			SessionRoutingKey: "c_post_turn",
			RoutingToken:      "tok_1",
		})
		close(done)
	}()

	<-enteredIdle
	// 유휴 진입 직후(minIdle 200ms 미만) 들어온 턴 종료 동기화 힌트는 무시해야 한다.
	d.handleWakeUpEvent(ctx, &proto.WakeUpEvent{
		SessionRoutingKey: "c_post_turn",
		IsClientSyncHint:  true,
	})

	select {
	case <-refreshReceived:
		t.Fatal("턴 종료 직후 동기화 힌트에 대해 워치독이 불필요하게 발동했습니다")
	case <-time.After(150 * time.Millisecond):
	}

	cancel()
	<-done
}

func TestEnsureProactiveSessionStartsOnceAndReuses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := &config.Config{}
	cfg.SetRemoteEnabled(true)
	started := make(chan robin.SessionHooks, 2)
	var starts atomic.Int32
	d := &Daemon{
		cfg:            cfg,
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			starts.Add(1)
			started <- hooks
			<-sCtx.Done()
			return sCtx.Err()
		},
	}
	d.setServeCtx(ctx)
	defer d.setServeCtx(nil)

	if !d.EnsureProactiveSession("c_local_1") {
		t.Fatal("첫 선제 세션 시작이 실패했습니다")
	}
	if !d.EnsureProactiveSession("c_local_1") {
		t.Fatal("중복 선제 세션 재사용이 실패했습니다")
	}

	select {
	case hooks := <-started:
		if !hooks.Proactive {
			t.Fatal("선제 세션에 Proactive=true 훅이 전달되지 않았습니다")
		}
	case <-time.After(time.Second):
		t.Fatal("선제 세션 실행이 시작되지 않았습니다")
	}
	time.Sleep(50 * time.Millisecond)
	if got := starts.Load(); got != 1 {
		t.Fatalf("중복 호출 시 기존 세션을 재사용해야 함: starts=%d", got)
	}

	d.cfg.SetRemoteEnabled(false)
	if d.EnsureProactiveSession("c_disabled") {
		t.Fatal("원격 제어 비활성 상태에서는 선제 세션을 거부해야 합니다")
	}
}

func TestStoppedConversationAcceptsToolsAgainOnNextQuestion(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := &config.Config{}
	cfg.SetRemoteEnabled(true)
	d := &Daemon{
		cfg:            cfg,
		executor:       tools.NewExecutor(cfg, nil, nil, nil),
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			<-sCtx.Done()
			return sCtx.Err()
		},
	}
	defer d.executor.Close()
	d.setServeCtx(ctx)
	defer d.setServeCtx(nil)

	refused := func(conv string) bool {
		_, failed := d.executor.ExecuteCall(ctx, tools.CallRequest{
			Name: "run_command", SessionID: conv, Args: map[string]any{"command": "true", "working_directory": t.TempDir()},
		}, false).Response["error"]
		return failed
	}
	d.EnsureProactiveSession("c_1")
	d.StopConversation("c_1")
	if !refused("c_1") {
		t.Fatal("멈춘 대화의 도구 호출을 거절해야 합니다")
	}
	d.EnsureProactiveSession("c_2")
	if !refused("c_1") || refused("c_2") {
		t.Fatal("다른 대화에 질문했다고 멈춘 대화가 풀리면 안 됩니다")
	}
	if !d.EnsureProactiveSession("c_1") || refused("c_1") {
		t.Fatal("같은 대화에 다시 질문하면 도구 호출을 받아야 합니다")
	}
}

func TestDefaultPeriodicIntervals(t *testing.T) {
	d := &Daemon{}
	if got := d.getRegisterInterval(); got != 5*time.Minute {
		t.Fatalf("기본 RegisterDevice 주기 불일치: got=%v want=%v", got, 5*time.Minute)
	}
	if defaultRegisterInterval != 5*time.Minute {
		t.Fatalf("defaultRegisterInterval 불일치: got=%v want=%v", defaultRegisterInterval, 5*time.Minute)
	}
	if got := d.getPresenceInterval(); got != 2*time.Minute {
		t.Fatalf("기본 ReportClientPresence 주기 불일치: got=%v want=%v", got, 2*time.Minute)
	}
}

func TestPeriodicRegisterEmitsSyncEventAndSkipsWhenDisabled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := &config.Config{}
	cfg.SetRemoteEnabled(true)

	var regCalls atomic.Int32
	d := &Daemon{
		cfg:              cfg,
		registerInterval: 15 * time.Millisecond,
		subscribers:      make(map[chan robin.ToolExecEvent]struct{}),
		registerDeviceFn: func(ctx context.Context) (*proto.RegisterDeviceResult, error) {
			regCalls.Add(1)
			return &proto.RegisterDeviceResult{TargetSurface: 1}, nil
		},
	}

	evCh, unsub := d.SubscribeRemoteEvents()
	defer unsub()

	done := make(chan struct{})
	go func() {
		d.runRegisterLoop(ctx)
		close(done)
	}()

	deadline := time.After(time.Second)
	gotSyncEvent := false
	for !gotSyncEvent {
		select {
		case ev := <-evCh:
			if ev.Phase == "status_changed" && ev.ToolName == "register_sync" {
				gotSyncEvent = true
			}
		case <-deadline:
			t.Fatal("주기적 RegisterDevice 성공 후 register_sync 상태 이벤트가 발행되지 않았습니다")
		}
	}
	if d.RemoteStatus().LastSyncUnix == 0 {
		t.Fatal("주기적 RegisterDevice 성공 후 LastSyncUnix가 갱신되어야 합니다")
	}

	// 원격 제어 비활성화 후에는 추가 재등록이 호출되지 않아야 한다.
	d.cfgMu.Lock()
	d.cfg.SetRemoteEnabled(false)
	d.cfgMu.Unlock()
	time.Sleep(25 * time.Millisecond)
	countAfterDisable := regCalls.Load()
	time.Sleep(50 * time.Millisecond)
	if got := regCalls.Load(); got != countAfterDisable {
		t.Fatalf("원격 제어 비활성 상태에서 주기적 RegisterDevice가 호출되었습니다: before=%d after=%d", countAfterDisable, got)
	}

	cancel()
	<-done
}

func TestPeriodicRegisterSkipsDuringInitialBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := &config.Config{}
	cfg.SetRemoteEnabled(true)

	var regCalls atomic.Int32
	var allowSuccess atomic.Bool
	firstAttemptSeen := make(chan struct{})
	var firstOnce sync.Once

	d := &Daemon{
		cfg:                cfg,
		initialRetryDelays: []time.Duration{200 * time.Millisecond},
		registerInterval:   15 * time.Millisecond,
		subscribers:        make(map[chan robin.ToolExecEvent]struct{}),
		registerDeviceFn: func(ctx context.Context) (*proto.RegisterDeviceResult, error) {
			regCalls.Add(1)
			firstOnce.Do(func() { close(firstAttemptSeen) })
			if !allowSuccess.Load() {
				return nil, errors.New("offline")
			}
			return &proto.RegisterDeviceResult{TargetSurface: 1}, nil
		},
		reportPresenceFn: func(ctx context.Context) error {
			return nil
		},
	}

	d.initialRegistering.Store(true)
	backoffDone := make(chan struct{})
	go func() {
		d.registerWithBackoff(ctx)
		close(backoffDone)
	}()

	loopDone := make(chan struct{})
	go func() {
		d.runRegisterLoop(ctx)
		close(loopDone)
	}()

	<-firstAttemptSeen
	// 초기 백오프 대기(200ms) 동안 registerTicker(15ms)가 여러 번 발화해도 중복 호출되지 않아야 한다.
	time.Sleep(75 * time.Millisecond)
	if got := regCalls.Load(); got != 1 {
		t.Fatalf("초기 백오프 진행 중 registerTicker가 중복 RegisterDevice를 호출했습니다: got=%d want=1", got)
	}

	// 초기 등록이 성공해 종료되면 이후 주기적 재등록이 정상 재개되어야 한다.
	allowSuccess.Store(true)
	select {
	case <-backoffDone:
	case <-time.After(time.Second):
		t.Fatal("registerWithBackoff가 성공 후 종료되지 않았습니다")
	}

	countAfterBackoff := regCalls.Load()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if regCalls.Load() > countAfterBackoff {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if regCalls.Load() <= countAfterBackoff {
		t.Fatal("초기 백오프 종료 후 주기적 RegisterDevice가 재개되지 않았습니다")
	}

	cancel()
	<-loopDone
}

func TestSlowRegisterDoesNotBlockPresenceLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := &config.Config{}
	cfg.SetRemoteEnabled(true)

	registerStarted := make(chan struct{})
	releaseRegister := make(chan struct{})
	var regCalls atomic.Int32
	var presenceCalls atomic.Int32
	var startOnce sync.Once

	d := &Daemon{
		cfg:              cfg,
		presenceInterval: 15 * time.Millisecond,
		registerInterval: 15 * time.Millisecond,
		subscribers:      make(map[chan robin.ToolExecEvent]struct{}),
		registerDeviceFn: func(ctx context.Context) (*proto.RegisterDeviceResult, error) {
			regCalls.Add(1)
			startOnce.Do(func() { close(registerStarted) })
			select {
			case <-releaseRegister:
				return &proto.RegisterDeviceResult{TargetSurface: 1}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		reportPresenceFn: func(ctx context.Context) error {
			presenceCalls.Add(1)
			return nil
		},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		d.runPresenceLoop(ctx)
	}()
	go func() {
		defer wg.Done()
		d.runRegisterLoop(ctx)
	}()

	select {
	case <-registerStarted:
	case <-time.After(time.Second):
		t.Fatal("주기적 RegisterDevice가 시작되지 않았습니다")
	}

	// RegisterDevice가 블로킹된 상태에서도 Presence 루프는 계속 실행되어야 한다.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if presenceCalls.Load() >= 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := presenceCalls.Load(); got < 3 {
		t.Fatalf("지연된 RegisterDevice가 Presence 루프를 블로킹했습니다: presenceCalls=%d", got)
	}

	// RegisterDevice가 진행 중일 때 동시 중복 호출이 발생하지 않아야 한다.
	d.runPeriodicRegisterOnce(ctx)
	if got := regCalls.Load(); got != 1 {
		t.Fatalf("진행 중인 주기적 RegisterDevice에 중복 호출이 발생했습니다: got=%d want=1", got)
	}

	close(releaseRegister)
	cancel()
	wg.Wait()
}

func TestRunSessionLoopNotifiesConversationUpdatedWithSessionID(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := &Daemon{
		cfg:            &config.Config{DeviceID: "DEV-TEST", DeviceName: "TestBox"},
		activeSessions: make(map[string]*sessionEntry),
		lastHintProbe:  make(map[string]time.Time),
		subscribers:    make(map[chan robin.ToolExecEvent]struct{}),
		sessionRunner: func(sCtx context.Context, routingKey, routingToken string, hooks robin.SessionHooks) error {
			if hooks.OnToolCallStart != nil {
				hooks.OnToolCallStart()
			}
			if hooks.OnToolCallEnd != nil {
				hooks.OnToolCallEnd()
			}
			return nil
		},
	}

	evCh, unsub := d.SubscribeRemoteEvents()
	defer unsub()

	entry := &sessionEntry{id: 1, startedAt: time.Now()}
	d.activeSessions["c_tool_done"] = entry
	d.runSessionLoop(ctx, ctx, "c_tool_done", entry, "tok_1", false)

	deadline := time.After(time.Second)
	for {
		select {
		case ev := <-evCh:
			if ev.Phase == "status_changed" && ev.ToolName == "conversations_updated" {
				if ev.SessionID != "c_tool_done" {
					t.Fatalf("conversations_updated session_id mismatch: got=%q want=%q", ev.SessionID, "c_tool_done")
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for conversations_updated event")
		}
	}
}
