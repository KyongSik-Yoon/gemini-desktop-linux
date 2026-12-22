package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/localapi"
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

// 정책 차단 표시는 "PC에 도착하지 않음"만 보고 판단하므로, 막히지 않았는데 도착 기록이 없는 경우를 모두 걸러야 한다.
func TestAnnotateToolActivitiesMarksOnlyCallsThatNeverArrived(t *testing.T) {
	const thisPC = "DEV-OBS"
	newDaemon := func() *Daemon {
		return &Daemon{
			cfg:            &config.Config{DeviceID: thisPC, DeviceName: "LinuxBox"},
			activeSessions: make(map[string]*sessionEntry),
			subscribers:    make(map[chan robin.ToolExecEvent]struct{}),
		}
	}
	connect := func(d *Daemon, conv string, at int64) {
		d.recordToolEvent(robin.ToolExecEvent{SessionID: conv, ToolName: "remote_session", Phase: "session_connected", TimestampUnix: at})
	}
	arrive := func(d *Daemon, conv, id, tool string, at int64) {
		d.recordToolEvent(robin.ToolExecEvent{SessionID: conv, CallID: id, ToolName: tool, Phase: "started", TimestampUnix: at})
		d.recordToolEvent(robin.ToolExecEvent{SessionID: conv, CallID: id, ToolName: tool, Phase: "finished", TimestampUnix: at + 1})
	}
	client := func(id, tool string) proto.RemoteToolActivity {
		return proto.RemoteToolActivity{ID: id, Name: tool, Namespace: "client", ToolName: tool}
	}
	blocked := func(d *Daemon, turn localapi.ToolTurn, acts ...proto.RemoteToolActivity) string {
		d.AnnotateToolActivities(turn, acts)
		var ids []string
		for _, a := range acts {
			if a.PolicyBlocked {
				ids = append(ids, a.ID)
			}
		}
		return strings.Join(ids, ",")
	}
	turn := func(start, next int64) localapi.ToolTurn {
		return localapi.ToolTurn{ConversationID: "c", DeviceID: thisPC, StartedUnix: start, NextUnix: next}
	}
	expect := func(t *testing.T, got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("차단으로 표시된 호출이 다름: got=%q want=%q", got, want)
		}
	}

	t.Run("도착하지 않은 client 호출만 표시", func(t *testing.T) {
		d := newDaemon()
		connect(d, "c", 101)
		arrive(d, "c", "", "list_mcp", 102)
		arrive(d, "c", "call_ok", "view_file", 103)
		got := blocked(d, turn(100, 0),
			client("call_ok", "view_file"),
			client("call_blocked", "write_to_file"),
			proto.RemoteToolActivity{ID: "call_search", Name: "Google Search", Namespace: "google", ToolName: "search"},
			client("", "run_command"))
		expect(t, got, "call_blocked")
	})

	t.Run("막힌 호출이 그 답의 유일한 도구", func(t *testing.T) {
		d := newDaemon()
		arrive(d, "c", "", "list_mcp", 102)
		expect(t, blocked(d, turn(100, 0), client("call_blocked", "write_to_file")), "call_blocked")
	})

	t.Run("ID 없이 도착하는 MCP 도구", func(t *testing.T) {
		d := newDaemon()
		arrive(d, "c", "", "list_mcp", 102)
		arrive(d, "c", "", "execute_mcp", 103)
		expect(t, blocked(d, turn(100, 0), client("call_1", "list_mcp"), client("call_2", "execute_mcp")), "")
	})

	t.Run("관찰하지 않은 대화", func(t *testing.T) {
		d := newDaemon()
		d.notifyConversationUpdated("c")
		expect(t, blocked(d, turn(100, 0), client("call_1", "run_command")), "")
	})

	t.Run("다른 기기에서 실행한 턴", func(t *testing.T) {
		d := newDaemon()
		arrive(d, "c", "", "list_mcp", 102)
		other := turn(100, 0)
		other.DeviceID = "DEV-OTHER"
		expect(t, blocked(d, other, client("call_1", "run_command")), "")
		other.DeviceID = ""
		expect(t, blocked(d, other, client("call_1", "run_command")), "")
	})

	t.Run("도는 도중에 데몬을 다시 켠 턴", func(t *testing.T) {
		d := New(&config.Config{DeviceID: thisPC}, auth.NewManager())
		defer d.Close()
		now := time.Now().Unix()
		arrive(d, "c", "call_after", "view_file", now+10)
		expect(t, blocked(d, turn(now-50, now+50), client("call_before", "view_file"), client("call_after", "view_file")), "")
		arrive(d, "c", "", "list_mcp", now+52)
		expect(t, blocked(d, turn(now+50, 0), client("call_blocked", "write_to_file")), "call_blocked")
	})

	t.Run("PC가 꺼져 있던 턴", func(t *testing.T) {
		d := newDaemon()
		connect(d, "c", 90)
		arrive(d, "c", "", "list_mcp", 91)
		// 100초에 물었지만 PC가 자고 있었고, 깨어난 뒤 200초에 다시 물었다.
		connect(d, "c", 180)
		arrive(d, "c", "", "list_mcp", 202)
		expect(t, blocked(d, turn(100, 200), client("call_asleep", "view_file")), "")
		expect(t, blocked(d, turn(200, 0), client("call_blocked", "write_to_file")), "call_blocked")
	})

	t.Run("호출이 많아 오래된 기록이 밀려난 턴", func(t *testing.T) {
		d := newDaemon()
		arrive(d, "c", "call_first", "view_file", 101)
		for i := range maxObservedCallsPerSession + 20 {
			arrive(d, "c", fmt.Sprintf("call_%d", i), "view_file", 201)
		}
		arrive(d, "c", "call_last", "view_file", 301)
		if obs := d.observedSessions["c"]; len(obs.calls) > maxObservedCallsPerSession || len(obs.callIDs) > maxObservedCallsPerSession {
			t.Fatalf("세션당 호출 기록 상한 초과: calls=%d ids=%d", len(obs.calls), len(obs.callIDs))
		}
		expect(t, blocked(d, turn(100, 200), client("call_first", "view_file")), "")
		expect(t, blocked(d, turn(200, 300), client("call_0", "view_file")), "")
		expect(t, blocked(d, turn(300, 0), client("call_last", "view_file"), client("call_blocked", "write_to_file")), "call_blocked")
	})

	t.Run("도는 도중에 다른 대화가 많아져 기록이 밀려난 턴", func(t *testing.T) {
		d := newDaemon()
		arrive(d, "c", "call_old", "view_file", 101)
		for i := range maxObservedSessions + 10 {
			connect(d, fmt.Sprintf("c_other_%d", i), 150)
		}
		if n := len(d.observedSessions); n > maxObservedSessions {
			t.Fatalf("관찰 세션 수 상한 초과: got=%d max=%d", n, maxObservedSessions)
		}
		arrive(d, "c", "call_late", "view_file", 160)
		expect(t, blocked(d, turn(100, 200), client("call_old", "view_file"), client("call_late", "view_file")), "")
		arrive(d, "c", "call_new", "view_file", 201)
		expect(t, blocked(d, turn(200, 0), client("call_new", "view_file"), client("call_blocked", "write_to_file")), "call_blocked")
	})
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
