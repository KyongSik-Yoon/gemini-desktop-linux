package robin

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/mcp"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

func encodeConnectAck(connected bool, sessionID string) []byte {
	ack := proto.NewBuilder()
	ack.AppendBool(1, connected)
	if sessionID != "" {
		ack.AppendString(2, sessionID)
	}
	resp := proto.NewBuilder()
	resp.AppendMessage(1, ack.Bytes())
	return resp.Bytes()
}

func encodeToolCall(name, id string, args map[string]any) []byte {
	fc := proto.NewBuilder()
	fc.AppendString(1, name)
	if id != "" {
		fc.AppendString(2, id)
	}
	if len(args) > 0 {
		fc.AppendMessage(3, proto.EncodeStruct(args))
	}
	argsMsg := proto.NewBuilder()
	argsMsg.AppendMessage(1, fc.Bytes())
	resp := proto.NewBuilder()
	resp.AppendMessage(2, argsMsg.Bytes())
	return resp.Bytes()
}

func encodeSessionComplete(convID string) []byte {
	resp := proto.NewBuilder()
	resp.AppendMessage(3, nil)
	if convID != "" {
		resp.AppendString(5, convID)
	}
	return resp.Bytes()
}

func writeGRPCResponseFrame(w http.ResponseWriter, flusher http.Flusher, payload []byte) error {
	if _, err := w.Write(FrameGRPC(payload)); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func newTestH2StreamClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)

	tr := &http2.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
			NextProtos:         []string{"h2"},
		},
	}
	t.Cleanup(tr.CloseIdleConnections)

	cfg := &config.Config{
		DeviceID:   "TEST-DEVICE-STREAM",
		DeviceName: "TestLinux",
	}
	mcpReg := mcp.NewRegistry(cfg)
	t.Cleanup(mcpReg.Close)
	exec := tools.NewExecutor(cfg, nil, nil, mcpReg)
	t.Cleanup(exec.Close)

	cli := &Client{
		cfg:                cfg,
		executor:           exec,
		mcpReg:             mcpReg,
		h2Client:           &http.Client{Transport: tr},
		sessionID:          "test-session",
		remoteToolEndpoint: srv.URL + PathExecuteTools,
		accessTokenFn: func(ctx context.Context) (string, error) {
			return "test-token", nil
		},
	}
	return cli, srv
}

func TestActiveTurnDefersRolloverUntilSessionComplete(t *testing.T) {
	var streamCount atomic.Int32
	var clientHalfClosed atomic.Bool
	var secondStreamOpened atomic.Bool

	cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		n := streamCount.Add(1)
		// 첫 connect 프레임 읽기
		if _, err := ReadGRPCFrame(r.Body); err != nil {
			t.Errorf("stream %d connect 프레임 읽기 실패: %v", n, err)
			return
		}

		if n == 1 {
			_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(true, "c_turn13"))
			// 턴 시작: list_mcp 도구 호출 전송
			_ = writeGRPCResponseFrame(w, flusher, encodeToolCall("list_mcp", "", nil))
			// 클라이언트의 도구 응답 프레임 수신 대기
			if _, err := ReadGRPCFrame(r.Body); err != nil {
				t.Errorf("도구 결과 프레임 수신 실패: %v", err)
				return
			}
			// 롤오버 주기(90ms)를 넘겨 180ms 대기 — 활성 턴이므로 클라이언트가 끊지 않아야 한다.
			time.Sleep(180 * time.Millisecond)
			if err := writeGRPCResponseFrame(w, flusher, encodeSessionComplete("c_turn13")); err != nil {
				t.Errorf("SessionComplete 전송 실패(롤오버가 활성 턴 중 스트림을 끊음): %v", err)
				return
			}
			// 클라이언트가 half-close(EOF)를 먼저 보내고 정상 종료하는지 확인
			if _, err := io.ReadAll(r.Body); err == nil {
				clientHalfClosed.Store(true)
			}
			w.Header().Set("Grpc-Status", "0")
			return
		}

		// 두 번째 스트림은 세션 종료(connected=false)를 돌려주어 전체 세션 루프를 종료한다.
		secondStreamOpened.Store(true)
		_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(false, "c_turn13"))
		w.Header().Set("Grpc-Status", "0")
	})

	cli.rolloverInterval = 90 * time.Millisecond
	cli.activeTurnRolloverGrace = 600 * time.Millisecond
	cli.gracefulCloseTimeout = 500 * time.Millisecond
	cli.gracefulReconnectDelay = 30 * time.Millisecond
	cli.forcedReconnectDelay = 200 * time.Millisecond
	cli.shortStreamThreshold = 10 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := cli.ExecuteRemoteToolsSessionWithHooks(ctx, "c_turn13", "tok_1", SessionHooks{}); err != nil {
		t.Fatalf("세션 실행 오류: %v", err)
	}
	if !clientHalfClosed.Load() {
		t.Fatal("SessionComplete 이후 클라이언트가 half-close(EOF) 없이 스트림을 강제 종료했습니다")
	}
	if !secondStreamOpened.Load() {
		t.Fatal("SessionComplete 이후 후속 스트림이 열리지 않았습니다")
	}
	if got := streamCount.Load(); got != 2 {
		t.Fatalf("활성 턴 중 중복 롤오버 없이 총 2회(초기+1회 갱신)만 연결되어야 함: got=%d", got)
	}
}

