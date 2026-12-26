package robin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

func encodeCommand(command string, waitMs int) []byte {
	return encodeToolCall("run_command", "call", map[string]any{"CommandLine": command, "WaitMsBeforeAsync": waitMs})
}

// encodeCallFrame은 여러 호출을 한 프레임에 담는다.
func encodeCallFrame(calls ...[]byte) []byte {
	args := proto.NewBuilder()
	for _, c := range calls {
		outer, _ := proto.ParseFields(c)
		inner, _ := proto.ParseFields(outer[0].Bytes)
		args.AppendMessage(1, inner[0].Bytes)
	}
	resp := proto.NewBuilder()
	resp.AppendMessage(2, args.Bytes())
	return resp.Bytes()
}

// readAnswer는 클라이언트가 보낸 도구 결과 한 프레임의 답을 읽는다.
func readAnswer(r io.Reader) (map[string]any, error) {
	data, err := ReadGRPCFrame(r)
	for _, num := range []uint32{2, 1, 3} {
		fields, _ := proto.ParseFields(data)
		i := slices.IndexFunc(fields, func(f proto.Field) bool { return f.Num == num && f.WireType == proto.WireBytes })
		if i < 0 {
			return nil, err
		}
		data = fields[i].Bytes
	}
	return proto.DecodeStruct(data), err
}

func waitFile(t *testing.T, path string) string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if raw, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(raw), "\n") {
			return strings.TrimSpace(string(raw))
		}
	}
	t.Errorf("%s 가 생기지 않음", filepath.Base(path))
	return ""
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// hookLog는 훅이 불린 순서를 적는다.
type hookLog struct {
	mu  sync.Mutex
	log []string
}

func (h *hookLog) note(s string) {
	h.mu.Lock()
	h.log = append(h.log, s)
	h.mu.Unlock()
}

func (h *hookLog) count(s string) (n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, l := range h.log {
		if l == s {
			n++
		}
	}
	return n
}

func (h *hookLog) hooks() SessionHooks {
	return SessionHooks{
		OnToolCallStart:  func() { h.note("start") },
		OnToolCallEnd:    func() { h.note("end") },
		OnIdle:           func(idle bool) { h.note(fmt.Sprintf("idle=%v", idle)) },
		OnTurnEndedEarly: func() { h.note("early") },
		OnToolEvent:      func(ev ToolExecEvent) { h.note(ev.Phase) },
	}
}

