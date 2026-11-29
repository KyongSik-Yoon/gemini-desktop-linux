package mcp

import (
	"context"
	"net"
	"net/http"
	"time"
)

// newDaemonUnixHTTPClient는 로컬 데몬 Unix 소켓 SSE 구독용 공용 HTTP 클라이언트를 생성한다.
func newDaemonUnixHTTPClient(sockPath string) *http.Client {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	transport := &http.Transport{
		DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(dctx, "unix", sockPath)
		},
		ResponseHeaderTimeout: 3 * time.Second,
	}
	return &http.Client{Transport: transport}
}
