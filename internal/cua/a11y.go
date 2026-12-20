package cua

import (
	"context"
	"errors"
	"strings"
	"time"
)

// A11ySwitch는 PC 전체의 접근성 스위치(org.a11y.Status IsEnabled)다. 켜야 Qt·크롬 같은 앱이
// 단추 이름을 알려 준다(GTK4 는 꺼져 있어도 알린다). 바꾼 값은 데스크톱 설정에 남는다.
type A11ySwitch struct{}

var errNoA11y = errors.New("이 PC에서는 접근성 기능을 켜고 끌 수 없습니다")

const a11yWait = 3 * time.Second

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

// SetEnabled는 켜거나 끈다.
func (A11ySwitch) SetEnabled(ctx context.Context, on bool) error {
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