// 휴대폰이나 웹에서 멈추면 턴이 끝났다는 신호만 온다. 도구가 도는 중에도 바로 읽고 끊어야 한다.
func TestTurnEndStopsRunningToolRightAway(t *testing.T) {
	dir := t.TempDir()
	pidFile := func(name string) string { return filepath.Join(dir, name) }
	for _, tc := range []struct {
		name string
		// start는 도구를 부르고, 돌기 시작할 때까지 기다린다.
		start func(t *testing.T, r *http.Request, send func([]byte))
		gone  []string // 끝나 있어야 할 프로세스 번호가 적힌 파일
	}{
		{"앞에서 도는 명령과 자식", func(t *testing.T, _ *http.Request, send func([]byte)) {
			send(encodeCommand(fmt.Sprintf("sleep 300 & echo $! > %s; echo $$ > %s; wait", pidFile("child"), pidFile("shell")), 300000))
			waitFile(t, pidFile("shell"))
		}, []string{"child", "shell"}},
		{"command_status 대기", func(t *testing.T, r *http.Request, send func([]byte)) {
			send(encodeCommand("sleep 300", 20))
			res, err := readAnswer(r.Body)
			if err != nil || res["command_id"] == nil {
				t.Errorf("명령이 뒤로 넘어가지 않음: %v %v", res, err)
			}
			send(encodeToolCall("command_status", "call", map[string]any{"CommandId": res["command_id"], "WaitDurationSeconds": 60}))
			time.Sleep(100 * time.Millisecond)
		}, nil},
		{"파이썬", func(t *testing.T, _ *http.Request, send func([]byte)) {
			send(encodeToolCall("run_python", "call", map[string]any{
				"code": fmt.Sprintf("import os,time\nopen(%q,'w').write(f'{os.getpid()}\\n')\ntime.sleep(300)", pidFile("python")),
			}))
			waitFile(t, pidFile("python"))
		}, []string{"python"}},
		{"화면 조종", func(t *testing.T, _ *http.Request, send func([]byte)) {
			send(encodeToolCall("client:execute_mcp", "", map[string]any{
				"ServerName": "computer", "ToolName": "computer_actions",
				"Arguments": map[string]any{"actions": []any{
					map[string]any{"action": "wait", "seconds": 30.0}, map[string]any{"action": "wait", "seconds": 30.0},
				}},
			}))
			waitFile(t, pidFile("screen"))
		}, []string{"screen"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 화면 조종이 사용자의 화면에 닿지 않도록 화면을 찾을 길을 모두 막고, 스크립트 대신 기다리기만 한다.
			if tc.name == "화면 조종" {
				sh, err := exec.LookPath("sh")
				if err != nil {
					t.Skip("sh 없음")
				}
				sleep, _ := exec.LookPath("sleep")
				bin := t.TempDir()
				script := fmt.Sprintf("#!%s\necho $$ > %s\nexec %s 300\n", sh, pidFile("screen"), sleep)
				if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", bin)
				for _, k := range []string{"WAYLAND_DISPLAY", "DISPLAY", "HYPRLAND_INSTANCE_SIGNATURE", "DBUS_SESSION_BUS_ADDRESS"} {
					t.Setenv(k, "")
				}
			}
			var stoppedAt atomic.Int64
			var leftover atomic.Bool
			cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
				tc.start(t, r, send)
				stoppedAt.Store(time.Now().UnixNano())
				send(encodeSessionComplete("c_parent"))
				if _, err := ReadGRPCFrame(r.Body); err == nil {
					leftover.Store(true)
				}
			})
			cli.cfg.SetComputerUse(config.ComputerUseConfig{Enabled: true, AllowAllApps: true})

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var h hookLog
			res := cli.runSingleRemoteToolStream(ctx, "c_parent", "", h.hooks())
			if took := time.Since(time.Unix(0, stoppedAt.Load())); took > 3*time.Second {
				t.Fatalf("멈춘 뒤 %v 만에 끝남", took)
			}
			if res.outcome != streamRenewAcrossTurns || res.err != nil || !res.gracefulEOF {
				t.Fatalf("스트림이 정상으로 끝나야 함: %+v", res)
			}
			if leftover.Load() {
				t.Error("끝난 턴에 답을 보냄")
			}
			if h.count("early") != 1 || h.count("turn_completed") != 1 {
				t.Errorf("턴 끝은 한 번씩만 알려야 함: %v", h.log)
			}
			for _, f := range tc.gone {
				pid, _ := strconv.Atoi(waitFile(t, pidFile(f)))
				for deadline := time.Now().Add(3 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("%s(pid %d)가 아직 돎", f, pid)
					}
				}
			}
		})
	}
}

func TestCallsFromSeparateFramesRunOneByOneInOrder(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	step := func(n int) []byte {
		return encodeCommand(fmt.Sprintf("echo s%d >> %s; sleep 0.05; echo e%d >> %s; echo %d", n, log, n, log, n), 60000)
	}
	var got []string
	cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
		for n := range 4 {
			send(step(n))
		}
		send(encodeDelegateCall("helper"))
		for range 4 {
			res, err := readAnswer(r.Body)
			if err != nil {
				t.Errorf("답을 읽지 못함: %v", err)
				return
			}
			got = append(got, strings.TrimSpace(fmt.Sprint(res["stdout"])))
		}
		if _, err := readAnswer(r.Body); err != nil {
			t.Errorf("도우미의 답을 읽지 못함: %v", err)
		}
		send(encodeSessionComplete("c_parent"))
	})
	cli.executor.SetLocalAgentRunner(func(context.Context, tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
		f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0o600) // 앞의 명령이 끝난 뒤에 시작해야 한다
		if err == nil {
			_, _ = f.WriteString("helper\n")
			_ = f.Close()
		}
		return tools.LocalAgentResult{Text: "ok"}, nil
	})
	var h hookLog
	if res := cli.runSingleRemoteToolStream(t.Context(), "c_parent", "", h.hooks()); res.outcome != streamRenewAcrossTurns || res.err != nil {
		t.Fatalf("스트림이 정상으로 끝나야 함: %+v", res)
	}
	raw, _ := os.ReadFile(log)
	if want := "s0 e0 s1 e1 s2 e2 s3 e3 helper"; strings.Join(strings.Fields(string(raw)), " ") != want {
		t.Errorf("명령이 겹치거나 순서가 바뀜: %q", raw)
	}
	if !slices.Equal(got, []string{"0", "1", "2", "3"}) {
		t.Errorf("답의 순서가 바뀜: %v", got)
	}
	if h.count("early") != 0 || h.count("start") != 5 || h.count("turn_completed") != 1 {
		t.Errorf("훅이 어긋남: %v", h.log)
	}
	// 켜짐은 실행보다 먼저, 꺼짐은 마지막 답 뒤에, 턴 끝은 그 뒤에 알린다.
	if h.log[1] != "idle=false" || h.log[2] != "start" || !slices.Equal(h.log[len(h.log)-2:], []string{"end", "turn_completed"}) {
		t.Errorf("훅의 순서가 바뀜: %v", h.log)
	}
}

