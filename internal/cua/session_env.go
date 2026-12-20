package cua

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// sessionEnvKeys는 화면 도구(hyprctl·grim·wtype·xdotool 등)가 현재 그래픽 세션을 찾는 데 쓰는 변수다.
var sessionEnvKeys = []string{
	"WAYLAND_DISPLAY",
	"DISPLAY",
	"XAUTHORITY",
	"HYPRLAND_INSTANCE_SIGNATURE",
	"XDG_CURRENT_DESKTOP",
	"XDG_SESSION_TYPE",
}

const sessionEnvTTL = 5 * time.Second

var sessionEnvCache struct {
	mu     sync.Mutex
	values map[string]string
	at     time.Time
}

// sessionEnviron은 데몬 환경에 현재 그래픽 세션 변수를 덮어쓴 자식 프로세스용 환경을 반환한다.
// 데몬은 부팅 때 컴포지터보다 먼저 시작되거나 컴포지터 재시작을 넘겨 살아남으므로,
// 자기 환경에는 이 변수들이 없거나 낡아 있다. 그래서 컴포지터가 값을 올려 두는
// systemd 사용자 관리자에서 실행 시점마다 읽는다.
func sessionEnviron() []string {
	env := os.Environ()
	for key, value := range currentSessionEnv() {
		// exec.Cmd는 중복 키에서 마지막 값을 쓴다.
		env = append(env, key+"="+value)
	}
	return env
}

func currentSessionEnv() map[string]string {
	sessionEnvCache.mu.Lock()
	defer sessionEnvCache.mu.Unlock()
	if !sessionEnvCache.at.IsZero() && time.Since(sessionEnvCache.at) < sessionEnvTTL {
		return sessionEnvCache.values
	}
	// 캐시를 공유하는 조회이므로 호출자의 ctx 취소와 분리한다.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show-environment").Output()
	if err != nil {
		// systemd 사용자 세션이 없는 환경에서는 데몬 환경을 그대로 쓴다.
		out = nil
	}
	sessionEnvCache.values = parseSessionEnv(string(out))
	sessionEnvCache.at = time.Now()
	return sessionEnvCache.values
}

func parseSessionEnv(output string) map[string]string {
	values := make(map[string]string, len(sessionEnvKeys))
	for line := range strings.Lines(output) {
		key, value, ok := strings.Cut(strings.TrimRight(line, "\n"), "=")
		// $'...'는 systemctl이 특수문자를 이스케이프한 값이다. 세션 변수에는 나오지 않으므로 건너뛴다.
		if !ok || value == "" || strings.HasPrefix(value, "$'") {
			continue
		}
		for _, want := range sessionEnvKeys {
			if key == want {
				values[key] = value
				break
			}
		}
	}
	return values
}

// SessionCommand는 현재 그래픽 세션에 창을 띄우는 외부 명령을 만든다.
func SessionCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return screenCommand(ctx, name, args...)
}

// screenCommand는 현재 그래픽 세션에 붙는 외부 명령을 만든다.
func screenCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = sessionEnviron()
	return cmd
}
