package live

import (
	"crypto/tls"
	"net/http"
	"time"
)

// httpClient는 웹소켓 연결과 키 확인에 함께 쓴다. 웹소켓 업그레이드는 HTTP/1.1 에서만 된다.
var httpClient = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}},
	TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 15 * time.Second,
	IdleConnTimeout:       90 * time.Second,
}}
