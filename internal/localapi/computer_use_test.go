package localapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/config"
)

func TestComputerUseSettingsAndControlAPI(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := &config.Config{DeviceID: "T"}
	s := NewServer(cfg, nil, "")
	ctrl := &fakeRemoteController{guard: computeruse.NewGuard(cfg, nil)}
	s.SetRemoteController(ctrl)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/computer-use", s.handleGetComputerUse)
	mux.HandleFunc("PATCH /v1/computer-use", s.handlePatchComputerUse)
	mux.HandleFunc("POST /v1/computer-use/consent", s.handleComputerUseConsent)
	mux.HandleFunc("POST /v1/computer-use/control", s.handleComputerUseControl)

	call := func(method, path, body string, want int) computeruse.State {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("%s %s %s = %d, want %d: %s", method, path, body, rec.Code, want, rec.Body)
		}
		var st computeruse.State
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		return st
	}
	if st := call("GET", "/v1/computer-use", "", 200); st.Enabled || st.AllowAllApps {
		t.Fatalf("처음에는 꺼져 있어야 함: %+v", st)
	}
	call("PATCH", "/v1/computer-use", `{"enabled":true,"allowed_apps":[{"id":"A.desktop","name":"A"}]}`, 200)
	// 일부만 바꿔도 나머지는 그대로이고, 같은 앱은 나중에 고른 쪽에만 남는다.
	st := call("PATCH", "/v1/computer-use", `{"blocked_apps":[{"id":"a","name":"A"}]}`, 200)
	if !st.Enabled || len(st.AllowedApps) != 0 || len(st.BlockedApps) != 1 {
		t.Fatalf("설정 불일치: %+v", st)
	}
	saved, err := config.LoadOrInit()
	if err != nil || !saved.GetComputerUse().Enabled {
		t.Fatalf("설정이 파일에 저장되어야 함: %v", err)
	}
	call("POST", "/v1/computer-use/consent", `{"id":"1","decision":"once"}`, 409)
	call("POST", "/v1/computer-use/control", `{"action":"take"}`, 409)
	call("POST", "/v1/computer-use/control", `{"action":"stop"}`, 200)
	call("POST", "/v1/computer-use/control", `{"action":"nope"}`, 400)
	call("POST", "/v1/computer-use/control", `{"action":"warm"}`, 200)
	call("POST", "/v1/computer-use/control", `{"action":"cool"}`, 200)
	if len(ctrl.warm) != 2 || !ctrl.warm[0] || ctrl.warm[1] {
		t.Fatalf("작은 창이 열리고 닫힌 것을 데몬에 알려야 함: %v", ctrl.warm)
	}
}

func TestFastComputerUseLooksLikeAChat(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	cfg := &config.Config{DeviceID: "T"}
	s := NewServer(cfg, nil, "") // Gemini 대화 연결이 없어도 된다
	s.SetRemoteController(&fakeRemoteController{guard: computeruse.NewGuard(cfg, nil)})
	ask := func(text string) string {
		rec := httptest.NewRecorder()
		s.handleChatStream(rec, httptest.NewRequest("POST", "/v1/chat/stream", strings.NewReader(`{"text":"`+text+`","fast_computer_use":true}`)))
		return rec.Body.String()
	}
	got := ask("계산기 열어 줘")
	for _, want := range []string{`"delta":"었어요"`, "event: done", `"text":"열었어요"`, `"model_display_name":"Gemini Live"`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s 가 없음:\n%s", want, got)
		}
	}
	if got := ask("fail"); !strings.Contains(got, "event: error") || !strings.Contains(got, "크레딧") || strings.Contains(got, "event: done") {
		t.Errorf("실패 이유를 알려야 함:\n%s", got)
	}
}

func TestChromeKeyIsNeverReturned(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := &config.Config{DeviceID: "D"}
	s := NewServer(cfg, nil, "")
	ctrl := &fakeRemoteController{guard: computeruse.NewGuard(cfg, nil)}
	s.SetRemoteController(ctrl)
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/computer-use/chrome-key", s.handleSetChromeKey)
	mux.HandleFunc("DELETE /v1/computer-use/chrome-key", s.handleClearChromeKey)
	call := func(method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, "/v1/computer-use/chrome-key", strings.NewReader(body)))
		return rec
	}
	const key = "secret-key-0123456789"
	if rec := call("PUT", `{"key":"`+key+`"}`); rec.Code != http.StatusOK || ctrl.chromeKey != key || strings.Contains(rec.Body.String(), key) {
		t.Fatalf("code=%d key=%q body=%s", rec.Code, ctrl.chromeKey, rec.Body)
	}
	if rec := call("PUT", `{"key":""}`); rec.Code != http.StatusBadRequest || ctrl.chromeKey != key {
		t.Fatalf("빈 열쇠는 받지 않음: %d", rec.Code)
	}
	if rec := call("DELETE", ""); rec.Code != http.StatusOK || ctrl.chromeKey != "" {
		t.Fatalf("지워지지 않음: %d %q", rec.Code, ctrl.chromeKey)
	}
}
