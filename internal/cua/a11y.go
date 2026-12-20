package cua

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// A11ySwitch는 PC 전체의 접근성 스위치(org.a11y.Status IsEnabled)다. 켜야 Qt·크롬 같은 앱이
// 단추 이름을 알려 준다(GTK4 는 꺼져 있어도 알린다). 바꾼 값은 데스크톱 설정에 남는다.
type A11ySwitch struct{}

var errNoA11y = errors.New("이 PC에서는 접근성 기능을 켜고 끌 수 없습니다")

const a11yWait = 3 * time.Second

// NamesReady는 이 PC에서 이름 찾기 도우미를 쓸 수 있는지다(python3 와 gi 의 Atspi). 한 번만 확인한다.
var NamesReady = sync.OnceValue(func() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return screenCommand(ctx, "python3", "-I", "-c", "import gi; gi.require_version('Atspi', '2.0'); from gi.repository import Atspi").Run() == nil
})

// Enabled는 지금 켜져 있는지다. 이름을 읽을 도우미가 없으면 켜도 쓸모가 없으므로 쓸 수 없다고 한다.
func (A11ySwitch) Enabled(ctx context.Context) (bool, error) {
	if !NamesReady() {
		return false, errNoA11y
	}
	ctx, cancel := context.WithTimeout(ctx, a11yWait)
	defer cancel()
	out, err := screenCommand(ctx, "busctl", "--user", "get-property", "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled").Output()
	if err != nil {
		return false, errNoA11y
	}
	return parseBusBool(string(out))
}

// SetEnabled는 켜거나 끈다.
func (A11ySwitch) SetEnabled(ctx context.Context, on bool) error {
	if on && !NamesReady() {
		return errNoA11y
	}
	ctx, cancel := context.WithTimeout(ctx, a11yWait)
	defer cancel()
	val := "false"
	if on {
		val = "true"
	}
	if err := screenCommand(ctx, "busctl", "--user", "set-property", "org.a11y.Bus", "/org/a11y/bus", "org.a11y.Status", "IsEnabled", "b", val).Run(); err != nil {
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
