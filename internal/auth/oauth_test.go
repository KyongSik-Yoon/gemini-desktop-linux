package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestExtractCredentialsFromApp(t *testing.T) {
	tmpDir := t.TempDir()
	macOSDir := filepath.Join(tmpDir, "Gemini.app", "Contents", "MacOS")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(macOSDir, "Gemini")

	wantID := "123456789012-abcdefghijklmnopqrstuvwx12345678.apps.googleusercontent.com"
	wantSecret := "GOCSPX-TestSecretValue1234567890ABC"
	xorKey := byte(0x5a)
	maskedSecret := make([]byte, len(wantSecret))
	for i := 0; i < len(wantSecret); i++ {
		maskedSecret[i] = wantSecret[i] ^ xorKey
	}

	var payload []byte
	payload = append(payload, make([]byte, 128)...)
	payload = append(payload, []byte(wantID)...)
	payload = append(payload, make([]byte, 64)...)
	payload = append(payload, maskedSecret...)
	payload = append(payload, make([]byte, 128)...)

	if err := os.WriteFile(binPath, payload, 0o755); err != nil {
		t.Fatal(err)
	}

	gotID, gotSecret, err := ExtractCredentialsFromApp(filepath.Join(tmpDir, "Gemini.app"))
	if err != nil {
		t.Fatalf("ExtractCredentialsFromApp 실패: %v", err)
	}
	if gotID != wantID {
		t.Fatalf("ClientID 불일치: got=%q, want=%q", gotID, wantID)
	}
	if gotSecret != wantSecret {
		t.Fatalf("ClientSecret 불일치: got=%q, want=%q", gotSecret, wantSecret)
	}
}

func TestRefreshSingleflightFirstCallerCancelIsolation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	started := make(chan struct{})
	release := make(chan struct{})
	var httpCalls atomic.Int32

	m := &Manager{
		clientID:     "test-client-id",
		clientSecret: "test-client-secret",
		token: &TokenData{
			RefreshToken: "1//refresh-test",
			Expiry:       time.Now().Add(-time.Hour),
		},
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				httpCalls.Add(1)
				close(started)
				<-release
				if req.Context().Err() != nil {
					return nil, req.Context().Err()
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"ya29.fresh-token","expires_in":3600,"token_type":"Bearer"}`)),
				}, nil
			}),
		},
	}

	ctx1, cancel1 := context.WithCancel(context.Background())
	errCh1 := make(chan error, 1)
	go func() {
		_, err := m.AccessToken(ctx1)
		errCh1 <- err
	}()

	<-started

	tokCh2 := make(chan string, 1)
	errCh2 := make(chan error, 1)
	go func() {
		tok, err := m.AccessToken(context.Background())
		tokCh2 <- tok
		errCh2 <- err
	}()

	// 첫 호출자가 취소해도 즉시 ctx.Err()로 반환되고, 백그라운드 갱신과 두 번째 대기자는 정상 완료되어야 한다.
	time.Sleep(15 * time.Millisecond)
	cancel1()

	select {
	case err := <-errCh1:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("첫 호출자는 context.Canceled를 반환해야 함: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("첫 호출자가 ctx 취소 후 즉시 반환되지 않았습니다")
	}

	close(release)
	if err := <-errCh2; err != nil {
		t.Fatalf("두 번째 대기자는 정상 갱신되어야 함: %v", err)
	}
	if tok := <-tokCh2; tok != "ya29.fresh-token" {
		t.Fatalf("두 번째 대기자 토큰 불일치: %q", tok)
	}
	if got := httpCalls.Load(); got != 1 {
		t.Fatalf("singleflight HTTP 호출 횟수가 1회여야 함: %d", got)
	}
}

func TestDoRefreshAndExchangeRejectEmptyAccessToken(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GEMINI_REMOTE_CLIENT_ID", "test-client-id")
	t.Setenv("GEMINI_REMOTE_CLIENT_SECRET", "test-client-secret")

	m := &Manager{
		clientID:     "test-client-id",
		clientSecret: "test-client-secret",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"   ","expires_in":3600}`)),
				}, nil
			}),
		},
	}

	if _, err := m.doRefreshHTTP(context.Background(), "1//refresh"); err == nil {
		t.Fatal("doRefreshHTTP가 빈 access_token 응답을 거부하지 않았습니다")
	}
	if err := m.exchangeCode(context.Background(), "code", "verifier", "http://127.0.0.1:9999"); err == nil {
		t.Fatal("exchangeCode가 빈 access_token 응답을 거부하지 않았습니다")
	}
}

func TestImportTokenRefreshViaSingleflight(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	m := &Manager{
		clientID:     "test-client-id",
		clientSecret: "test-client-secret",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"ya29.imported","expires_in":3600,"token_type":"Bearer"}`)),
				}, nil
			}),
		},
	}

	if err := m.ImportToken(context.Background(), "1//my-refresh-token"); err != nil {
		t.Fatalf("ImportToken(refresh) 실패: %v", err)
	}
	tok, err := m.AccessToken(context.Background())
	if err != nil || tok != "ya29.imported" {
		t.Fatalf("ImportToken 이후 AccessToken 불일치: tok=%q err=%v", tok, err)
	}
}
