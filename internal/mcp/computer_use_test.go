package mcp

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
)

// fakeDaemon은 컴퓨터 사용 상태와 빠른 모드 스트림만 흉내 내는 데몬이다.
type fakeDaemon struct {
	state  string
	stream func(w http.ResponseWriter, r *http.Request)
	asked  atomic.Pointer[proto.ChatQueryParams]
}

func (f *fakeDaemon) start(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/computer-use", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, f.state) })
	mux.HandleFunc("GET /v1/remote/events", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("POST /v1/chat/stream", func(w http.ResponseWriter, r *http.Request) {
		var p proto.ChatQueryParams
		_ = json.NewDecoder(r.Body).Decode(&p)
		f.asked.Store(&p)
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		f.stream(w, r)
	})
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

const (
	stateFast   = `{"enabled":true,"fast_mode":true,"live":{"has_key":true}}`
	stateNormal = `{"enabled":true,"fast_mode":false,"live":{"has_key":true}}`
	stateOff    = `{"enabled":false}`
)

func runComputerUse(t *testing.T, d *fakeDaemon, args string) (*fakeBridgeBackend, string, bool) {
	t.Helper()
	fb := &fakeBridgeBackend{streamFinal: &proto.ChatStreamChunk{Text: "보통 답"}}
	srv := NewBridgeServer(fb, func() (*config.Config, error) {
		return &config.Config{DeviceID: "here", DeviceName: "linux-box", MCPBridge: config.MCPBridgeConfig{DefaultDeviceID: "other-pc"}}, nil
	})
	srv.daemonSocketPath = d.start(t)
	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":`+args+`}}`)
	raw, _ := json.Marshal(resp.Result)
	var res bridgeToolCallResult
	if err := json.Unmarshal(raw, &res); err != nil || len(res.Content) == 0 {
		t.Fatalf("응답 해석 실패: %v %s", err, raw)
	}
	return fb, res.Content[0].Text, res.IsError
}

func fastAnswer(w http.ResponseWriter, _ *http.Request) {
	fmt.Fprint(w, "event: chunk\ndata: {\"delta\":\"46\"}\n\nevent: done\ndata: {\"text\":\"결과는 46입니다.\",\"model_display_name\":\"Gemini Live\"}\n\n")
}

func TestComputerUseFollowsTheUsersSetting(t *testing.T) {
	d := &fakeDaemon{state: stateFast, stream: fastAnswer}
	fb, text, isErr := runComputerUse(t, d, `{"prompt":"계산기로 12+34","computer_use":"auto"}`)
	if isErr || !strings.Contains(text, "결과는 46입니다.") {
		t.Fatalf("빠른 모드 답 = %q (오류 %v)", text, isErr)
	}
	if p := d.asked.Load(); p == nil || !p.FastComputerUse || p.Text != "@Computer Use 계산기로 12+34" {
		t.Fatalf("데몬이 받은 부탁 = %+v", p)
	}
	if fb.lastParams.Text != "" {
		t.Fatal("빠른 모드인데 보통 대화로도 보냄")
	}

	for name, tc := range map[string]struct{ state, args string }{
		"빠른 모드가 꺼져 있음": {stateNormal, `{"prompt":"계산","computer_use":"auto"}`},
		"보통으로 부름":      {stateFast, `{"prompt":"계산","computer_use":"normal"}`},
		"모델을 고름":       {stateFast, `{"prompt":"계산","computer_use":"auto","thinking_level":"low"}`},
		"이어서 함":        {stateFast, `{"prompt":"계산","computer_use":"auto","conversation_id":"c_1"}`},
	} {
		t.Run(name, func(t *testing.T) {
			d := &fakeDaemon{state: tc.state, stream: fastAnswer}
			fb, text, isErr := runComputerUse(t, d, tc.args)
			if isErr || !strings.Contains(text, "보통 답") || d.asked.Load() != nil {
				t.Fatalf("보통 길이어야 함: %q (오류 %v)", text, isErr)
			}
			if p := fb.lastParams; !strings.Contains(p.Text, "@Computer Use 계산") || !p.AgentTask || p.TargetDeviceID != "here" {
				t.Fatalf("이 PC의 화면을 쓰는 부탁이 아님: %+v", p)
			}
		})
	}
}

func TestComputerUseRefusals(t *testing.T) {
	for _, tc := range []struct{ state, args, want string }{
		{stateOff, `{"prompt":"계산","computer_use":"auto"}`, "컴퓨터 사용이 꺼져"},
		{stateNormal, `{"prompt":"계산","computer_use":"fast"}`, "빠른 모드가 꺼져"},
		{stateFast, `{"prompt":"계산","computer_use":"fast","model":"pro"}`, "쓸 수 없습니다"},
		{stateFast, `{"prompt":"계산","computer_use":"빨리"}`, "auto, fast, normal"},
	} {
		d := &fakeDaemon{state: tc.state, stream: fastAnswer}
		fb, text, isErr := runComputerUse(t, d, tc.args)
		if !isErr || !strings.Contains(text, tc.want) || d.asked.Load() != nil || fb.lastParams.Text != "" {
			t.Errorf("%s: 답 = %q (오류 %v)", tc.args, text, isErr)
		}
	}
}

func TestFastComputerUseReportsFailures(t *testing.T) {
	d := &fakeDaemon{state: stateFast, stream: func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "event: error\ndata: {\"error\":\"멈췄습니다\"}\n\n")
	}}
	if _, text, isErr := runComputerUse(t, d, `{"prompt":"계산","computer_use":"fast"}`); !isErr || text != "멈췄습니다" {
		t.Fatalf("답 = %q (오류 %v)", text, isErr)
	}
	d = &fakeDaemon{state: stateFast, stream: func(http.ResponseWriter, *http.Request) {}}
	if _, text, isErr := runComputerUse(t, d, `{"prompt":"계산","computer_use":"fast"}`); !isErr || !strings.Contains(text, "끊겼습니다") {
		t.Fatalf("답 = %q (오류 %v)", text, isErr)
	}
}

func TestCancelStopsFastComputerUse(t *testing.T) {
	left := make(chan struct{})
	d := &fakeDaemon{state: stateFast, stream: func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		close(left)
	}}
	srv := NewBridgeServer(&fakeBridgeBackend{}, func() (*config.Config, error) { return &config.Config{DeviceID: "here"}, nil })
	srv.daemonSocketPath = d.start(t)
	sess := startBridgeSession(t, srv)
	sess.call(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"계산","computer_use":"fast","wait_seconds":0}}}`)
	for d.asked.Load() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	sess.call(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gemini_remote_cancel","arguments":{"job_id":"job_1"}}}`)
	select {
	case <-left:
	case <-time.After(3 * time.Second):
		t.Fatal("취소했는데 데몬에 계속 시키고 있음")
	}
}
