package cua

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// A11ySwitch는 PC 전체의 접근성 스위치(org.a11y.Status IsEnabled)다. 켜져 있으면 크롬 같은 앱이 페이지마다
// 이름 목록을 만들고 계속 고쳐 느려진다(실측: 바뀌는 페이지의 CPU 약 2배). 그래서 이 앱은 읽고 끄기만 하고,
// 켜는 길은 두지 않는다(scripts/perf-guard.sh GO-05). 이름은 스위치 없이 알려 주는 앱에서만 읽는다.
type A11ySwitch struct{}

var errNoA11y = errors.New("이 PC의 접근성 스위치를 읽거나 끌 수 없습니다")

const a11yWait = 3 * time.Second

// NamesReady는 이 PC에서 이름 찾기 도우미를 쓸 수 있는지다(python3 와 gi 의 Atspi). 한 번만 확인한다.
var NamesReady = sync.OnceValue(func() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return screenCommand(ctx, "python3", "-I", "-c", "import gi; gi.require_version('Atspi', '2.0'); from gi.repository import Atspi").Run() == nil
})

// Enabled는 지금 켜져 있는지다.
func (A11ySwitch) Enabled(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, a11yWait)
	defer cancel()
	out, err := screenCommand(ctx, "busctl", "--user", "get-property", "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled").Output()
	if err != nil {
		return false, errNoA11y
	}
	return parseBusBool(string(out))
}

// TurnOff는 스위치를 끈다. v0.8.0 의 계획 모드가 켜 둔 것을 치울 때만 쓴다.
func (A11ySwitch) TurnOff(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, a11yWait)
	defer cancel()
	if err := screenCommand(ctx, "busctl", "--user", "set-property", "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled", "b", "false").Run(); err != nil {
		return errNoA11y
	}
	return nil
}

func parseBusBool(out string) (bool, error) {
	switch strings.TrimSpace(out) {
	case "b true":
		return true, nil
	case "b false":
		return false, nil
	}
	return false, errNoA11y
}