func TestDeferredRolloverGraceTimeoutFallback(t *testing.T) {
	var halfClosed atomic.Bool

	cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		if _, err := ReadGRPCFrame(r.Body); err != nil {
			return
		}
		_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(true, "c_stuck"))
		_ = writeGRPCResponseFrame(w, flusher, encodeToolCall("list_mcp", "", nil))
		if _, err := ReadGRPCFrame(r.Body); err != nil {
			return
		}
		// SessionComplete를 보내지 않고 클라이언트의 지연 롤오버 유예 만료(half-close)를 기다린다.
		if _, err := io.ReadAll(r.Body); err == nil {
			halfClosed.Store(true)
		}
		w.Header().Set("Grpc-Status", "0")
	})

	cli.rolloverInterval = 60 * time.Millisecond
	cli.activeTurnRolloverGrace = 100 * time.Millisecond
	cli.gracefulCloseTimeout = 400 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	start := time.Now()
	res := cli.runSingleRemoteToolStream(ctx, "c_stuck", "", SessionHooks{})
	elapsed := time.Since(start)

	if res.outcome != streamRenewAcrossTurns {
		t.Fatalf("유예 만료 후 streamRenewAcrossTurns여야 함: got=%v err=%v", res.outcome, res.err)
	}
	if !res.gracefulEOF || !halfClosed.Load() {
		t.Fatalf("유예 만료 시에도 half-close 기반 정상 종료여야 함: gracefulEOF=%v halfClosed=%v", res.gracefulEOF, halfClosed.Load())
	}
	if elapsed < 140*time.Millisecond {
		t.Fatalf("롤오버(60ms)+유예(100ms) 이전에 조기 종료되었습니다: elapsed=%v", elapsed)
	}
}

func TestForcedCloseUsesLongerReconnectCooldown(t *testing.T) {
	var mu sync.Mutex
	var connectTimes []time.Time
	releaseFirst := make(chan struct{})
	defer close(releaseFirst)

	cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		mu.Lock()
		connectTimes = append(connectTimes, time.Now())
		idx := len(connectTimes)
		mu.Unlock()

		if _, err := ReadGRPCFrame(r.Body); err != nil {
			return
		}
		if idx == 1 {
			_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(true, "c_forced"))
			// half-close가 와도 응답 스트림 EOF를 닫지 않고 버텨 강제 종료(gracefulEOF=false)를 유도한다.
			select {
			case <-r.Context().Done():
			case <-releaseFirst:
			}
			return
		}
		_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(false, "c_forced"))
		w.Header().Set("Grpc-Status", "0")
	})

	cli.rolloverInterval = 60 * time.Millisecond
	cli.gracefulCloseTimeout = 80 * time.Millisecond
	cli.gracefulReconnectDelay = 20 * time.Millisecond
	cli.forcedReconnectDelay = 220 * time.Millisecond
	cli.shortStreamThreshold = 10 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := cli.ExecuteRemoteToolsSessionWithHooks(ctx, "c_forced", "", SessionHooks{}); err != nil {
		t.Fatalf("세션 실행 오류: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(connectTimes) != 2 {
		t.Fatalf("총 2회 연결되어야 함: got=%d", len(connectTimes))
	}
	gap := connectTimes[1].Sub(connectTimes[0])
	// 최소 rollover(60ms) + gracefulCloseTimeout(80ms) + forcedReconnectDelay(220ms) = 360ms 근방
	if gap < 300*time.Millisecond {
		t.Fatalf("강제 종료 후 충분한 재연결 쿨다운(forcedReconnectDelay)이 적용되지 않았습니다: gap=%v", gap)
	}
}