func TestQueuedCallsNeverStartAfterTurnEnds(t *testing.T) {
	dir := t.TempDir()
	path := func(n string) string { return filepath.Join(dir, n) }
	cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
		write := func(n string) []byte {
			return encodeToolCall("write_to_file", "call", map[string]any{"TargetFile": path(n), "CodeContent": "x"})
		}
		send(encodeCallFrame(encodeCommand("echo go > "+path("started")+"; sleep 300", 300000), write("same-frame")))
		send(write("next-frame"))
		send(encodeDelegateCall("helper"))
		waitFile(t, path("started"))
		send(encodeSessionComplete("c_parent"))
		_, _ = io.Copy(io.Discard, r.Body)
	})
	cli.cfg.ConnectedFolders = []string{dir}
	cli.executor.SetLocalAgentRunner(func(context.Context, tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
		t.Error("멈춘 뒤에 도우미를 시작함")
		return tools.LocalAgentResult{}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var h hookLog
	res := cli.runSingleRemoteToolStream(ctx, "c_parent", "", h.hooks())
	if res.outcome != streamRenewAcrossTurns || res.err != nil || ctx.Err() != nil {
		t.Fatalf("스트림이 정상으로 끝나야 함: %+v", res)
	}
	if exists(path("same-frame")) || exists(path("next-frame")) {
		t.Error("멈춘 뒤에 줄 서 있던 호출을 실행함")
	}
	if h.count("started") != 1 || h.count("early") != 1 || h.count("end") != 1 {
		t.Errorf("훅이 어긋남: %v", h.log)
	}
}

// 스트림이 잠깐 끊긴 것은 사용자가 멈춘 것이 아니다. 도는 명령은 끝까지 두고, 그 뒤에 다시 연다.
func TestDisconnectLetsRunningCommandFinishBeforeReopening(t *testing.T) {
	for _, abrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("abrupt=%v", abrupt), func(t *testing.T) {
			dir := t.TempDir()
			path := func(n string) string { return filepath.Join(dir, n) }
			var streams atomic.Int32
			var finishedFirst atomic.Bool
			cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
				if streams.Add(1) > 1 {
					finishedFirst.Store(exists(path("done")))
					send(encodeConnectAck(false, ""))
					return
				}
				send(encodeCommand(fmt.Sprintf("echo go > %s; sleep 0.5; echo ok > %s", path("started"), path("done")), 60000))
				waitFile(t, path("started"))
				if abrupt {
					panic(http.ErrAbortHandler)
				}
			})
			cli.gracefulReconnectDelay = 5 * time.Millisecond
			cli.forcedReconnectDelay = 5 * time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var h hookLog
			if err := cli.ExecuteRemoteToolsSessionWithHooks(ctx, "c_parent", "", h.hooks()); err != nil {
				t.Fatal(err)
			}
			if streams.Load() != 2 || !finishedFirst.Load() {
				t.Fatalf("명령이 끝난 뒤에 한 번 다시 열어야 함: streams=%d finished=%v", streams.Load(), finishedFirst.Load())
			}
			if h.count("early") != 0 || h.count("finished") != 1 || h.count("end") != 1 {
				t.Errorf("훅이 어긋남: %v", h.log)
			}
		})
	}
}

