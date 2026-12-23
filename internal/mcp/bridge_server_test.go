package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
)

type fakeBridgeBackend struct {
	status       *proto.UserStatusResult
	statusFn     func(ctx context.Context) (*proto.UserStatusResult, error)
	usage        *proto.UsageInfo
	devices      []proto.RegisteredDeviceSummary
	devicesFn    func(ctx context.Context) ([]proto.RegisteredDeviceSummary, error)
	turns        *proto.ListConversationTurnsResult
	turnsFn      func(ctx context.Context, conversationID string) (*proto.ListConversationTurnsResult, error)
	lastParams   proto.ChatQueryParams
	streamChunks []proto.ChatStreamChunk
	streamFinal  *proto.ChatStreamChunk
	streamFn     func(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error)
}

func (f *fakeBridgeBackend) GetUserStatus(ctx context.Context) (*proto.UserStatusResult, error) {
	if f.statusFn != nil {
		return f.statusFn(ctx)
	}
	return f.status, nil
}

func (f *fakeBridgeBackend) GetUsageInfo(_ context.Context) (*proto.UsageInfo, error) {
	return f.usage, nil
}

func (f *fakeBridgeBackend) ListDevices(ctx context.Context) ([]proto.RegisteredDeviceSummary, error) {
	if f.devicesFn != nil {
		return f.devicesFn(ctx)
	}
	return f.devices, nil
}

func (f *fakeBridgeBackend) ListConversationTurns(ctx context.Context, convID string, _ int32, _ string) (*proto.ListConversationTurnsResult, error) {
	if f.turnsFn != nil {
		return f.turnsFn(ctx, convID)
	}
	return f.turns, nil
}

func (f *fakeBridgeBackend) StreamQuery(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
	f.lastParams = params
	if f.streamFn != nil {
		return f.streamFn(ctx, params, onChunk)
	}
	for _, ch := range f.streamChunks {
		if onChunk != nil {
			if err := onChunk(ch); err != nil {
				return nil, err
			}
		}
	}
	return f.streamFinal, nil
}

type bridgeTestSession struct {
	t      *testing.T
	inW    *io.PipeWriter
	outSc  *bufio.Scanner
	done   chan error
	closed bool
}

func startBridgeSession(t *testing.T, srv *BridgeServer) *bridgeTestSession {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := srv.ServeStdio(context.Background(), inR, outW)
		_ = outW.Close()
		done <- err
	}()
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	sess := &bridgeTestSession{
		t:     t,
		inW:   inW,
		outSc: sc,
		done:  done,
	}
	t.Cleanup(func() {
		sess.close()
	})
	return sess
}

func (s *bridgeTestSession) sendRaw(line string) {
	s.t.Helper()
	if _, err := io.WriteString(s.inW, line+"\n"); err != nil {
		s.t.Fatalf("요청 전송 실패: %v", err)
	}
}

func (s *bridgeTestSession) readLine() string {
	s.t.Helper()
	if !s.outSc.Scan() {
		s.t.Fatalf("응답 라인 읽기 실패: err=%v", s.outSc.Err())
	}
	return s.outSc.Text()
}

func (s *bridgeTestSession) call(req string) bridgeRPCResponse {
	s.t.Helper()
	s.sendRaw(req)
	for {
		line := s.readLine()
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			s.t.Fatalf("응답 JSON 파싱 실패 (%q): %v", line, err)
		}
		if _, isNotify := raw["method"]; isNotify {
			continue
		}
		var resp bridgeRPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			s.t.Fatalf("응답 구조 파싱 실패 (%q): %v", line, err)
		}
		return resp
	}
}

func (s *bridgeTestSession) close() {
	if s.closed {
		return
	}
	s.closed = true
	_ = s.inW.Close()
	<-s.done
}

func runBridgeRPC(t *testing.T, srv *BridgeServer, req string) bridgeRPCResponse {
	t.Helper()
	sess := startBridgeSession(t, srv)
	resp := sess.call(req)
	sess.close()
	return resp
}

func TestBridgeServerInitializeAndToolsList(t *testing.T) {
	srv := NewBridgeServer(&fakeBridgeBackend{}, func() (*config.Config, error) {
		return &config.Config{DeviceID: "dev-1", DeviceName: "linux-box"}, nil
	})

	initResp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if initResp.Error != nil {
		t.Fatalf("initialize 오류: %+v", initResp.Error)
	}
	resMap, ok := initResp.Result.(map[string]any)
	if !ok || resMap["protocolVersion"] != "2025-03-26" {
		t.Fatalf("protocolVersion 불일치: %#v", initResp.Result)
	}

	listResp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if listResp.Error != nil {
		t.Fatalf("tools/list 오류: %+v", listResp.Error)
	}
	listMap := listResp.Result.(map[string]any)
	tools := listMap["tools"].([]any)
	if len(tools) != 7 {
		t.Fatalf("예상 도구 개수 7, got=%d", len(tools))
	}
}

func TestBridgeServerRunUsesDefaultsAndResolvesModel(t *testing.T) {
	fb := &fakeBridgeBackend{
		status: &proto.UserStatusResult{
			Tier: "ULTRA",
			Models: []proto.BardModeOption{
				{ID: "gemini-3-pro", TitleForPicker: "Pro", ModeCategory: 5, SupportsThinking: true},
				{ID: "gemini-3-flash", TitleForPicker: "Fast", ModeCategory: 6, SupportsThinking: false},
			},
		},
		turns: &proto.ListConversationTurnsResult{
			Turns: []proto.ConversationTurn{
				{RequestID: "r_prev", ResponseID: "rc_prev"},
			},
		},
		streamChunks: []proto.ChatStreamChunk{
			{
				Type:  "data",
				Delta: "실행 완료",
				ToolActivities: []proto.RemoteToolActivity{
					{ID: "tc1", Name: "run_command", Summary: "git status"},
				},
			},
		},
		streamFinal: &proto.ChatStreamChunk{
			Type:             "done",
			Text:             "실행 완료",
			ConversationID:   "c_123",
			ModelAttribution: "gemini-3-pro",
			TargetDeviceName: "linux-box",
		},
	}

	cfg := &config.Config{
		DeviceID:   "dev-local",
		DeviceName: "linux-box",
		MCPBridge: config.MCPBridgeConfig{
			DefaultModel:         "Pro",
			DefaultThinkingLevel: "high",
		},
	}
	srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })

	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"git status 확인","conversation_id":"c_123"}}}`)
	if resp.Error != nil {
		t.Fatalf("tools/call 오류: %+v", resp.Error)
	}

	if !fb.lastParams.AgentTask {
		t.Fatal("기본 agent_task가 true여야 합니다")
	}
	if fb.lastParams.TargetDeviceID != "dev-local" {
		t.Fatalf("TargetDeviceID 불일치: got=%q", fb.lastParams.TargetDeviceID)
	}
	if fb.lastParams.ModeCategory != 5 || fb.lastParams.ModeVariantID != "gemini-3-pro" {
		t.Fatalf("모델 해석 불일치: cat=%d variant=%q", fb.lastParams.ModeCategory, fb.lastParams.ModeVariantID)
	}
	if fb.lastParams.ThinkingLevel != proto.ThinkingLevelHigh {
		t.Fatalf("ThinkingLevel 불일치: got=%d want=%d", fb.lastParams.ThinkingLevel, proto.ThinkingLevelHigh)
	}
	if fb.lastParams.ParentRequestID != "r_prev" || fb.lastParams.ParentResponseID != "rc_prev" {
		t.Fatalf("멀티턴 이어쓰기 ID 불일치: req=%q resp=%q", fb.lastParams.ParentRequestID, fb.lastParams.ParentResponseID)
	}

	resMap := resp.Result.(map[string]any)
	content := resMap["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(content, "실행 완료") || !strings.Contains(content, "conversation_id=c_123") || !strings.Contains(content, "run_command(git status)") {
		t.Fatalf("응답 본문/메타데이터 누락: %q", content)
	}
}

func TestBridgeServerRunSkipsThinkingForNonThinkingModel(t *testing.T) {
	fb := &fakeBridgeBackend{
		status: &proto.UserStatusResult{
			Models: []proto.BardModeOption{
				{ID: "gemini-3-flash", TitleForPicker: "Fast", ModeCategory: 6, SupportsThinking: false},
			},
		},
		streamFinal: &proto.ChatStreamChunk{Type: "done", Text: "ok"},
	}
	cfg := &config.Config{DeviceID: "dev-1", DeviceName: "box"}
	srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })

	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"hi","model":"Fast","thinking_level":"high"}}}`)
	if resp.Error != nil {
		t.Fatalf("tools/call 오류: %+v", resp.Error)
	}
	if fb.lastParams.ThinkingLevel != 0 {
		t.Fatalf("SupportsThinking=false 모델은 ThinkingLevel=0이어야 합니다: got=%d", fb.lastParams.ThinkingLevel)
	}
}