func TestRefreshChRefreshesOnlyWhenIdle(t *testing.T) {
	t.Run("유휴_상태에서는_즉시_정상종료_갱신", func(t *testing.T) {
		var halfClosed atomic.Bool
		connectedCh := make(chan struct{})

		cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
			flusher := w.(http.Flusher)
			w.Header().Set("Content-Type", "application/grpc")
			w.Header().Set("Trailer", "Grpc-Status")
			w.WriteHeader(http.StatusOK)
			flusher.Flush()

			if _, err := ReadGRPCFrame(r.Body); err != nil {
				return
			}
			_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(true, "c_hint_idle"))
			close(connectedCh)
			if _, err := io.ReadAll(r.Body); err == nil {
				halfClosed.Store(true)
			}
			w.Header().Set("Grpc-Status", "0")
		})

		cli.rolloverInterval = 5 * time.Second
		cli.gracefulCloseTimeout = 400 * time.Millisecond

		refreshCh := make(chan struct{}, 1)
		go func() {
			<-connectedCh
			refreshCh <- struct{}{}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		res := cli.runSingleRemoteToolStream(ctx, "c_hint_idle", "", SessionHooks{RefreshCh: refreshCh})
		if res.outcome != streamRenewAcrossTurns || !res.fromHintRefresh || !res.gracefulEOF || !halfClosed.Load() {
			t.Fatalf("유휴 힌트 갱신 결과 불일치: %+v halfClosed=%v", res, halfClosed.Load())
		}
	})

	t.Run("활성_턴_진행중에는_RefreshCh_무시", func(t *testing.T) {
		toolDoneCh := make(chan struct{})
		refreshSent := make(chan struct{})

		cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
			flusher := w.(http.Flusher)
			w.Header().Set("Content-Type", "application/grpc")
			w.Header().Set("Trailer", "Grpc-Status")
			w.WriteHeader(http.StatusOK)
			flusher.Flush()

			if _, err := ReadGRPCFrame(r.Body); err != nil {
				return
			}
			_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(true, "c_hint_active"))
			_ = writeGRPCResponseFrame(w, flusher, encodeToolCall("list_mcp", "", nil))
			if _, err := ReadGRPCFrame(r.Body); err != nil {
				t.Errorf("도구 결과 수신 실패: %v", err)
				return
			}
			close(toolDoneCh)
			<-refreshSent
			time.Sleep(80 * time.Millisecond)
			if err := writeGRPCResponseFrame(w, flusher, encodeSessionComplete("c_hint_active")); err != nil {
				t.Errorf("활성 턴 중 RefreshCh가 스트림을 끊음: %v", err)
				return
			}
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("Grpc-Status", "0")
		})

		cli.rolloverInterval = 5 * time.Second
		cli.gracefulCloseTimeout = 400 * time.Millisecond

		refreshCh := make(chan struct{}, 1)
		go func() {
			<-toolDoneCh
			refreshCh <- struct{}{}
			close(refreshSent)
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		res := cli.runSingleRemoteToolStream(ctx, "c_hint_active", "", SessionHooks{RefreshCh: refreshCh})
		if res.outcome != streamRenewAcrossTurns || res.fromHintRefresh || !res.gracefulEOF {
			t.Fatalf("활성 턴에서는 RefreshCh를 무시하고 SessionComplete로 종료해야 함: %+v", res)
		}
	})
}

