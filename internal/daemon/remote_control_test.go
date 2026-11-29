package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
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
