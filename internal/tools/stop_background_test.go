package tools

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
)

func newStopTestExecutor(t *testing.T) *Executor {
	t.Helper()
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{t.TempDir()}}, nil, nil, nil)
	t.Cleanup(ex.Close)
	return ex
}

func callTool(ex *Executor, conv, name string, args map[string]any) map[string]any {
	return ex.ExecuteCall(context.Background(), CallRequest{Name: name, SessionID: conv, Args: args}, false).Response
}

// startBackground는 SIGTERM을 무시하고 자식까지 띄우는 명령을 뒤로 넘기고, 명령 번호와 프로세스 그룹을 돌려준다.
func startBackground(t *testing.T, ex *Executor, conv string) (id string, pgid int) {
	t.Helper()
	res := callTool(ex, conv, "run_command", map[string]any{
		"command":           "trap '' TERM; sleep 300 & echo $$; wait; sleep 300",
		"WaitMsBeforeAsync": 150,
	})
	id, _ = res["command_id"].(string)
	if res["status"] != "running" || id == "" {
		t.Fatalf("명령이 뒤로 넘어가지 않았습니다: %v", res)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		out, _ := callTool(ex, conv, "command_status", map[string]any{"command_id": id, "wait_seconds": 0})["stdout"].(string)
		if pgid, _ = strconv.Atoi(strings.TrimSpace(out)); pgid > 0 {
			return id, pgid
		}
	}
	t.Fatal("명령이 시작되지 않았습니다")
	return "", 0
}

func groupAlive(pgid int) bool { return !errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) }

func waitGroupGone(t *testing.T, what string, pgid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); groupAlive(pgid); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: 멈춘 뒤에도 프로세스 그룹이 살아 있습니다", what)
		}
	}
}

func TestStopConversationKillsBackgroundedCommands(t *testing.T) {
	ex := newStopTestExecutor(t)
	first, firstGroup := startBackground(t, ex, "c_stop")
	_, secondGroup := startBackground(t, ex, "c_stop")
	_, otherGroup := startBackground(t, ex, "c_other")

	ex.StopConversation("c_stop")
	waitGroupGone(t, "첫 명령", firstGroup)
	waitGroupGone(t, "둘째 명령", secondGroup)
	if !groupAlive(otherGroup) {
		t.Fatal("다른 대화의 명령까지 끝났습니다")
	}

	ex.ResumeConversation("c_stop")
	if res := callTool(ex, "c_stop", "command_status", map[string]any{"command_id": first}); res["status"] != "completed" || res["exit_code"] == 0 {
		t.Fatalf("멈춘 명령은 실패로 끝난 것으로 보여야 합니다: %v", res)
	}
	if res := callTool(ex, "c_stop", "run_command", map[string]any{"command": "echo again"}); res["stdout"] != "again\n" {
		t.Fatalf("다시 받기로 한 뒤의 새 명령이 돌지 않았습니다: %v", res)
	}
	_, laterGroup := startBackground(t, ex, "c_stop")
	ex.StopConversation("c_stop")
	waitGroupGone(t, "다시 받은 뒤의 명령", laterGroup)
}

func TestStopConversationKeepsCommandsOfFinishedTurns(t *testing.T) {
	ex := newStopTestExecutor(t)
	server, serverGroup := startBackground(t, ex, "c_1")
	ex.FinishTurn("c_1")
	_, stoppedGroup := startBackground(t, ex, "c_1")
	ex.FinishTurn("c_2") // 다른 대화의 턴이 끝난 것은 상관없다

	ex.StopConversation("c_1")
	waitGroupGone(t, "멈춘 턴의 명령", stoppedGroup)
	if !groupAlive(serverGroup) {
		t.Fatal("정상으로 끝난 턴이 켜 둔 명령까지 끝났습니다")
	}
	ex.ResumeConversation("c_1")
	if res := callTool(ex, "c_1", "command_status", map[string]any{"command_id": server, "wait_seconds": 0}); res["status"] != "running" {
		t.Fatalf("살려 둔 명령은 계속 돌아야 합니다: %v", res)
	}
}

// 호출이 뒤로 넘어가는 순간과 중지가 어느 순서로 겹쳐도 살아남는 명령이 없어야 한다.
func TestStopConversationRacesWithBackgrounding(t *testing.T) {
	ex := newStopTestExecutor(t)
	var wg sync.WaitGroup
	for i := range 8 {
		conv := "c_" + strconv.Itoa(i)
		wg.Go(func() {
			for range 10 {
				called := make(chan struct{})
				go func() {
					defer close(called)
					callTool(ex, conv, "run_command", map[string]any{"command": "sleep 300 & wait", "timeout_ms": 1 + rand.IntN(6)})
				}()
				time.Sleep(time.Duration(rand.IntN(8000)) * time.Microsecond)
				ex.StopConversation(conv)
				<-called
				ex.ResumeConversation(conv)
			}
		})
	}
	wg.Wait()
	assertNoCommandsRunning(t, ex)
}

// 중지가 명령을 목록에 올리기 직전에 오면 중지는 그 명령을 못 본다. 그때 시간도 다 됐으면 호출이 스스로 끝내야 한다.
func TestCancelledRunCommandIsNeverBackgrounded(t *testing.T) {
	ex := newStopTestExecutor(t)
	if res, err := ex.toolRunCommand(timerWinsContext{context.Background()}, "c_1", "", map[string]any{"command": "sleep 300", "timeout_ms": 1}); err == nil {
		t.Errorf("끊긴 호출이 뒤로 넘어갔습니다: %v", res["status"])
	}
	assertNoCommandsRunning(t, ex)
}

// timerWinsContext는 끊겼지만 select가 타이머 쪽을 고른 때를 흉내 낸다.
type timerWinsContext struct{ context.Context }

func (timerWinsContext) Err() error { return context.Canceled }

func assertNoCommandsRunning(t *testing.T, ex *Executor) {
	t.Helper()
	n := 0
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		ex.procMu.Lock()
		n = ex.runningProcsLocked()
		ex.procMu.Unlock()
		if n == 0 {
			return
		}
	}
	t.Fatalf("명령 %d개가 살아남았습니다", n)
}