func TestCanParallelizeToolBatch(t *testing.T) {
	if canParallelizeToolBatch([]proto.RemoteFunctionCall{{Name: "client:read_file"}}) {
		t.Fatal("단건 호출은 병렬 배치 대상이 아니어야 함")
	}
	if !canParallelizeToolBatch([]proto.RemoteFunctionCall{
		{Name: "client:view_file"},
		{Name: "grep_search"},
		{Name: "client:list_dir"},
	}) {
		t.Fatal("읽기 전용 다중 호출은 병렬 실행 가능해야 함")
	}
	if canParallelizeToolBatch([]proto.RemoteFunctionCall{
		{Name: "client:view_file"},
		{Name: "client:replace_file_content"},
	}) {
		t.Fatal("쓰기 도구가 포함된 배치는 순차 실행해야 함")
	}
	if canParallelizeToolBatch([]proto.RemoteFunctionCall{
		{Name: "client:run_command"},
		{Name: "client:read_file"},
	}) {
		t.Fatal("셸 명령이 포함된 배치는 순차 실행해야 함")
	}
	if !canParallelizeToolBatch([]proto.RemoteFunctionCall{
		{
			Name: "client:execute_mcp",
			Args: map[string]any{"ServerName": "local_agent", "ToolName": "delegate_task"},
		},
		{
			Name: "client:execute_mcp",
			Args: map[string]any{"ServerName": "local_agent", "ToolName": "delegate_task"},
		},
	}) {
		t.Fatal("local_agent delegate_task batches should run in parallel")
	}
	if canParallelizeToolBatch([]proto.RemoteFunctionCall{
		{
			Name: "client:execute_mcp",
			Args: map[string]any{"ServerName": "local_agent", "ToolName": "delegate_task"},
		},
		{
			Name: "client:execute_mcp",
			Args: map[string]any{"ServerName": "git", "ToolName": "git_status"},
		},
	}) {
		t.Fatal("non-local_agent execute_mcp calls must not be parallelized")
	}
}

func TestExecuteRemoteToolsProactiveRetriesUntilSessionReady(t *testing.T) {
	var attempts atomic.Int32
	cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		if _, err := ReadGRPCFrame(r.Body); err != nil {
			return
		}
		if n == 1 {
			// 첫 시도는 서버 세션 미등록(connected=false) 응답
			_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(false, ""))
			w.Header().Set("Grpc-Status", "0")
			return
		}
		if n == 2 {
			// 두 번째 시도는 NOT_FOUND(status=5)
			w.Header().Set("Grpc-Status", "5")
			return
		}
		if n == 3 {
			// 세 번째 시도에서 정상 연결 후 턴 완료
			_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(true, "c_proactive"))
			_ = writeGRPCResponseFrame(w, flusher, encodeSessionComplete("c_proactive"))
			_, _ = io.ReadAll(r.Body)
			w.Header().Set("Grpc-Status", "0")
			return
		}
		// 턴 완료 후 멀티턴 갱신 연결에서는 세션 종료 확인
		_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(false, ""))
		w.Header().Set("Grpc-Status", "0")
	})

	cli.proactiveRetryBaseDelay = 10 * time.Millisecond
	cli.gracefulReconnectDelay = 10 * time.Millisecond
	cli.forcedReconnectDelay = 10 * time.Millisecond
	cli.gracefulCloseTimeout = 200 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := cli.ExecuteRemoteToolsSessionWithHooks(ctx, "c_proactive", "", SessionHooks{Proactive: true}); err != nil {
		t.Fatalf("선제 로컬 세션 재시도 실패: %v", err)
	}
	if got := attempts.Load(); got != 4 {
		t.Fatalf("예상 연결 시도 횟수 불일치: got=%d want=4", got)
	}
}

