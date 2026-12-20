package mcp

import (
	"os"
	"testing"
)

// 시험이 이 컴퓨터에서 돌고 있는 진짜 데몬과 사용자 설정을 건드리지 않게 한다.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "mcp-test")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		_ = os.Setenv(name, dir)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
