package tools

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/scotty"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// 스크린샷이 다른 번호로 나가면 서버가 모델에 그림을 주지 않아 엉뚱한 곳을 누른다.
func TestScreenshotUsesSourceTheModelCanSee(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	dir := filepath.Join(home, ".config", "gemini-remote")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	token := `{"access_token":"test","expiry":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "token.json"), []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Set("X-Goog-Upload-URL", scotty.UploadEndpoint+"session")
		return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader("/blob/1")), Request: r}, nil
	})

	ex := NewExecutor(&config.Config{}, auth.NewManager(), scotty.NewUploader(), nil)
	got := ex.uploadCUAScreenshot(context.Background(), []byte("jpeg"), "image/jpeg")
	if len(got) != 1 || got[0].BlobID != "/blob/1" || got[0].FileType != scotty.FileTypeImage || got[0].FileSource != 2 {
		t.Fatalf("스크린샷 첨부가 예상과 다름: %+v", got)
	}
}