func TestBridgeServerUsage(t *testing.T) {
	fb := &fakeBridgeBackend{
		usage: &proto.UsageInfo{
			Buckets: []proto.UsageBucket{
				{BucketType: 1, Label: "현재 사용량", UsedRatio: 0.35, ResetAtUnix: 1795665000, RemainingVal: 65, MaxVal: 100},
				{BucketType: 2, Label: "주간 한도", UsedRatio: 0.125, ResetAtUnix: 1796097000},
			},
		},
	}
	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{}, nil })

	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"gemini_remote_usage","arguments":{}}}`)
	if resp.Error != nil {
		t.Fatalf("gemini_remote_usage 오류: %+v", resp.Error)
	}
	resMap := resp.Result.(map[string]any)
	text := resMap["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "session_5h") || !strings.Contains(text, "weekly") || !strings.Contains(text, "사용 35.0% / 남음 65.0%") || !strings.Contains(text, "사용 12.5% / 남음 87.5%") {
		t.Fatalf("usage 출력 불일치: %s", text)
	}
}

func TestBridgeServerAsyncJobDetachesAndCompletesOnWait(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	fb := &fakeBridgeBackend{
		streamFn: func(ctx context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			if onChunk != nil {
				_ = onChunk(proto.ChatStreamChunk{
					Type:           "data",
					Delta:          "중간 진행 중...",
					ConversationID: "c_async",
					ToolActivities: []proto.RemoteToolActivity{{ID: "t1", Name: "read_file", Summary: "README.md"}},
				})
			}
			close(started)
			select {
			case <-release:
				return &proto.ChatStreamChunk{
					Type:             "done",
					Text:             "장기 작업 최종 결과",
					ConversationID:   "c_async",
					ModelAttribution: "4 Neon",
				}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.defaultWait = 20 * time.Millisecond
	sess := startBridgeSession(t, srv)

	runResp := sess.call(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"오래 걸리는 작업"}}}`)
	if runResp.Error != nil {
		t.Fatalf("run 오류: %+v", runResp.Error)
	}
	<-started

	runText := runResp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var runningPayload map[string]any
	if err := json.Unmarshal([]byte(runText), &runningPayload); err != nil {
		t.Fatalf("running JSON 파싱 실패 (%q): %v", runText, err)
	}
	if runningPayload["status"] != "running" {
		t.Fatalf("status=running 기대, got=%v", runningPayload["status"])
	}
	jobID, _ := runningPayload["job_id"].(string)
	if jobID == "" {
		t.Fatalf("job_id 누락: %v", runningPayload)
	}
	if runningPayload["conversation_id"] != "c_async" {
		t.Fatalf("중간 conversation_id 누락: %v", runningPayload)
	}

	// 작업을 완료시키고 gemini_remote_wait로 최종 결과를 회수한다.
	close(release)
	waitReq := `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"gemini_remote_wait","arguments":{"job_id":"` + jobID + `","wait_seconds":5}}}`
	waitResp := sess.call(waitReq)
	if waitResp.Error != nil {
		t.Fatalf("wait 오류: %+v", waitResp.Error)
	}
	waitText := waitResp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(waitText, "장기 작업 최종 결과") || !strings.Contains(waitText, "conversation_id=c_async") || !strings.Contains(waitText, "read_file(README.md)") {
		t.Fatalf("최종 결과 불일치: %q", waitText)
	}
}