// 서버는 도구 호출을 다시 보내지 않는다. 스트림을 닫는 중에 온 호출을 버리면 답이 빈 채로 끝난다.
func TestCallsArrivingWhileClosingAreAnsweredOnTheNextStream(t *testing.T) {
	for _, tc := range []struct {
		name       string
		closeBy    string // 첫 스트림을 닫게 하는 까닭
		serverEOF  bool   // 서버가 첫 스트림을 스스로 끝냈는지
		failSecond bool   // 두 번째 연결이 실패하는지
	}{
		{"유휴 복구 신호", "refresh", true, false},
		{"240초 롤오버", "rollover", true, false},
		{"지난 턴이 막 끝남", "complete", true, false},
		{"서버가 스트림을 끝내지 않음", "refresh", false, false},
		{"턴이 끝난 뒤 서버가 스트림을 끝내지 않음", "complete", false, false},
		{"다음 연결이 한 번 실패함", "refresh", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var streams atomic.Int32
			var failed atomic.Bool
			refreshCh := make(chan struct{}, 1)
			answered := make(chan string, 1)
			cli, _ := newTestH2StreamClient(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.failSecond && streams.Load() == 1 && failed.CompareAndSwap(false, true) {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				flusher := w.(http.Flusher)
				w.Header().Set("Content-Type", "application/grpc")
				w.Header().Set("Trailer", "Grpc-Status")
				w.WriteHeader(http.StatusOK)
				flusher.Flush()
				if _, err := ReadGRPCFrame(r.Body); err != nil {
					return
				}
				n := streams.Add(1)
				_ = writeGRPCResponseFrame(w, flusher, encodeConnectAck(n < 4, "c_closing"))
				switch n {
				case 1:
					switch tc.closeBy {
					case "refresh":
						refreshCh <- struct{}{}
					case "complete":
						_ = writeGRPCResponseFrame(w, flusher, encodeSessionComplete("c_closing"))
					}
					_, _ = io.ReadAll(r.Body) // PC가 보내는 쪽을 닫을 때까지 기다린다
					_ = writeGRPCResponseFrame(w, flusher, encodeToolCall("list_mcp", "", nil))
					_ = writeGRPCResponseFrame(w, flusher, encodeToolCall("no_such_tool", "call_7", nil))
					if !tc.serverEOF {
						<-r.Context().Done()
					}
				case 2:
					if result, err := ReadGRPCFrame(r.Body); err == nil {
						answered <- string(result)
					}
				case 3: // 이미 답한 호출에 또 답하면 안 된다
					_ = writeGRPCResponseFrame(w, flusher, encodeSessionComplete("c_closing"))
					if extra, _ := io.ReadAll(r.Body); len(extra) > 0 {
						t.Errorf("답을 한 번 더 보냄: %q", extra)
					}
				}
				w.Header().Set("Grpc-Status", "0")
			})
			cli.rolloverInterval = 5 * time.Second
			if tc.closeBy == "rollover" {
				cli.rolloverInterval = 80 * time.Millisecond
			}
			cli.gracefulCloseTimeout = 300 * time.Millisecond
			cli.gracefulReconnectDelay = 10 * time.Millisecond
			cli.forcedReconnectDelay = 20 * time.Millisecond
			cli.shortStreamThreshold = time.Millisecond

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var started sync.Map
			err := cli.ExecuteRemoteToolsSessionWithHooks(ctx, "c_closing", "", SessionHooks{
				RefreshCh: refreshCh,
				OnToolEvent: func(ev ToolExecEvent) {
					if ev.Phase == "started" {
						if _, again := started.LoadOrStore(ev.ToolName, true); again {
							t.Errorf("%s 를 두 번 실행함", ev.ToolName)
						}
					}
				},
			})
			if err != nil || len(answered) != 1 {
				t.Fatalf("닫는 중에 온 호출에 답하지 않음: err=%v", err)
			}
			if got := <-answered; !strings.Contains(got, "list_mcp") || !strings.Contains(got, "call_7") {
				t.Errorf("닫는 중에 온 호출 둘에 모두 답해야 함: %q", got)
			}
		})
	}
}

