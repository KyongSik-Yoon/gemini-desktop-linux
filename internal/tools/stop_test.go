package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
)

func TestStopConversationEndsRunningCommandAndRefusesLaterCalls(t *testing.T) {
	dir := t.TempDir()
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{dir}}, nil, nil, nil)
	defer ex.Close()

	run := func(conv, command string) CallResponse {
		return ex.ExecuteCall(context.Background(), CallRequest{
			ID: "call_1", Name: "run_command", SessionID: conv, Args: map[string]any{"command": command},
		}, false)
	}
	start := func(conv string) (pid int, done chan CallResponse) {
		t.Helper()
		pidFile := filepath.Join(dir, conv)
		done = make(chan CallResponse, 1)
		go func() {
			done <- run(conv, fmt.Sprintf("echo $$ > %s.tmp && mv %s.tmp %s; sleep 30", pidFile, pidFile, pidFile))
		}()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if raw, err := os.ReadFile(pidFile); err == nil {
				pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
				return pid, done
			}
		}
		t.Fatalf("%s 의 명령이 시작되지 않았습니다", conv)
		return 0, nil
	}
	refused := func(res CallResponse) bool {
		msg, _ := res.Response["error"].(string)
		return res.ID == "call_1" && res.Name == "run_command" && strings.HasPrefix(msg, "USER_STOPPED")
	}

	pid, stopped := start("c_stop")
	_, other := start("c_other")
	ex.StopConversation("c_stop")
	select {
	case res := <-stopped:
		if !refused(res) {
			t.Fatalf("끊긴 명령의 답이 사용자가 멈췄다는 말이어야 합니다: %v", res.Response)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("돌고 있던 명령이 끝나지 않았습니다")
	}
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("멈춘 뒤에도 명령이 살아 있습니다")
		}
	}

	late := filepath.Join(dir, "late")
	if res := run("c_stop", "touch "+late); !refused(res) {
		t.Fatalf("멈춘 대화의 새 호출을 거절해야 합니다: %v", res.Response)
	}
	if _, err := os.Stat(late); err == nil {
		t.Fatal("거절한 명령이 실행됐습니다")
	}
	select {
	case res := <-other:
		t.Fatalf("다른 대화의 명령까지 끝났습니다: %v", res.Response)
	default:
	}
	if res := run("c_other", "true"); refused(res) {
		t.Fatal("다른 대화의 호출까지 거절했습니다")
	}

	// 거절할 때마다 시간을 다시 세므로, Gemini가 계속 시도하는 동안에는 풀리지 않는다.
	ex.stops.held["c_stop"] = time.Now().Add(time.Minute)
	if res := run("c_stop", "true"); !refused(res) || time.Until(ex.stops.held["c_stop"]) < stopHold/2 {
		t.Fatal("거절한 뒤에 시간을 다시 세지 않았습니다")
	}
	ex.stops.held["c_stop"] = time.Now().Add(-time.Second)
	if res := run("c_stop", "true"); refused(res) {
		t.Fatal("시간이 지난 뒤에는 다시 받아야 합니다")
	}
	ex.StopConversation("c_new")
	if _, stale := ex.stops.held["c_stop"]; stale {
		t.Fatal("시간이 지난 대화를 지우지 않았습니다")
	}
	ex.ResumeConversation("c_new")
	if res := run("c_new", "true"); refused(res) {
		t.Fatal("다시 받기로 한 대화의 호출을 거절했습니다")
	}

	ex.StopConversation("c_other")
	<-other
	if n := len(ex.stops.running); n != 0 {
		t.Fatalf("끝난 실행이 %d개 남았습니다", n)
	}
}