func TestBridgeServerCancelRunningJob(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	fb := &fakeBridgeBackend{
		streamFn: func(ctx context.Context, _ proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	sess := startBridgeSession(t, srv)

	runResp := sess.call(`{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"취소 테스트","wait_seconds":0}}}`)
	<-started
	runText := runResp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var runningPayload map[string]any
	if err := json.Unmarshal([]byte(runText), &runningPayload); err != nil {
		t.Fatalf("running JSON 파싱 실패: %v", err)
	}
	jobID := runningPayload["job_id"].(string)

	cancelResp := sess.call(`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"gemini_remote_cancel","arguments":{"job_id":"` + jobID + `"}}}`)
	if cancelResp.Error != nil {
		t.Fatalf("cancel 오류: %+v", cancelResp.Error)
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("취소 신호가 StreamQuery 컨텍스트로 전파되지 않았습니다")
	}

	waitResp := sess.call(`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"gemini_remote_wait","arguments":{"job_id":"` + jobID + `","wait_seconds":2}}}`)
	resMap := waitResp.Result.(map[string]any)
	if resMap["isError"] != true {
		t.Fatalf("취소된 작업 wait 결과는 isError=true여야 합니다: %#v", resMap)
	}
}

func TestBridgeServerRecoversFromEarlyEmptyStreamEOF(t *testing.T) {
	calls := 0
	fb := &fakeBridgeBackend{
		streamFn: func(_ context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			if onChunk != nil {
				_ = onChunk(proto.ChatStreamChunk{
					Type:           "data",
					ConversationID: "c_eof",
					ToolActivities: []proto.RemoteToolActivity{{ID: "t1", Name: "view_file", Summary: "main.go"}},
				})
			}
			// 3분경 StreamQuery 가 빈 응답으로 조기 종료되는 상황을 시뮬레이션한다.
			return &proto.ChatStreamChunk{Type: "done", Text: "", ConversationID: "c_eof"}, nil
		},
		turnsFn: func(_ context.Context, convID string) (*proto.ListConversationTurnsResult, error) {
			calls++
			if calls < 3 {
				return &proto.ListConversationTurnsResult{
					Turns: []proto.ConversationTurn{{ConversationID: convID, RequestID: "r_new", ModelText: ""}},
				}, nil
			}
			return &proto.ListConversationTurnsResult{
				Turns: []proto.ConversationTurn{{
					ConversationID:    convID,
					RequestID:         "r_new",
					ModelText:         "조기 EOF 이후 자동 복구된 최종 응답",
					ModelAttribution:  "4 Neon",
					CompletenessState: proto.CompletenessComplete,
				}},
			}, nil
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = "" // 데몬 미실행 환경의 폴링 폴백 검증
	srv.recoveryPollInterval = 10 * time.Millisecond
	srv.recoveryMaxWait = 2 * time.Second

	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":30,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"긴 작업","wait_seconds":2}}}`)
	if resp.Error != nil {
		t.Fatalf("run 오류: %+v", resp.Error)
	}
	text := resp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "조기 EOF 이후 자동 복구된 최종 응답") || !strings.Contains(text, "conversation_id=c_eof") {
		t.Fatalf("조기 EOF 복구 실패: %q", text)
	}
	if calls < 3 {
		t.Fatalf("복구 폴링이 충분히 호출되지 않았습니다: calls=%d", calls)
	}
}

func TestBridgeServerAnswersAtOnceWhenOnlyACardArrived(t *testing.T) {
	const url = "http://googleusercontent.com/action_card_content/42"
	var polls atomic.Int32
	fb := &fakeBridgeBackend{
		streamFn: func(context.Context, proto.ChatQueryParams, func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			return &proto.ChatStreamChunk{Type: "done", ConversationID: "c_card", ActionCards: []proto.ActionCard{{ID: "42", URL: url}}}, nil
		},
		turnsFn: func(_ context.Context, convID string) (*proto.ListConversationTurnsResult, error) {
			polls.Add(1)
			return &proto.ListConversationTurnsResult{Turns: []proto.ConversationTurn{{
				ConversationID: convID, RequestID: "r_new", CompletenessState: proto.CompletenessComplete,
			}}}, nil
		},
	}
	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	srv.recoveryPollInterval = 10 * time.Millisecond
	srv.recoveryMaxWait = time.Second

	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":31,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"카드","wait_seconds":2}}}`)
	text := resp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, url) || polls.Load() != 0 {
		t.Fatalf("a finished card-only answer must not be waited for: polls=%d text=%q", polls.Load(), text)
	}
}

func TestBridgeServerRecoverWakesImmediatelyOnPunctualHint(t *testing.T) {
	calls := 0
	hintCh := make(chan struct{}, 1)
	fb := &fakeBridgeBackend{
		streamFn: func(_ context.Context, _ proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			return &proto.ChatStreamChunk{Type: "done", Text: "", ConversationID: "c_hint"}, nil
		},
		turnsFn: func(_ context.Context, convID string) (*proto.ListConversationTurnsResult, error) {
			calls++
			if calls == 1 {
				return &proto.ListConversationTurnsResult{
					Turns: []proto.ConversationTurn{{ConversationID: convID, RequestID: "r_hint", ModelText: ""}},
				}, nil
			}
			return &proto.ListConversationTurnsResult{
				Turns: []proto.ConversationTurn{{
					ConversationID:    convID,
					RequestID:         "r_hint",
					ModelText:         "Punctual 힌트로 즉시 회수된 응답",
					ModelAttribution:  "4 Neon",
					CompletenessState: proto.CompletenessComplete,
				}},
			}, nil
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.recoveryPollInterval = 30 * time.Second
	srv.recoveryMaxWait = 2 * time.Second
	srv.subscribeHints = func(_ context.Context, _ string) (<-chan struct{}, func()) {
		return hintCh, func() {}
	}

	go func() {
		time.Sleep(25 * time.Millisecond)
		hintCh <- struct{}{}
	}()

	start := time.Now()
	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":31,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"힌트 즉시 회수","wait_seconds":2}}}`)
	elapsed := time.Since(start)
	if resp.Error != nil {
		t.Fatalf("run 오류: %+v", resp.Error)
	}
	text := resp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "Punctual 힌트로 즉시 회수된 응답") {
		t.Fatalf("힌트 복구 응답 불일치: %q", text)
	}
	if elapsed > 1*time.Second {
		t.Fatalf("Punctual 힌트가 즉시 깨우지 못했습니다: elapsed=%v", elapsed)
	}
}

func TestBridgeServerRecoverWaitsForCompleteAndSettle(t *testing.T) {
	calls := 0
	fb := &fakeBridgeBackend{
		streamFn: func(_ context.Context, _ proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			return &proto.ChatStreamChunk{Type: "done", Text: "", ConversationID: "c_partial"}, nil
		},
		turnsFn: func(_ context.Context, convID string) (*proto.ListConversationTurnsResult, error) {
			calls++
			switch calls {
			case 1:
				return &proto.ListConversationTurnsResult{
					Turns: []proto.ConversationTurn{{
						ConversationID:    convID,
						RequestID:         "r_p",
						ModelText:         "앞부분만 생성 중...",
						CompletenessState: proto.CompletenessPartial,
					}},
				}, nil
			case 2:
				return &proto.ListConversationTurnsResult{
					Turns: []proto.ConversationTurn{{
						ConversationID: convID,
						RequestID:      "r_p",
						ModelText:      "앞부분만 생성 중... 중간까지",
					}},
				}, nil
			default:
				return &proto.ListConversationTurnsResult{
					Turns: []proto.ConversationTurn{{
						ConversationID: convID,
						RequestID:      "r_p",
						ModelText:      "앞부분만 생성 중... 중간까지 끝까지 완료!",
					}},
				}, nil
			}
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	srv.recoveryPollInterval = 15 * time.Millisecond
	srv.recoverySettleDelay = 30 * time.Millisecond
	srv.recoveryMaxWait = 2 * time.Second

	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":32,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"긴 리뷰","wait_seconds":2}}}`)
	if resp.Error != nil {
		t.Fatalf("run 오류: %+v", resp.Error)
	}
	text := resp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "끝까지 완료!") {
		t.Fatalf("미완성 텍스트가 조기 반환되었습니다: %q (calls=%d)", text, calls)
	}
	if calls < 4 {
		t.Fatalf("안정화 재조회 없이 조기 반환되었습니다: calls=%d", calls)
	}
}

func TestBridgeServerRecoverIdleTimeoutReturnsError(t *testing.T) {
	fb := &fakeBridgeBackend{
		streamFn: func(_ context.Context, _ proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			return &proto.ChatStreamChunk{Type: "done", Text: "", ConversationID: "c_timeout"}, nil
		},
		turnsFn: func(_ context.Context, convID string) (*proto.ListConversationTurnsResult, error) {
			return &proto.ListConversationTurnsResult{
				Turns: []proto.ConversationTurn{{ConversationID: convID, RequestID: "r_t", ModelText: ""}},
			}, nil
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	srv.recoveryPollInterval = 10 * time.Millisecond
	srv.recoveryIdleTimeout = 45 * time.Millisecond
	srv.recoveryMaxWait = 2 * time.Second

	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":33,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"무응답 작업","wait_seconds":2}}}`)
	if resp.Error != nil {
		t.Fatalf("RPC 레벨 오류: %+v", resp.Error)
	}
	resMap := resp.Result.(map[string]any)
	if resMap["isError"] != true {
		t.Fatalf("유휴 타임아웃 시 (빈 응답) 정상 완료가 아니라 isError=true여야 합니다: %#v", resMap)
	}
	text := resMap["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "대기 시간이 초과") {
		t.Fatalf("타임아웃 오류 메시지 불일치: %q", text)
	}
}

func TestBridgeServerProgressPayloadAndNotifications(t *testing.T) {
	release := make(chan struct{})
	fb := &fakeBridgeBackend{
		streamFn: func(ctx context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			time.Sleep(15 * time.Millisecond)
			if onChunk != nil {
				_ = onChunk(proto.ChatStreamChunk{
					Type:           "data",
					ConversationID: "c_prog",
					StatusText:     "변경 사항을 저장하고 커밋하는 중",
					ThoughtsDelta:  "테스트 통과 여부를 먼저 점검해야 한다.",
					ToolActivities: []proto.RemoteToolActivity{
						{ID: "call_1", Name: "Running command", Explanation: "릴리즈 바이너리 빌드 및 로컬 설치 실행"},
					},
				})
			}
			select {
			case <-release:
				return &proto.ChatStreamChunk{Type: "done", Text: "완료", ConversationID: "c_prog"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	srv.defaultWait = 80 * time.Millisecond
	sess := startBridgeSession(t, srv)

	_ = sess.call(`{"jsonrpc":"2.0","id":40,"method":"logging/setLevel","params":{"level":"info"}}`)
	sess.sendRaw(`{"jsonrpc":"2.0","id":41,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"진행 중계 테스트"},"_meta":{"progressToken":"tok-41"}}}`)

	var gotProgress, gotLog bool
	var runResp bridgeRPCResponse
	var rawLog strings.Builder
	for {
		line := sess.readLine()
		rawLog.WriteString(line + "\n")
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			t.Fatalf("라인 JSON 파싱 실패 (%q): %v", line, err)
		}
		if method, ok := raw["method"].(string); ok {
			switch method {
			case "notifications/progress":
				params := raw["params"].(map[string]any)
				if params["progressToken"] == "tok-41" && params["message"] != "" {
					gotProgress = true
				}
			case "notifications/message":
				params := raw["params"].(map[string]any)
				if params["level"] == "info" && params["data"] != "" {
					gotLog = true
				}
			}
			continue
		}
		var resp bridgeRPCResponse
		_ = json.Unmarshal([]byte(line), &resp)
		if string(resp.ID) == "41" {
			runResp = resp
			break
		}
	}
	close(release)
	sess.close()

	if !gotProgress {
		t.Fatalf("notifications/progress 알림이 전송되지 않았습니다: %s", rawLog.String())
	}
	if !gotLog {
		t.Fatalf("notifications/message 로그 알림이 전송되지 않았습니다: %s", rawLog.String())
	}
	runText := runResp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var payload map[string]any
	if err := json.Unmarshal([]byte(runText), &payload); err != nil {
		t.Fatalf("running JSON 파싱 실패: %v", err)
	}
	if payload["status_text"] != "변경 사항을 저장하고 커밋하는 중" {
		t.Fatalf("status_text 누락/불일치: %#v", payload)
	}
	if !strings.Contains(payload["thoughts_tail"].(string), "테스트 통과 여부") {
		t.Fatalf("thoughts_tail 누락/불일치: %#v", payload)
	}
	recent := payload["recent_tools"].([]any)
	if len(recent) == 0 || !strings.Contains(recent[0].(string), "릴리즈 바이너리 빌드 및 로컬 설치 실행") {
		t.Fatalf("recent_tools에 Explanation이 포함되지 않았습니다: %#v", recent)
	}
}

func TestBridgeJobEnrichesRunningMCPToolsAndPreservesLastTool(t *testing.T) {
	now := time.Now()
	job := &bridgeJob{
		id:             "job_mcp",
		startedAt:      now.Add(-25 * time.Second),
		lastActivityAt: now.Add(-5 * time.Second),
		status:         bridgeJobRunning,
		phase:          "streaming",
		agentTask:      true,
		conversationID: "c_mcp",
		seenTools:      make(map[string]int),
	}

	job.mu.Lock()
	job.recordDaemonEventLocked(daemonToolEvent{
		SessionID: "c_mcp",
		ToolName:  "execute_mcp",
		ArgsBrief: "git/git_status",
		Phase:     "started",
	})
	job.recordDaemonEventLocked(daemonToolEvent{
		SessionID: "c_mcp",
		ToolName:  "execute_mcp",
		ArgsBrief: "git/git_status",
		Phase:     "finished",
	})
	job.recordDaemonEventLocked(daemonToolEvent{
		SessionID: "c_mcp",
		ToolName:  "execute_mcp",
		ArgsBrief: "git/git_show",
		Phase:     "started",
	})
	job.recordDaemonEventLocked(daemonToolEvent{
		SessionID: "c_mcp",
		ToolName:  "execute_mcp",
		ArgsBrief: "git/git_show",
		Phase:     "finished",
	})
	job.appendActivitiesLocked([]proto.RemoteToolActivity{
		{ID: "a1", Name: "Running MCP tool"},
		{ID: "a2", Name: "Running MCP tool"},
	})
	job.mu.Unlock()

	snap := job.snapshotRunning(now)
	var payload map[string]any
	if err := json.Unmarshal([]byte(snap.Content[0].Text), &payload); err != nil {
		t.Fatalf("snapshot JSON 파싱 실패: %v", err)
	}
	if _, hasLive := payload["live_tool"]; hasLive {
		t.Fatalf("종료 후 live_tool은 비어야 합니다: %#v", payload)
	}
	if payload["last_tool"] != "execute_mcp: git/git_show" {
		t.Fatalf("last_tool 보존 실패: %#v", payload["last_tool"])
	}
	recent := payload["recent_tools"].([]any)
	if len(recent) != 2 || recent[0] != "Running MCP tool(git/git_status)" || recent[1] != "Running MCP tool(git/git_show)" {
		t.Fatalf("Running MCP tool 상세 보강 실패: %#v", recent)
	}
}

func TestBridgeJobProgressEmitSeqMonotonicallyIncreases(t *testing.T) {
	job := &bridgeJob{
		id:        "job_seq",
		status:    bridgeJobRunning,
		seenTools: make(map[string]int),
	}
	subID, ch := job.subscribeProgress()
	defer job.unsubscribeProgress(subID)

	job.mu.Lock()
	job.emitProgressLocked("단계 1: 파일 검색 중")
	job.mu.Unlock()
	u1 := <-ch

	job.mu.Lock()
	job.emitProgressLocked("단계 2: 결과 요약 중")
	job.mu.Unlock()
	u2 := <-ch

	if u1.Progress != 1 || u2.Progress != 2 || u2.Progress <= u1.Progress {
		t.Fatalf("progress 값이 단조 증가해야 합니다: u1=%+v u2=%+v", u1, u2)
	}
}

func TestBridgeServerAdaptiveRunEarlyReturn(t *testing.T) {
	release := make(chan struct{})
	fb := &fakeBridgeBackend{
		streamFn: func(ctx context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			time.Sleep(15 * time.Millisecond)
			if onChunk != nil {
				_ = onChunk(proto.ChatStreamChunk{
					Type:           "data",
					ConversationID: "c_early",
					StatusText:     "원격 저장소 로그 확인 중",
				})
			}
			select {
			case <-release:
				return &proto.ChatStreamChunk{Type: "done", Text: "완료", ConversationID: "c_early"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	srv.defaultRunWait = 350 * time.Millisecond
	srv.runEarlyMinWait = 40 * time.Millisecond

	start := time.Now()
	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":50,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"조기 브리핑 테스트"}}}`)
	elapsed := time.Since(start)
	close(release)

	if resp.Error != nil {
		t.Fatalf("run 오류: %+v", resp.Error)
	}
	if elapsed >= 250*time.Millisecond {
		t.Fatalf("초기 브리핑이 도착했는데 조기 반환되지 않았습니다: elapsed=%v", elapsed)
	}
	text := resp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "원격 저장소 로그 확인 중") {
		t.Fatalf("조기 반환 페이로드에 status_text 누락: %s", text)
	}
}

func TestBridgeServerAdaptiveWaitExtendsWhenIdleAndWakesOnChange(t *testing.T) {
	release := make(chan struct{})
	triggerSecond := make(chan struct{})
	fb := &fakeBridgeBackend{
		streamFn: func(ctx context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			if onChunk != nil {
				_ = onChunk(proto.ChatStreamChunk{
					Type:           "data",
					ConversationID: "c_adapt",
					StatusText:     "1단계 분석 중",
				})
			}
			select {
			case <-triggerSecond:
				if onChunk != nil {
					_ = onChunk(proto.ChatStreamChunk{
						Type:           "data",
						ConversationID: "c_adapt",
						StatusText:     "2단계 테스트 실행 중",
					})
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			select {
			case <-release:
				return &proto.ChatStreamChunk{Type: "done", Text: "최종 완료", ConversationID: "c_adapt"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	srv.defaultRunWait = 30 * time.Millisecond
	srv.runEarlyMinWait = 0
	srv.defaultWait = 45 * time.Millisecond
	srv.waitIdleMax = 400 * time.Millisecond
	sess := startBridgeSession(t, srv)

	runResp := sess.call(`{"jsonrpc":"2.0","id":60,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"적응형 wait 테스트"}}}`)
	runText := runResp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var running map[string]any
	if err := json.Unmarshal([]byte(runText), &running); err != nil {
		t.Fatalf("running JSON 파싱 실패: %v", err)
	}
	jobID := running["job_id"].(string)

	// baseWait(45ms) 시점에는 변화가 없어 연장 대기하고, 100ms 시점에 새 상태가 들어오면 즉시 반환되어야 한다.
	go func() {
		time.Sleep(100 * time.Millisecond)
		close(triggerSecond)
	}()

	start := time.Now()
	waitResp := sess.call(`{"jsonrpc":"2.0","id":61,"method":"tools/call","params":{"name":"gemini_remote_wait","arguments":{"job_id":"` + jobID + `"}}}`)
	elapsed := time.Since(start)
	close(release)

	if waitResp.Error != nil {
		t.Fatalf("wait 오류: %+v", waitResp.Error)
	}
	if elapsed < 80*time.Millisecond || elapsed >= 320*time.Millisecond {
		t.Fatalf("적응형 연장 대기 후 변화 즉시 반환 범위(80ms~320ms) 이탈: elapsed=%v", elapsed)
	}
	waitText := waitResp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(waitText, "2단계 테스트 실행 중") {
		t.Fatalf("새 status_text 누락: %s", waitText)
	}
}

func TestBridgeServerLiveStatusFileLifecycle(t *testing.T) {
	statusDir := t.TempDir()
	chunkSent := make(chan struct{})
	release := make(chan struct{})
	fb := &fakeBridgeBackend{
		streamFn: func(ctx context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			if onChunk != nil {
				_ = onChunk(proto.ChatStreamChunk{
					Type:           "data",
					ConversationID: "c_live",
					StatusText:     "가평 날씨 검색 중\n줄바꿈제거확인",
					ToolActivities: []proto.RemoteToolActivity{{ID: "t1", Name: "Google Search"}},
				})
			}
			close(chunkSent)
			select {
			case <-release:
				return &proto.ChatStreamChunk{Type: "done", Text: "끝", ConversationID: "c_live"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	srv.SetLiveStatusDir(statusDir)
	srv.defaultWait = 40 * time.Millisecond
	sess := startBridgeSession(t, srv)

	req := `{"jsonrpc":"2.0","id":70,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"상태 파일 테스트"},"_meta":{"antigravity.google/conversation_id":"conv-abc-123"}}}`
	runResp := sess.call(req)
	<-chunkSent
	if runResp.Error != nil {
		t.Fatalf("run 오류: %+v", runResp.Error)
	}

	livePath := filepath.Join(statusDir, "mcp-live-status-conv-abc-123.txt")
	// 쓰로틀(1s) 때문에 초기 파일은 startJob에서 이미 생성되어 있어야 한다.
	raw, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatalf("실시간 상태 파일이 생성되지 않았습니다: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) < 7 || lines[2] != "streaming" || lines[6] != "conv-abc-123" || !strings.Contains(lines[3], "가평 날씨 검색 중 줄바꿈제거확인") {
		t.Fatalf("실시간 상태 파일 포맷/내용 불일치: %q", string(raw))
	}

	// 작업 완료 후 상태 파일이 자동 삭제되어야 한다.
	runText := runResp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var running map[string]any
	_ = json.Unmarshal([]byte(runText), &running)
	jobID := running["job_id"].(string)

	close(release)
	_ = sess.call(`{"jsonrpc":"2.0","id":71,"method":"tools/call","params":{"name":"gemini_remote_wait","arguments":{"job_id":"` + jobID + `","wait_seconds":2}}}`)

	deadline := time.Now().Add(1 * time.Second)
	for {
		if _, err := os.Stat(livePath); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("작업 완료 후 실시간 상태 파일이 삭제되지 않았습니다: %s", livePath)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestBridgeServerServeStdioEOFCancelsJobsAndInFlight(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	fb := &fakeBridgeBackend{
		streamFn: func(ctx context.Context, _ proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""

	inR, inW := io.Pipe()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- srv.ServeStdio(context.Background(), inR, &out)
	}()

	// wait_seconds=60으로 장기 대기 중인 요청을 보내고 곧바로 stdin EOF를 발생시킨다.
	_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":80,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"EOF 취소 테스트","wait_seconds":60}}}`+"\n")
	<-started
	_ = inW.Close()

	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("stdin EOF 시 백그라운드 작업이 즉시 취소되어야 합니다")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeStdio EOF 반환 오류: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stdin EOF 후 ServeStdio가 즉시 종료되어야 합니다")
	}
}

func TestBridgeServerNotificationsCancelledCancelsInFlightRequest(t *testing.T) {
	started := make(chan struct{})
	fb := &fakeBridgeBackend{
		streamFn: func(ctx context.Context, _ proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	sess := startBridgeSession(t, srv)

	// 60초 대기 요청을 시작한 뒤 notifications/cancelled로 해당 requestId를 취소한다.
	start := time.Now()
	sess.sendRaw(`{"jsonrpc":"2.0","id":91,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"요청 취소","wait_seconds":60}}}`)
	<-started
	sess.sendRaw(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":91,"reason":"user cancelled"}}`)

	line := sess.readLine()
	elapsed := time.Since(start)
	if elapsed > 2*time.Second {
		t.Fatalf("notifications/cancelled로 대기 요청이 즉시 반환되어야 합니다: elapsed=%v", elapsed)
	}
	var resp bridgeRPCResponse
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		t.Fatalf("응답 파싱 실패 (%q): %v", line, err)
	}
	if string(resp.ID) != "91" {
		t.Fatalf("응답 ID 불일치: got=%s want=91", string(resp.ID))
	}
}

func TestBridgeServerParseErrorNullIDAndToolsCallNotificationSilent(t *testing.T) {
	srv := NewBridgeServer(&fakeBridgeBackend{}, func() (*config.Config, error) {
		return &config.Config{DeviceID: "dev-1", DeviceName: "box"}, nil
	})
	sess := startBridgeSession(t, srv)

	// 1) JSON 파싱 오류 시 id: null 포함 확인
	sess.sendRaw(`{invalid-json`)
	errLine := sess.readLine()
	if !strings.Contains(errLine, `"id":null`) || !strings.Contains(errLine, `-32700`) {
		t.Fatalf("JSON-RPC 2.0 파싱 오류 응답에 id:null 및 -32700이 포함되어야 합니다: %s", errLine)
	}

	// 2) ID가 없는 tools/call notification은 응답을 전송하지 않아야 함
	sess.sendRaw(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"gemini_remote_status","arguments":{}}}`)
	// 뒤이어 ping을 보내 응답이 ping에 대한 것뿐인지 검증
	pingResp := sess.call(`{"jsonrpc":"2.0","id":102,"method":"ping"}`)
	if string(pingResp.ID) != "102" || pingResp.Error != nil {
		t.Fatalf("notification 이후 ping 응답 불일치: %+v", pingResp)
	}
}

func TestBridgeServerDaemonSSEHangDoesNotBlockStreamQuery(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "hang.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("테스트 unix 소켓 생성 실패: %v", err)
	}
	var accepted sync.WaitGroup
	stopServer := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func(c net.Conn) {
				defer accepted.Done()
				defer c.Close()
				// 연결만 수락하고 HTTP 응답 헤더를 보내지 않아 hang 시뮬레이션
				<-stopServer
			}(conn)
		}
	}()
	defer func() {
		close(stopServer)
		_ = ln.Close()
		accepted.Wait()
	}()

	fb := &fakeBridgeBackend{
		streamFinal: &proto.ChatStreamChunk{Type: "done", Text: "즉시 완료", ConversationID: "c_fast"},
	}
	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = sockPath
	srv.daemonConnectTimeout = 150 * time.Millisecond
	defer srv.Close()

	start := time.Now()
	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":110,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"빠른 응답","wait_seconds":2}}}`)
	elapsed := time.Since(start)
	if resp.Error != nil {
		t.Fatalf("run 오류: %+v", resp.Error)
	}
	if elapsed > 800*time.Millisecond {
		t.Fatalf("데몬 SSE hang이 StreamQuery를 블로킹했습니다: elapsed=%v", elapsed)
	}
	text := resp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "즉시 완료") {
		t.Fatalf("응답 본문 불일치: %q", text)
	}
}

func TestBridgeServerLiveStatusStaleCleanupAndNoResurrection(t *testing.T) {
	statusDir := t.TempDir()
	staleTmp := filepath.Join(statusDir, ".mcp-live-status-old.tmp")
	staleTxt := filepath.Join(statusDir, "mcp-live-status-stale.txt")
	freshTxt := filepath.Join(statusDir, "mcp-live-status-fresh.txt")
	for _, p := range []string{staleTmp, staleTxt, freshTxt} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatalf("테스트 파일 생성 실패: %v", err)
		}
	}
	oldTime := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(staleTxt, oldTime, oldTime)

	srv := NewBridgeServer(&fakeBridgeBackend{}, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.SetLiveStatusDir(statusDir)

	if _, err := os.Stat(staleTmp); !os.IsNotExist(err) {
		t.Fatalf("잔여 .tmp 파일이 정리되어야 합니다")
	}
	if _, err := os.Stat(staleTxt); !os.IsNotExist(err) {
		t.Fatalf("오래된 stale 상태 파일이 정리되어야 합니다")
	}
	if _, err := os.Stat(freshTxt); err != nil {
		t.Fatalf("최근 상태 파일은 유지되어야 합니다: %v", err)
	}

	// 완료된 작업의 지연 하트비트 스냅샷이 상태 파일을 되살리지 않아야 한다.
	doneJob := &bridgeJob{
		id:           "job_done",
		clientConvID: "conv-no-resurrect",
		status:       bridgeJobCompleted,
		startedAt:    time.Now(),
		phase:        "streaming",
	}
	srv.jobsMu.Lock()
	srv.jobs[doneJob.id] = doneJob
	srv.jobsMu.Unlock()

	srv.writeLiveStatusSnapshot(liveStatusSnapshot{
		ClientConvID: "conv-no-resurrect",
		JobID:        doneJob.id,
		StartedAt:    time.Now(),
		UpdatedAt:    time.Now(),
		Phase:        "streaming",
		Summary:      "부활하면 안 됨",
	}, true)

	livePath := filepath.Join(statusDir, "mcp-live-status-conv-no-resurrect.txt")
	if _, err := os.Stat(livePath); !os.IsNotExist(err) {
		t.Fatalf("완료된 작업의 상태 파일이 부활했습니다: %s", livePath)
	}
}

func TestBridgeServerRecoverAbortedTurnAndErrorBackoff(t *testing.T) {
	// 1) Aborted=true인 턴은 부분 텍스트가 있어도 중단 오류로 처리되어야 한다.
	fbAbort := &fakeBridgeBackend{
		streamFn: func(_ context.Context, _ proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			return &proto.ChatStreamChunk{Type: "done", Text: "", ConversationID: "c_abort"}, nil
		},
		turnsFn: func(_ context.Context, convID string) (*proto.ListConversationTurnsResult, error) {
			return &proto.ListConversationTurnsResult{
				Turns: []proto.ConversationTurn{{
					ConversationID:    convID,
					RequestID:         "r_abort",
					ModelText:         "중단 직전 부분 출력",
					CompletenessState: proto.CompletenessComplete,
					Aborted:           true,
				}},
			}, nil
		},
	}
	srvAbort := NewBridgeServer(fbAbort, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srvAbort.daemonSocketPath = ""
	srvAbort.recoveryPollInterval = 10 * time.Millisecond
	srvAbort.recoverySettleDelay = 0

	resp := runBridgeRPC(t, srvAbort, `{"jsonrpc":"2.0","id":120,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"중단 테스트","wait_seconds":2}}}`)
	resMap := resp.Result.(map[string]any)
	if resMap["isError"] != true {
		t.Fatalf("Aborted 턴은 완료가 아니라 isError=true여야 합니다: %#v", resMap)
	}
	text := resMap["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "중단") {
		t.Fatalf("중단 오류 문구 누락: %q", text)
	}

	// 2) ListConversationTurns 연속 실패 시 백오프가 적용되어 폴링 횟수가 억제되어야 한다.
	var errCalls atomic.Int32
	fbBackoff := &fakeBridgeBackend{
		streamFn: func(_ context.Context, _ proto.ChatQueryParams, _ func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
			return &proto.ChatStreamChunk{Type: "done", Text: "", ConversationID: "c_backoff"}, nil
		},
		turnsFn: func(_ context.Context, _ string) (*proto.ListConversationTurnsResult, error) {
			errCalls.Add(1)
			return nil, errors.New("temporary rpc error")
		},
	}
	srvBackoff := NewBridgeServer(fbBackoff, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srvBackoff.daemonSocketPath = ""
	srvBackoff.recoveryPollInterval = 10 * time.Millisecond
	srvBackoff.recoveryIdleTimeout = 130 * time.Millisecond
	srvBackoff.recoveryMaxWait = 1 * time.Second

	_ = runBridgeRPC(t, srvBackoff, `{"jsonrpc":"2.0","id":121,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"백오프 테스트","wait_seconds":2}}}`)
	// 백오프 없이 10ms마다 돌면 130ms 동안 13회 이상 호출되지만, 20ms+40ms+80ms 백오프 적용 시 5회 이하로 억제된다.
	if got := errCalls.Load(); got > 6 {
		t.Fatalf("연속 실패 백오프가 적용되지 않았습니다: calls=%d", got)
	}
}

func TestBridgeJobBufferCapsAndPostDoneCleanup(t *testing.T) {
	job := &bridgeJob{
		id:        "job_cap",
		status:    bridgeJobRunning,
		seenTools: make(map[string]int),
	}
	job.mu.Lock()
	job.appendThoughtsLocked(strings.Repeat("생각", bridgeMaxThoughtsBytes))
	if job.thoughts.Len() > bridgeMaxThoughtsBytes {
		job.mu.Unlock()
		t.Fatalf("thoughts 상한 초과: got=%d max=%d", job.thoughts.Len(), bridgeMaxThoughtsBytes)
	}
	acts := make([]proto.RemoteToolActivity, bridgeMaxActivities+50)
	for i := range acts {
		acts[i] = proto.RemoteToolActivity{ID: string(rune('a'+i%26)) + "_" + strings.Repeat("x", 2) + time.Duration(i).String(), Name: "tool"}
	}
	job.appendActivitiesLocked(acts)
	if len(job.activities) > bridgeMaxActivities {
		job.mu.Unlock()
		t.Fatalf("activities 상한 초과: got=%d max=%d", len(job.activities), bridgeMaxActivities)
	}
	job.mu.Unlock()

	// 완료 후 중간 스트림 버퍼가 해제되는지 확인한다.
	fb := &fakeBridgeBackend{
		streamChunks: []proto.ChatStreamChunk{{Type: "data", Delta: "본문", ThoughtsDelta: "중간 사고"}},
		streamFinal:  &proto.ChatStreamChunk{Type: "done", Text: "최종 응답", ConversationID: "c_clean"},
	}
	srv := NewBridgeServer(fb, func() (*config.Config, error) { return &config.Config{DeviceID: "dev-1"}, nil })
	srv.daemonSocketPath = ""
	j := srv.startJob(proto.ChatQueryParams{Text: "hi"}, false, "", "")
	<-j.done
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.streamedText.Len() != 0 || j.thoughts.Len() != 0 || j.activities != nil {
		t.Fatalf("완료 후 중간 스트림 버퍼가 해제되어야 합니다: streamed=%d thoughts=%d acts=%d", j.streamedText.Len(), j.thoughts.Len(), len(j.activities))
	}
}

func newWorkdirTestServer(t *testing.T, root string, getwd func() (string, error)) (*BridgeServer, *fakeBridgeBackend) {
	t.Helper()
	fb := &fakeBridgeBackend{
		status:      &proto.UserStatusResult{},
		streamFinal: &proto.ChatStreamChunk{Type: "done", Text: "ok", ConversationID: "c_wd"},
	}
	cfg := &config.Config{DeviceID: "dev-local", DeviceName: "linux-box", ConnectedFolders: []string{root}}
	srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })
	srv.getwd = getwd
	return srv, fb
}

func TestBridgeServerRunInjectsWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	resolvedProj, _ := filepath.EvalSymlinks(proj)
	noWd := func() (string, error) { return "", errors.New("no cwd") }

	t.Run("explicit argument", func(t *testing.T) {
		srv, fb := newWorkdirTestServer(t, root, noWd)
		resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"빌드해줘","working_directory":"`+proj+`"}}}`)
		if resp.Error != nil {
			t.Fatalf("오류: %+v", resp.Error)
		}
		if !strings.Contains(fb.lastParams.Text, proj) || !strings.HasSuffix(fb.lastParams.Text, "빌드해줘") {
			t.Fatalf("작업 디렉터리 맥락 누락: %q", fb.lastParams.Text)
		}
	})

	t.Run("explicit outside connected folders is rejected", func(t *testing.T) {
		srv, fb := newWorkdirTestServer(t, root, noWd)
		resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"x","working_directory":"/etc"}}}`)
		res := resp.Result.(map[string]any)
		if res["isError"] != true {
			t.Fatalf("연결 폴더 밖 경로는 거부되어야 합니다: %+v", res)
		}
		if fb.lastParams.Text != "" {
			t.Fatal("거부된 요청이 전송되었습니다")
		}
	})

	t.Run("falls back to process cwd", func(t *testing.T) {
		srv, fb := newWorkdirTestServer(t, root, func() (string, error) { return proj, nil })
		runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"hi"}}}`)
		if !strings.Contains(fb.lastParams.Text, resolvedProj) && !strings.Contains(fb.lastParams.Text, proj) {
			t.Fatalf("cwd 폴백 누락: %q", fb.lastParams.Text)
		}
	})

	t.Run("cwd at connected root or outside is skipped", func(t *testing.T) {
		for _, wd := range []string{root, "/"} {
			srv, fb := newWorkdirTestServer(t, root, func() (string, error) { return wd, nil })
			runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"hi"}}}`)
			if fb.lastParams.Text != "hi" {
				t.Fatalf("wd=%s 에서 맥락이 붙으면 안 됩니다: %q", wd, fb.lastParams.Text)
			}
		}
	})

	t.Run("other device or non-agent is untouched", func(t *testing.T) {
		for _, extra := range []string{`"device_id":"dev-other"`, `"agent_task":false`} {
			srv, fb := newWorkdirTestServer(t, root, noWd)
			runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"hi","working_directory":"`+proj+`",`+extra+`}}}`)
			if fb.lastParams.Text != "hi" {
				t.Fatalf("%s 에서는 맥락을 붙이지 않아야 합니다: %q", extra, fb.lastParams.Text)
			}
		}
	})
}

func TestBridgePolicyBlockedReportingAndAnnotation(t *testing.T) {
	// 1) formatRunResult에 정책 차단 목록 및 원인/해결 안내가 포함되어야 한다.
	res := formatRunResult(
		"작업을 시도했으나 일부 파일 수정이 반영되지 않았습니다.",
		"c_pb",
		"gemini-2.5-pro",
		"linux-box",
		true,
		[]proto.RemoteToolActivity{
			{ID: "t1", Name: "view_file", Namespace: "client", ToolName: "view_file", Summary: "main.go"},
			{ID: "t2", Name: "write_to_file", Namespace: "client", ToolName: "write_to_file", Summary: "main.go", PolicyBlocked: true},
		},
	)
	if len(res.Content) == 0 {
		t.Fatal("결과 본문이 비어 있습니다")
	}
	text := res.Content[0].Text
	if !strings.Contains(text, "서버 정책 차단 감지") || !strings.Contains(text, "write_to_file(main.go)") {
		t.Fatalf("차단 도구 목록이 결과에 누락됨: %s", text)
	}
	if !strings.Contains(text, "기기 권한 문제가 아니라 Google 서버 정책 차단(PC 미도착)") {
		t.Fatalf("원인/해결 안내가 결과에 누락됨: %s", text)
	}

	// 2) 진행 중 브리핑(snapshotRunning)에도 정책 차단 정보가 포함되어야 한다.
	job := &bridgeJob{
		id:           "job_pb",
		status:       bridgeJobRunning,
		phase:        "streaming",
		startedAt:    time.Now(),
		localSession: true,
	}
	job.recordDaemonEventLocked(daemonToolEvent{SessionID: "c_pb", Phase: "session_connected"})
	job.recordDaemonEventLocked(daemonToolEvent{SessionID: "c_pb", CallID: "t1", ToolName: "view_file", Phase: "started"})
	job.appendActivitiesLocked([]proto.RemoteToolActivity{
		{ID: "t1", Name: "view_file", Namespace: "client", ToolName: "view_file"},
		{ID: "t2", Name: "write_to_file", Namespace: "client", ToolName: "write_to_file"},
		{ID: "t3", Name: "Google Search", Namespace: "google", ToolName: "search"},
		{ID: "t4", Name: "Running MCP tool", Namespace: "client", ToolName: "execute_mcp"},
	})
	job.annotatePolicyBlockedLocked()

	if job.activities[0].PolicyBlocked {
		t.Fatal("수신된 t1이 정책 차단으로 오탐됨")
	}
	if !job.activities[1].PolicyBlocked {
		t.Fatal("미수신 client 도구 t2가 PolicyBlocked=true로 마킹되어야 함")
	}
	if job.activities[2].PolicyBlocked {
		t.Fatal("서버 도구 t3가 정책 차단으로 오탐됨")
	}
	if job.activities[3].PolicyBlocked {
		t.Fatal("ID 없이 도착하는 execute_mcp가 정책 차단으로 오탐됨")
	}

	brief := job.snapshotRunning(time.Now())
	if len(brief.Content) == 0 || !strings.Contains(brief.Content[0].Text, "policy_blocked_tools") || !strings.Contains(brief.Content[0].Text, "policy_blocked_notice") {
		t.Fatalf("진행 브리핑에 정책 차단 필드가 누락됨: %+v", brief.Content)
	}
}

// 도착한 호출을 모두 기록했을 때만 "도착하지 않음"을 차단으로 볼 수 있다.
func TestBridgePolicyBlockedNeedsFullArrivalRecord(t *testing.T) {
	const run = `{"jsonrpc":"2.0","id":130,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"파일 만들기","conversation_id":"c_pb","agent_task":true,"wait_seconds":5}}}`
	for _, tc := range []struct {
		name         string
		localSession bool
		calls        int  // 이 작업에서 PC에 도착한 호출 수
		daemonDrops  bool // 작업 도중 데몬 이벤트 구독이 끊김
		wantBlocked  bool
	}{
		{"기록이 온전함", true, 1, false, true},
		{"작업 도중 구독이 끊김", true, 1, true, false},
		{"기록 상한을 넘김", true, bridgeMaxActivities + 1, false, false},
		{"이 PC가 받을 준비가 안 된 작업", false, 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("unix", filepath.Join(t.TempDir(), "d.sock"))
			if err != nil {
				t.Fatalf("테스트 unix 소켓 생성 실패: %v", err)
			}
			daemon := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for i := range tc.calls {
					fmt.Fprintf(w, "event: tool\ndata: {\"session_id\":\"c_pb\",\"call_id\":\"call_%d\",\"tool_name\":\"view_file\",\"phase\":\"started\"}\n\n", i)
				}
				w.(http.Flusher).Flush()
				if !tc.daemonDrops {
					<-r.Context().Done()
				}
			})}
			go daemon.Serve(ln)
			defer daemon.Close()

			cfg := &config.Config{DeviceID: "dev-local", DeviceName: "linux-box"}
			fb := &fakeBridgeBackend{}
			srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })
			srv.daemonSocketPath = ln.Addr().String()
			srv.ensureLocalSession = func(context.Context, string, bool) bool { return tc.localSession }
			defer srv.Close()

			// 브리지가 데몬 이벤트를 모두 읽은 뒤에 답을 끝낸다.
			wantLost := tc.daemonDrops || tc.calls > bridgeMaxActivities
			fb.streamFn = func(context.Context, proto.ChatQueryParams, func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
				for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
					srv.jobsMu.Lock()
					job := srv.jobs[srv.jobOrder[0]]
					srv.jobsMu.Unlock()
					job.mu.Lock()
					ready := len(job.daemonReceivedCallIDs) == min(tc.calls, bridgeMaxActivities) && job.daemonCallsLost == wantLost
					job.mu.Unlock()
					if ready {
						return &proto.ChatStreamChunk{Type: "done", Text: "끝", ConversationID: "c_pb", ToolActivities: []proto.RemoteToolActivity{
							{ID: "call_0", Name: "Viewing file", Namespace: "client", ToolName: "view_file"},
							{ID: "call_never", Name: "Writing file", Namespace: "client", ToolName: "write_to_file"},
						}}, nil
					}
				}
				return nil, errors.New("데몬 이벤트를 받지 못함")
			}

			resp := runBridgeRPC(t, srv, run)
			text := resp.Result.(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
			if !strings.Contains(text, "끝") {
				t.Fatalf("작업이 끝나지 않음: %q", text)
			}
			if got := strings.Contains(text, "서버 정책 차단 감지"); got != tc.wantBlocked {
				t.Fatalf("차단 안내 표시 = %v, want %v: %q", got, tc.wantBlocked, text)
			}
		})
	}
}

func TestBridgeServerRunPrefetchesMetadataInParallel(t *testing.T) {
	const rpcDelay = 80 * time.Millisecond
	fb := &fakeBridgeBackend{
		statusFn: func(_ context.Context) (*proto.UserStatusResult, error) {
			time.Sleep(rpcDelay)
			return &proto.UserStatusResult{
				Models: []proto.BardModeOption{
					{ID: "m-pro", TitleForPicker: "Pro", ModeCategory: 5, SupportsThinking: true},
				},
			}, nil
		},
		turnsFn: func(_ context.Context, _ string) (*proto.ListConversationTurnsResult, error) {
			time.Sleep(rpcDelay)
			return &proto.ListConversationTurnsResult{
				Turns: []proto.ConversationTurn{
					{RequestID: "req_prev", ResponseID: "resp_prev"},
				},
			}, nil
		},
		devicesFn: func(_ context.Context) ([]proto.RegisteredDeviceSummary, error) {
			time.Sleep(rpcDelay)
			return []proto.RegisteredDeviceSummary{
				{
					DeviceID:       "dev-1",
					DeviceName:     "dev-box",
					DeliveryToken:  "tok-delivery",
					RawDesktopInfo: []byte{0x0a, 0x03, 'b', 'o', 'x'},
				},
			}, nil
		},
		streamFinal: &proto.ChatStreamChunk{
			Type:           "done",
			Text:           "ok",
			ConversationID: "c_par",
		},
	}

	cfg := &config.Config{
		DeviceID:   "dev-1",
		DeviceName: "dev-box",
		MCPBridge: config.MCPBridgeConfig{
			DefaultModel:         "Pro",
			DefaultThinkingLevel: "medium",
		},
	}
	srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })
	srv.daemonSocketPath = ""

	start := time.Now()
	resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"병렬 사전 조회 테스트","conversation_id":"c_par"}}}`)
	elapsed := time.Since(start)
	if resp.Error != nil {
		t.Fatalf("run 오류: %+v", resp.Error)
	}
	if elapsed >= 210*time.Millisecond {
		t.Fatalf("사전 RPC 3건이 병렬 실행되지 않고 직렬 누적됨: elapsed=%v", elapsed)
	}
	if fb.lastParams.ModeVariantID != "m-pro" || fb.lastParams.ParentRequestID != "req_prev" ||
		fb.lastParams.TargetDeliveryToken != "tok-delivery" || len(fb.lastParams.TargetDesktopInfoRaw) == 0 {
		t.Fatalf("병렬 사전 조회 결과가 StreamQuery 파라미터에 반영되지 않음: %+v", fb.lastParams)
	}
}

func TestBridgeServerLocalSessionProactiveAndFallback(t *testing.T) {
	t.Run("기존 대화 로컬 데몬 준비 시 TargetIsLocalSession 활성화 및 선제 연결", func(t *testing.T) {
		fb := &fakeBridgeBackend{
			devices: []proto.RegisteredDeviceSummary{{
				DeviceID:       "dev-local",
				DeviceName:     "linux-box",
				DeliveryToken:  "tok-remote",
				RawDesktopInfo: []byte{0x0a, 0x03, 'b', 'o', 'x'},
			}},
			streamFinal: &proto.ChatStreamChunk{Type: "done", Text: "ok", ConversationID: "c_existing"},
		}
		cfg := &config.Config{DeviceID: "dev-local", DeviceName: "linux-box"}
		srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })
		srv.daemonSocketPath = ""

		var ensured []string
		srv.ensureLocalSession = func(_ context.Context, routingKey string, _ bool) bool {
			ensured = append(ensured, routingKey)
			return true
		}

		resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":101,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"테스트","conversation_id":"c_existing"}}}`)
		if resp.Error != nil {
			t.Fatalf("run 오류: %+v", resp.Error)
		}
		if !fb.lastParams.TargetIsLocalSession {
			t.Fatal("TargetIsLocalSession이 true로 설정되지 않았습니다")
		}
		if fb.lastParams.TargetDeliveryToken != "" {
			t.Fatalf("로컬 세션에서 TargetDeliveryToken이 비어 있어야 함: %q", fb.lastParams.TargetDeliveryToken)
		}
		if len(ensured) != 1 || ensured[0] != "c_existing" {
			t.Fatalf("기존 대화 선제 세션 호출 불일치: %+v", ensured)
		}
	})

	t.Run("새 대화 로컬 세션에서 identifiers 수신 즉시 선제 세션 시작", func(t *testing.T) {
		ensuredCh := make(chan string, 1)
		fb := &fakeBridgeBackend{
			devices: []proto.RegisteredDeviceSummary{{
				DeviceID:       "dev-local",
				DeviceName:     "linux-box",
				DeliveryToken:  "tok-remote",
				RawDesktopInfo: []byte{0x0a, 0x03, 'b', 'o', 'x'},
			}},
			streamChunks: []proto.ChatStreamChunk{
				{Type: "identifiers", ConversationID: "c_new_local"},
				{Type: "data", Delta: "완료", ConversationID: "c_new_local"},
			},
			streamFinal: &proto.ChatStreamChunk{Type: "done", Text: "완료", ConversationID: "c_new_local"},
		}
		cfg := &config.Config{DeviceID: "dev-local", DeviceName: "linux-box"}
		srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })
		srv.daemonSocketPath = ""
		srv.checkLocalDaemon = func(_ context.Context) bool { return true }
		srv.ensureLocalSession = func(_ context.Context, routingKey string, _ bool) bool {
			select {
			case ensuredCh <- routingKey:
			default:
			}
			return true
		}

		resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":102,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"새 대화"}}}`)
		if resp.Error != nil {
			t.Fatalf("run 오류: %+v", resp.Error)
		}
		if !fb.lastParams.TargetIsLocalSession || fb.lastParams.TargetDeliveryToken != "" {
			t.Fatalf("새 대화 로컬 세션 파라미터 불일치: %+v", fb.lastParams)
		}
		select {
		case got := <-ensuredCh:
			if got != "c_new_local" {
				t.Fatalf("선제 세션 키 불일치: got=%q", got)
			}
		case <-time.After(time.Second):
			t.Fatal("identifiers 수신 후 선제 세션 호출이 발생하지 않았습니다")
		}
	})

	t.Run("데몬 미응답 시 기존 원격 모드(delivery_token 포함)로 폴백", func(t *testing.T) {
		fb := &fakeBridgeBackend{
			devices: []proto.RegisteredDeviceSummary{{
				DeviceID:       "dev-local",
				DeviceName:     "linux-box",
				DeliveryToken:  "tok-remote",
				RawDesktopInfo: []byte{0x0a, 0x03, 'b', 'o', 'x'},
			}},
			streamFinal: &proto.ChatStreamChunk{Type: "done", Text: "ok", ConversationID: "c_fb"},
		}
		cfg := &config.Config{DeviceID: "dev-local", DeviceName: "linux-box"}
		srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })
		srv.daemonSocketPath = ""
		srv.checkLocalDaemon = func(_ context.Context) bool { return false }

		resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":103,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"폴백 테스트"}}}`)
		if resp.Error != nil {
			t.Fatalf("run 오류: %+v", resp.Error)
		}
		if fb.lastParams.TargetIsLocalSession {
			t.Fatal("데몬 미응답 시 TargetIsLocalSession=false로 폴백해야 합니다")
		}
		if fb.lastParams.TargetDeliveryToken != "tok-remote" {
			t.Fatalf("폴백 시 TargetDeliveryToken이 유지되어야 함: %q", fb.lastParams.TargetDeliveryToken)
		}
	})

	t.Run("GEMINI_DISABLE_LOCAL_SESSION=1 설정 시 원격 모드 유지", func(t *testing.T) {
		t.Setenv("GEMINI_DISABLE_LOCAL_SESSION", "1")
		fb := &fakeBridgeBackend{
			devices: []proto.RegisteredDeviceSummary{{
				DeviceID:       "dev-local",
				DeviceName:     "linux-box",
				DeliveryToken:  "tok-remote",
				RawDesktopInfo: []byte{0x0a, 0x03, 'b', 'o', 'x'},
			}},
			streamFinal: &proto.ChatStreamChunk{Type: "done", Text: "ok", ConversationID: "c_off"},
		}
		cfg := &config.Config{DeviceID: "dev-local", DeviceName: "linux-box"}
		srv := NewBridgeServer(fb, func() (*config.Config, error) { return cfg, nil })
		srv.daemonSocketPath = ""
		srv.checkLocalDaemon = func(_ context.Context) bool { return true }

		resp := runBridgeRPC(t, srv, `{"jsonrpc":"2.0","id":104,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"킬스위치 테스트"}}}`)
		if resp.Error != nil {
			t.Fatalf("run 오류: %+v", resp.Error)
		}
		if fb.lastParams.TargetIsLocalSession || fb.lastParams.TargetDeliveryToken != "tok-remote" {
			t.Fatalf("킬스위치 적용 실패: %+v", fb.lastParams)
		}
	})
}

func TestBridgeTellsTheDaemonAboutATemporaryChat(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	bodies := make(chan string, 1)
	daemon := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/remote/sessions/ensure" {
			body, _ := io.ReadAll(r.Body)
			bodies <- string(body)
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	})}
	go func() { _ = daemon.Serve(ln) }()
	defer daemon.Close()

	for _, temporary := range []bool{true, false} {
		told := ""
		fb := &fakeBridgeBackend{
			streamFn: func(_ context.Context, _ proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
				_ = onChunk(proto.ChatStreamChunk{Type: "identifiers", ConversationID: "c_new"})
				select {
				case told = <-bodies:
				case <-time.After(3 * time.Second):
				}
				return &proto.ChatStreamChunk{Type: "done", Text: "ok", ConversationID: "c_new"}, nil
			},
		}
		srv := NewBridgeServer(fb, func() (*config.Config, error) {
			return &config.Config{DeviceID: "dev-local", DeviceName: "linux-box"}, nil
		})
		srv.daemonSocketPath = sock
		srv.checkLocalDaemon = func(context.Context) bool { return true }
		resp := runBridgeRPC(t, srv, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gemini_remote_run","arguments":{"prompt":"비밀","temporary":%v}}}`, temporary))
		if resp.Error != nil {
			t.Fatalf("run 오류: %+v", resp.Error)
		}
		if want := fmt.Sprintf(`{"routing_key":"c_new","temporary":%v}`, temporary); told != want {
			t.Fatalf("데몬이 들은 말: got=%q want=%q", told, want)
		}
	}
}