// streamChunks는 ProcessQuery 응답 프레임을 흉내 내 StreamQuery를 돌리고, 화면으로 나간 이벤트와 마지막 결과를 돌려준다.
func streamChunks(t *testing.T, events ...[]byte) ([]proto.ChatStreamChunk, *proto.ChatStreamChunk) {
	t.Helper()
	var body bytes.Buffer
	for _, ev := range events {
		stream := proto.NewBuilder()
		stream.AppendMessage(1, ev)
		frame := proto.NewBuilder()
		frame.AppendMessage(1003, stream.Bytes())
		body.Write(FrameGRPC(frame.Bytes()))
	}
	cli := &Client{
		cfg:     &config.Config{DeviceID: "DEV-1", Locale: "en-US"},
		authMgr: newTestAuthManager(t),
		h2Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{},
				Trailer:    http.Header{"Grpc-Status": {"0"}},
				Body:       io.NopCloser(&body),
			}, nil
		})},
	}
	var got []proto.ChatStreamChunk
	final, err := cli.StreamQuery(context.Background(), proto.ChatQueryParams{Text: "hi"}, func(ch proto.ChatStreamChunk) error {
		got = append(got, ch)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got, final
}

// answerEvent는 글과 모델의 생각을, taskEvent는 태스크의 생각 한 단계와 상태를 싣는다.
func answerEvent(text, thoughts string, state int32) []byte {
	mr := proto.NewBuilder()
	for i, s := range []string{text, thoughts} {
		if s == "" {
			continue
		}
		dt := proto.NewBuilder()
		dt.AppendString(1, s)
		if i == 0 {
			mr.AppendMessage(2, dt.Bytes())
		} else {
			th := proto.NewBuilder()
			th.AppendMessage(1, dt.Bytes())
			mr.AppendMessage(12, th.Bytes())
		}
	}
	mr.AppendInt32(19, state)
	ev := proto.NewBuilder()
	ev.AppendMessage(1, mr.Bytes())
	return ev.Bytes()
}

func taskEvent(step string, state int32) []byte {
	remy := proto.NewBuilder()
	if step != "" {
		remy.AppendString(4, step)
	}
	if state != 0 {
		st := proto.NewBuilder()
		st.AppendInt32(1, state)
		remy.AppendMessage(5, st.Bytes())
	}
	status := proto.NewBuilder()
	status.AppendMessage(13, remy.Bytes())
	ev := proto.NewBuilder()
	ev.AppendMessage(6, status.Bytes())
	return ev.Bytes()
}

func TestStreamThoughtsKeepEveryStepInOrder(t *testing.T) {
	cases := []struct {
		name   string
		events [][]byte
		want   string
	}{
		{"a later step that starts like the first one is a new step",
			[][]byte{taskEvent("Reading a file", 4), taskEvent("Checking it", 4), taskEvent("Reading a file again", 4)},
			"Reading a file\n\nChecking it\n\nReading a file again"},
		{"a step that starts like the only one before it is a new step",
			[][]byte{taskEvent("Reading a file", 4), taskEvent("Reading a file again", 4)},
			"Reading a file\n\nReading a file again"},
		{"a step that is part of an earlier one is kept, a repeated one is not",
			[][]byte{taskEvent("Checking files and git status", 4), taskEvent("Checking files", 4), taskEvent("Checking files", 4)},
			"Checking files and git status\n\nChecking files"},
		{"steps that share a heading keep their order",
			[][]byte{taskEvent("**Plan**\n\nI will read the file", 4), taskEvent("**Plan**\n\nReading a.txt now", 4)},
			"**Plan** I will read the file\n\n**Plan** Reading a.txt now"},
		{"model thoughts are resent from the start and may be reworded",
			[][]byte{answerEvent("", "Thinking A", 1), answerEvent("", "Thinking A and B", 1), answerEvent("", "Thinking C", 1)},
			"Thinking C"},
		{"model thoughts grow while task steps arrive",
			[][]byte{answerEvent("", "Thinking A", 1), taskEvent("Locating repo", 4), answerEvent("", "Thinking A and B", 1)},
			"Thinking A and B\n\nLocating repo"},
	}
	for _, tc := range cases {
		chunks, final := streamChunks(t, tc.events...)
		if final.Thoughts != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, final.Thoughts, tc.want)
		}
		shown := "" // 작업 도구처럼 늘어난 부분을 이어 붙이는 쪽도 같은 글이 되어야 한다
		for _, ch := range chunks {
			if ch.ThoughtsDelta != "" {
				shown += ch.ThoughtsDelta
			} else if ch.Thoughts != "" {
				shown = ch.Thoughts
			}
		}
		if shown != tc.want {
			t.Errorf("%s: pieces add up to %q, want %q", tc.name, shown, tc.want)
		}
	}
}