// 보내는 쪽만 막히면 읽는 쪽은 그대로 기다린다. 답을 못 보냈으면 스스로 끊고 다시 열어야 한다.
func TestReplyFailureReopensStream(t *testing.T) {
	var streams atomic.Int32
	dir := t.TempDir()
	cli := serveToolStream(t, nil)
	cli.executor.SetLocalAgentRunner(func(ctx context.Context, _ tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
		<-ctx.Done() // 스트림이 끝나야 놓인다
		return tools.LocalAgentResult{}, ctx.Err()
	})
	cli.h2Client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if _, err := ReadGRPCFrame(req.Body); err != nil {
			return nil, err
		}
		pr, pw := io.Pipe()
		n := streams.Add(1)
		go func() {
			if n > 1 {
				_, _ = pw.Write(FrameGRPC(encodeConnectAck(false, "")))
				return
			}
			_ = req.Body.Close()
			for _, f := range [][]byte{
				encodeConnectAck(true, "c_parent"), encodeToolCall("list_mcp", "", nil),
				encodeCommand("echo go > "+filepath.Join(dir, "late"), 60000), encodeDelegateCall("helper"),
			} {
				if _, err := pw.Write(FrameGRPC(f)); err != nil {
					return // 이미 끊고 나갔다
				}
			}
		}()
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Trailer: http.Header{}, Body: pr}, nil
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := cli.ExecuteRemoteToolsSession(ctx, "c_parent", ""); err != nil || ctx.Err() != nil {
		t.Fatalf("답을 못 보낸 스트림에 매달림: %v %v", err, ctx.Err())
	}
	if streams.Load() != 2 {
		t.Fatalf("스트림을 다시 열어야 함: %d번 엶", streams.Load())
	}
	if exists(filepath.Join(dir, "late")) {
		t.Error("답할 수 없는 스트림의 다음 호출을 실행함")
	}
}

func TestRolloverWaitsForRunningTool(t *testing.T) {
	var closedEarly atomic.Bool
	cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
		send(encodeCommand("sleep 0.3; echo ok", 60000))
		if res, err := readAnswer(r.Body); err != nil || strings.TrimSpace(fmt.Sprint(res["stdout"])) != "ok" {
			t.Errorf("롤오버를 넘긴 명령의 답이 오지 않음: %v %v", res, err)
		}
		closed := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, r.Body)
			close(closed)
		}()
		select {
		case <-closed:
			closedEarly.Store(true)
		case <-time.After(150 * time.Millisecond): // 유예 시간 안이다
		}
		send(encodeSessionComplete("c_parent"))
		<-closed
	})
	cli.rolloverInterval = 80 * time.Millisecond
	cli.activeTurnRolloverGrace = 5 * time.Second
	var h hookLog
	res := cli.runSingleRemoteToolStream(t.Context(), "c_parent", "", h.hooks())
	if res.outcome != streamRenewAcrossTurns || !res.gracefulEOF || closedEarly.Load() {
		t.Fatalf("턴이 끝날 때까지 스트림을 닫으면 안 됨: %+v closedEarly=%v", res, closedEarly.Load())
	}
	if h.count("early") != 0 || h.count("turn_completed") != 1 {
		t.Errorf("훅이 어긋남: %v", h.log)
	}
}

// 답을 다 못 보낸 채 서버가 읽기를 멈추고 턴을 끝내도 매달리지 않아야 한다.
func TestTurnEndUnblocksReplyBeingSent(t *testing.T) {
	cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
		send(encodeDelegateCall("big"))
		time.Sleep(200 * time.Millisecond) // 답이 흐름 제어에 막힐 틈을 준다
		send(encodeSessionComplete("c_parent"))
		<-r.Context().Done()
	})
	cli.gracefulCloseTimeout = 100 * time.Millisecond
	cli.executor.SetLocalAgentRunner(func(context.Context, tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
		return tools.LocalAgentResult{Text: strings.Repeat("x", 8<<20)}, nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if res := cli.runSingleRemoteToolStream(ctx, "c_parent", "", SessionHooks{}); res.outcome != streamRenewAcrossTurns || ctx.Err() != nil {
		t.Fatalf("막힌 답에 매달림: %+v", res)
	}
}

func TestTurnEndRacesWithQueuedCalls(t *testing.T) {
	for i := range 40 {
		cli := serveToolStream(t, func(r *http.Request, send func([]byte)) {
			for range 3 {
				send(encodeToolCall("list_mcp", "", nil))
			}
			send(encodeDelegateCall("helper"))
			time.Sleep(time.Duration(i*50) * time.Microsecond)
			send(encodeSessionComplete("c_parent"))
			_, _ = io.Copy(io.Discard, r.Body)
		})
		cli.executor.SetLocalAgentRunner(func(context.Context, tools.LocalAgentRequest) (tools.LocalAgentResult, error) {
			return tools.LocalAgentResult{}, errors.New("no")
		})
		var h hookLog
		res := cli.runSingleRemoteToolStream(t.Context(), "c_parent", "", h.hooks())
		if res.outcome != streamRenewAcrossTurns || res.err != nil {
			t.Fatalf("스트림이 정상으로 끝나야 함: %+v", res)
		}
		if h.count("started") != h.count("finished")+h.count("error") || h.count("turn_completed") != 1 || h.count("early") > 1 || h.log[len(h.log)-1] != "turn_completed" {
			t.Fatalf("%d번째: 훅이 어긋남: %v", i, h.log)
		}
	}
}