func TestStreamKeepsOnlyCardsOfTheLatestText(t *testing.T) {
	const url = "http://googleusercontent.com/action_card_content/"
	// 닫는 따옴표가 아직 안 온 인용은 카드처럼 보인다.
	_, final := streamChunks(t, answerEvent("Use `"+url+"1 as is", "", 1), answerEvent("Use `"+url+"1 as is`.", "", 2))
	if len(final.ActionCards) != 0 || final.Text != "Use `"+url+"1 as is`." {
		t.Fatalf("a quoted URL became a card: %+v %q", final.ActionCards, final.Text)
	}
	_, final = streamChunks(t, answerEvent("Done\n\n"+url+"42", "", 2), taskEvent("", 1))
	if len(final.ActionCards) != 1 || final.ActionCards[0].ID != "42" {
		t.Fatalf("a later event without text dropped the card: %+v", final.ActionCards)
	}
}

func TestStreamPreservesConfirmationCardMetadata(t *testing.T) {
	const cardURL = "http://googleusercontent.com/action_card_content/42"

	allowAction := proto.NewBuilder()
	allowAction.AppendString(4, "Allow")
	allowBtn := proto.NewBuilder()
	allowBtn.AppendString(1, "Allow")
	allowBtn.AppendMessage(2, allowAction.Bytes())
	confirm := proto.NewBuilder()
	confirm.AppendString(2, "Run delegate_task?")
	confirm.AppendMessage(7, allowBtn.Bytes())
	extMap := proto.NewBuilder()
	extMap.AppendMessage(154, confirm.Bytes())
	cardContent := proto.NewBuilder()
	cardContent.AppendString(1, cardURL)
	cardContent.AppendMessage(2, extMap.Bytes())
	richExt := proto.NewBuilder()
	richExt.AppendMessage(35, cardContent.Bytes())

	dt := proto.NewBuilder()
	dt.AppendString(1, "\n\n"+cardURL)
	mr := proto.NewBuilder()
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendMessage(13, richExt.Bytes())
	mr.AppendInt32(19, 1)
	enrichedEv := proto.NewBuilder()
	enrichedEv.AppendMessage(1, mr.Bytes())

	_, final := streamChunks(t, enrichedEv.Bytes(), answerEvent("\n\n"+cardURL, "", 2))
	if len(final.ActionCards) != 1 || final.ActionCards[0].Title != "Run delegate_task?" || final.ActionCards[0].AllowReply != "Allow" {
		t.Fatalf("subsequent bare chunk dropped #154 metadata: %+v", final.ActionCards)
	}
}

func TestStreamTellsWhenGeminiStopsWaiting(t *testing.T) {
	chunks, final := streamChunks(t, taskEvent("Asking", 2), answerEvent("Which one?", "", 1), taskEvent("Working again", 4))
	var states []string
	for _, ch := range chunks {
		b, _ := json.Marshal(ch)
		states = append(states, fmt.Sprint(strings.Contains(string(b), `"has_task_state":true`), ch.AwaitingInput))
	}
	if got := strings.Join(states, ","); got != "true true,false false,true false" || final.AwaitingInput {
		t.Fatalf("has state / awaiting per event: %s, at the end: %v", got, final.AwaitingInput)
	}
}
