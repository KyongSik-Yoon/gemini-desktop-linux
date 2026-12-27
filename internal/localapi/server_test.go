package localapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

func TestLocalAPIServerHealth(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	sock := filepath.Join(t.TempDir(), "test.sock")
	cfg := &config.Config{
		DeviceID:   "TEST-DEV-ID",
		DeviceName: "TestLinux",
	}
	srv := NewServer(cfg, nil, sock)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ctx)
	}()

	cli := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return net.Dial("unix", sock)
			},
		},
		Timeout: 2 * time.Second,
	}

	var resp *http.Response
	var err error
	for i := 0; i < 20; i++ {
		resp, err = cli.Get("http://unix/health")
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("/health 호출 실패: %v", err)
	}
	defer resp.Body.Close()

	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("JSON 디코딩 실패: %v", err)
	}
	if body["ok"] != true || body["device_id"] != "TEST-DEV-ID" {
		t.Fatalf("예상치 못한 응답: %+v", body)
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("서버 종료 오류: %v", err)
	}
}

func TestSingleflightCancelIsolation(t *testing.T) {
	var sf singleflightGroup[string]
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	ctx1, cancel1 := context.WithCancel(context.Background())
	errCh1 := make(chan error, 1)
	go func() {
		_, err := sf.Do(ctx1, "k", func(runCtx context.Context) (string, error) {
			calls.Add(1)
			close(started)
			<-release
			if runCtx.Err() != nil {
				return "", runCtx.Err()
			}
			return "ok-value", nil
		})
		errCh1 <- err
	}()

	<-started

	resCh2 := make(chan string, 1)
	errCh2 := make(chan error, 1)
	go func() {
		v, err := sf.Do(context.Background(), "k", func(runCtx context.Context) (string, error) {
			calls.Add(1)
			return "should-not-run", nil
		})
		resCh2 <- v
		errCh2 <- err
	}()

	// 첫 호출자를 취소해도 공용 실행과 두 번째 대기자는 영향을 받지 않아야 한다.
	time.Sleep(15 * time.Millisecond)
	cancel1()
	if err := <-errCh1; !errors.Is(err, context.Canceled) {
		t.Fatalf("첫 호출자는 context.Canceled를 받아야 함: %v", err)
	}

	close(release)
	if err := <-errCh2; err != nil {
		t.Fatalf("두 번째 대기자는 정상 완료되어야 함: %v", err)
	}
	if got := <-resCh2; got != "ok-value" {
		t.Fatalf("예상치 못한 결과: %q", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("singleflight는 1회만 실행되어야 함: %d", calls.Load())
	}
}

func TestWorkspaceStoreNotebookCleanupBatchAndSchedulerDedup(t *testing.T) {
	st := &WorkspaceStore{
		dir:           t.TempDir(),
		runningScheds: make(map[string]bool),
	}
	st.load()

	nb, err := st.UpsertNotebook(Notebook{Title: "테스트 노트북"})
	if err != nil {
		t.Fatalf("노트북 생성 실패: %v", err)
	}
	if err := st.AddConversationToNotebook(nb.ID, "c_1"); err != nil {
		t.Fatalf("대화 연결 실패: %v", err)
	}
	if err := st.DeleteNotebook(nb.ID); err != nil {
		t.Fatalf("노트북 삭제 실패: %v", err)
	}
	prefs := st.GetPreferences()
	if _, exists := prefs.NotebookLinks[nb.ID]; exists {
		t.Fatalf("삭제된 노트북의 고아 링크가 남아 있음")
	}

	st.AddLibraryEntries([]LibraryEntry{
		{Kind: "image", Title: "a.png"},
		{Kind: "file", Title: "b.txt"},
	})
	if len(st.ListLibrary()) != 2 {
		t.Fatalf("배치 저장 개수가 2여야 함: %d", len(st.ListLibrary()))
	}

	now := time.Date(2026, 11, 21, 9, 0, 10, 0, time.Local)
	task, err := st.CreateSchedule(ScheduledTask{
		Title:        "아침 브리핑",
		Prompt:       "요약해줘",
		ScheduleType: "daily",
		TimeOfDay:    "09:00",
	})
	if err != nil {
		t.Fatalf("예약 작업 생성 실패: %v", err)
	}
	due1 := st.collectDueSchedules(now)
	if len(due1) != 1 || due1[0].ID != task.ID {
		t.Fatalf("첫 수집에서 1건이 나와야 함: %+v", due1)
	}
	// 같은 1분 내 30초 뒤 틱은 in-flight 마킹으로 중복 실행되지 않아야 한다.
	due2 := st.collectDueSchedules(now.Add(30 * time.Second))
	if len(due2) != 0 {
		t.Fatalf("실행 중인 작업이 중복 수집됨: %+v", due2)
	}
	st.finishScheduleRun(task.ID)
}

func TestEnrichGeneratedImagesRespectsPlaceholderCount(t *testing.T) {
	srv := &Server{
		robinCli:     &robin.Client{},
		mediaCacheAt: time.Now(),
		mediaCache: []proto.AppArtifact{
			{ConversationID: "c_1", URL: "https://example.com/img1.png", Title: "img1", CreatedAtUnix: 1005},
			{ConversationID: "c_1", URL: "https://example.com/img2.png", Title: "img2", CreatedAtUnix: 1020},
		},
	}
	turns := []proto.ConversationTurn{
		{
			TimestampUnix: 1000,
			ModelText:     "첫 번째 이미지: http://googleusercontent.com/image_generation_content/0",
		},
		{
			TimestampUnix: 1015,
			ModelText:     "두 번째 이미지: http://googleusercontent.com/image_generation_content/0",
		},
	}

	srv.enrichGeneratedImages(context.Background(), "c_1", turns)

	if len(turns[0].GeneratedImages) != 1 || turns[0].GeneratedImages[0].URL != "https://example.com/img1.png" {
		t.Fatalf("첫 턴이 플레이스홀더 1개만 매칭해야 함: %+v", turns[0].GeneratedImages)
	}
	if len(turns[1].GeneratedImages) != 1 || turns[1].GeneratedImages[0].URL != "https://example.com/img2.png" {
		t.Fatalf("둘째 턴이 남은 이미지 1개를 매칭해야 함: %+v", turns[1].GeneratedImages)
	}
}

func TestHandleFeedbackRequiresConversationID(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{}, nil, filepath.Join(t.TempDir(), "s.sock"))
	req := httptest.NewRequest(http.MethodPost, "/v1/feedback", bytes.NewBufferString(`{"positive":true}`))
	rec := httptest.NewRecorder()
	srv.handleFeedback(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("conversation_id 누락 시 400이어야 함: got %d", rec.Code)
	}
}

func TestPreferencesCloseToTrayDefaultAndPatch(t *testing.T) {
	dir := t.TempDir()
	st := &WorkspaceStore{
		dir:           dir,
		runningScheds: make(map[string]bool),
	}
	st.load()

	prefs := st.GetPreferences()
	if prefs.CloseToTray == nil || !*prefs.CloseToTray {
		t.Fatalf("기본 close_to_tray는 true여야 함: %+v", prefs.CloseToTray)
	}

	updated, err := st.PatchPreferences(map[string]any{"close_to_tray": false})
	if err != nil {
		t.Fatalf("PatchPreferences 실패: %v", err)
	}
	if updated.CloseToTray == nil || *updated.CloseToTray {
		t.Fatalf("close_to_tray=false 패치 실패: %+v", updated.CloseToTray)
	}

	// 디스크에서 재로드해도 false가 유지되어야 한다.
	st2 := &WorkspaceStore{
		dir:           dir,
		runningScheds: make(map[string]bool),
	}
	st2.load()
	reloaded := st2.GetPreferences()
	if reloaded.CloseToTray == nil || *reloaded.CloseToTray {
		t.Fatalf("재로드 후 close_to_tray=false가 유지되어야 함: %+v", reloaded.CloseToTray)
	}
}

func TestPreferencesStartInTaskModeDefaultAndPatch(t *testing.T) {
	dir := t.TempDir()
	open := func() *WorkspaceStore {
		st := &WorkspaceStore{dir: dir, runningScheds: make(map[string]bool)}
		st.load()
		return st
	}

	st := open()
	if st.GetPreferences().StartInTaskMode {
		t.Fatal("기본 start_in_task_mode는 false여야 함")
	}
	if _, err := st.PatchPreferences(map[string]any{"start_in_task_mode": true}); err != nil {
		t.Fatalf("PatchPreferences 실패: %v", err)
	}
	// 다른 설정을 바꾸거나 이상한 값이 와도 그대로여야 한다.
	if _, err := st.PatchPreferences(map[string]any{"theme_mode": "dark", "start_in_task_mode": "no"}); err != nil {
		t.Fatalf("PatchPreferences 실패: %v", err)
	}
	if !open().GetPreferences().StartInTaskMode {
		t.Fatal("재로드 후 start_in_task_mode=true가 유지되어야 함")
	}
}

func TestPreferencesSidebarWidthPatchAndClamp(t *testing.T) {
	dir := t.TempDir()
	st := &WorkspaceStore{
		dir:           dir,
		runningScheds: make(map[string]bool),
	}
	st.load()

	if got := st.GetPreferences().SidebarWidth; got != 0 {
		t.Fatalf("기본 sidebar_width는 0(UI 기본값 사용)이어야 함: %d", got)
	}

	// 정상 범위 저장
	updated, err := st.PatchPreferences(map[string]any{"sidebar_width": float64(360)})
	if err != nil {
		t.Fatalf("PatchPreferences(360) 실패: %v", err)
	}
	if updated.SidebarWidth != 360 {
		t.Fatalf("sidebar_width=360 반영 실패: %d", updated.SidebarWidth)
	}

	// 하한·상한 클램프 검증
	low, err := st.PatchPreferences(map[string]any{"sidebar_width": float64(100)})
	if err != nil || low.SidebarWidth != SidebarMinWidth {
		t.Fatalf("하한 클램프 실패: width=%d, err=%v", low.SidebarWidth, err)
	}
	high, err := st.PatchPreferences(map[string]any{"sidebar_width": float64(900)})
	if err != nil || high.SidebarWidth != SidebarMaxWidth {
		t.Fatalf("상한 클램프 실패: width=%d, err=%v", high.SidebarWidth, err)
	}

	// 디스크 재로드 유지 확인
	st2 := &WorkspaceStore{
		dir:           dir,
		runningScheds: make(map[string]bool),
	}
	st2.load()
	if got := st2.GetPreferences().SidebarWidth; got != SidebarMaxWidth {
		t.Fatalf("재로드 후 sidebar_width=%d가 유지되어야 함: %d", SidebarMaxWidth, got)
	}
}

func TestPreferencesThinkingLevelZeroPersistence(t *testing.T) {
	dir := t.TempDir()
	st := &WorkspaceStore{
		dir:           dir,
		runningScheds: make(map[string]bool),
	}
	st.load()

	// 최초 실행(ui_prefs.json 없음) 시 기본값은 ThinkingLevelMedium이어야 한다.
	if got := st.GetPreferences().ThinkingLevel; got != proto.ThinkingLevelMedium {
		t.Fatalf("최초 기본 thinking_level은 %d여야 함: got=%d", proto.ThinkingLevelMedium, got)
	}

	// ThinkingLevel=0(자동)으로 변경 후 재로드해도 0이 유지되어야 한다.
	updated, err := st.PatchPreferences(map[string]any{"thinking_level": float64(0)})
	if err != nil {
		t.Fatalf("thinking_level=0 패치 실패: %v", err)
	}
	if updated.ThinkingLevel != 0 {
		t.Fatalf("패치 반환값 thinking_level이 0이어야 함: got=%d", updated.ThinkingLevel)
	}

	st2 := &WorkspaceStore{
		dir:           dir,
		runningScheds: make(map[string]bool),
	}
	st2.load()
	if got := st2.GetPreferences().ThinkingLevel; got != 0 {
		t.Fatalf("재로드 후 thinking_level=0(자동)이 유지되어야 함: got=%d", got)
	}

	// 파일에 thinking_level 키 자체가 없는 구버전 설정 파일은 ThinkingLevelMedium으로 초기화되어야 한다.
	legacyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyDir, "ui_prefs.json"), []byte(`{"theme_mode":"dark"}`), 0o600); err != nil {
		t.Fatalf("레거시 설정 기록 실패: %v", err)
	}
	stLegacy := &WorkspaceStore{
		dir:           legacyDir,
		runningScheds: make(map[string]bool),
	}
	stLegacy.load()
	if got := stLegacy.GetPreferences().ThinkingLevel; got != proto.ThinkingLevelMedium {
		t.Fatalf("키가 없는 ui_prefs.json은 기본값 %d가 적용되어야 함: got=%d", proto.ThinkingLevelMedium, got)
	}
}

func TestPreferencesAndNotebooksDeepCopy(t *testing.T) {
	st := &WorkspaceStore{
		dir:           t.TempDir(),
		runningScheds: make(map[string]bool),
	}
	st.load()

	if err := st.SetUnreadOverride("c_1", true); err != nil {
		t.Fatalf("SetUnreadOverride 실패: %v", err)
	}
	nb, err := st.UpsertNotebook(Notebook{
		Title:           "노트북",
		Sources:         []string{"src-a"},
		ConversationIDs: []string{"c_1"},
	})
	if err != nil {
		t.Fatalf("UpsertNotebook 실패: %v", err)
	}
	if err := st.AddConversationToNotebook(nb.ID, "c_2"); err != nil {
		t.Fatalf("AddConversationToNotebook 실패: %v", err)
	}

	// PatchPreferences 반환값을 수정해도 스토어 내부 상태가 오염되지 않아야 한다.
	patched, err := st.PatchPreferences(map[string]any{"theme_mode": "dark"})
	if err != nil {
		t.Fatalf("PatchPreferences 실패: %v", err)
	}
	*patched.CloseToTray = false
	patched.UnreadOverrides["c_1"] = false
	patched.UnreadOverrides["c_mutated"] = true
	patched.NotebookLinks[nb.ID][0] = "mutated_conv"

	gotPrefs := st.GetPreferences()
	if gotPrefs.CloseToTray == nil || !*gotPrefs.CloseToTray {
		t.Fatalf("PatchPreferences 반환 포인터 변경이 내부 CloseToTray를 오염시킴")
	}
	if !gotPrefs.UnreadOverrides["c_1"] || gotPrefs.UnreadOverrides["c_mutated"] {
		t.Fatalf("PatchPreferences 반환 맵 변경이 내부 UnreadOverrides를 오염시킴: %+v", gotPrefs.UnreadOverrides)
	}
	if gotPrefs.NotebookLinks[nb.ID][0] != "c_2" {
		t.Fatalf("PatchPreferences 반환 슬라이스 변경이 내부 NotebookLinks를 오염시킴: %+v", gotPrefs.NotebookLinks)
	}

	// ListNotebooks 반환 슬라이스를 수정해도 스토어 내부가 오염되지 않아야 한다.
	list := st.ListNotebooks()
	if len(list) != 1 {
		t.Fatalf("노트북 1건 기대: %d", len(list))
	}
	list[0].Sources[0] = "mutated-src"
	list[0].ConversationIDs[0] = "mutated-conv"

	listAgain := st.ListNotebooks()
	if listAgain[0].Sources[0] != "src-a" {
		t.Fatalf("ListNotebooks Sources 변경이 내부 상태를 오염시킴: %+v", listAgain[0].Sources)
	}
	if listAgain[0].ConversationIDs[0] != "c_1" {
		t.Fatalf("ListNotebooks ConversationIDs 변경이 내부 상태를 오염시킴: %+v", listAgain[0].ConversationIDs)
	}
}

func TestLocalAPIServerRejectsActiveSocketTakeover(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	sock := filepath.Join(t.TempDir(), "active.sock")
	cfg := &config.Config{DeviceID: "DEV-1", DeviceName: "Linux"}

	srv1 := NewServer(cfg, nil, sock)
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	errCh1 := make(chan error, 1)
	go func() {
		errCh1 <- srv1.Serve(ctx1)
	}()

	// 첫 서버 소켓이 열릴 때까지 대기
	var ready bool
	for i := 0; i < 30; i++ {
		if c, err := net.DialTimeout("unix", sock, 100*time.Millisecond); err == nil {
			_ = c.Close()
			ready = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		t.Fatal("첫 번째 로컬 API 서버 소켓이 열리지 않았습니다")
	}

	// 동일 소켓으로 두 번째 서버 기동 시 기존 소켓을 탈취하지 않고 오류를 반환해야 한다.
	srv2 := NewServer(cfg, nil, sock)
	if err := srv2.Serve(context.Background()); err == nil || !strings.Contains(err.Error(), "사용 중") {
		t.Fatalf("활성 소켓 중복 기동이 차단되지 않았습니다: %v", err)
	}

	cancel1()
	if err := <-errCh1; err != nil {
		t.Fatalf("첫 번째 서버 정상 종료 실패: %v", err)
	}
}

func TestDecodeJSONBodyLimitAndNilRobinGuards(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{
		DeviceID:         "DEV-1",
		DeviceName:       "Linux",
		ConnectedFolders: []string{"/tmp"},
		MCPServers:       []config.MCPServerConfig{{ServerID: "git", DisplayName: "Git", Enabled: true}},
	}, nil, filepath.Join(t.TempDir(), "s.sock"))

	// 1) 2MB 초과 JSON 본문 차단 (413)
	oversized := `{"conversation_id":"c_1","comment":"` + strings.Repeat("a", maxJSONBodyBytes+64) + `"}`
	reqOver := httptest.NewRequest(http.MethodPost, "/v1/feedback", strings.NewReader(oversized))
	recOver := httptest.NewRecorder()
	srv.handleFeedback(recOver, reqOver)
	if recOver.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("2MB 초과 JSON 본문은 413이어야 함: got=%d", recOver.Code)
	}

	// 2) robinCli == nil 핸들러들의 안전한 503 가드 확인
	nilEndpoints := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/profile", ""},
		{http.MethodGet, "/v1/profile/avatar", ""},
		{http.MethodGet, "/v1/models", ""},
		{http.MethodGet, "/v1/bots", ""},
		{http.MethodGet, "/v1/devices", ""},
		{http.MethodGet, "/v1/conversations", ""},
		{http.MethodGet, "/v1/conversations/search?q=hello", ""},
		{http.MethodGet, "/v1/conversations/c_1/turns", ""},
		{http.MethodPatch, "/v1/conversations/c_1", `{"title":"new"}`},
		{http.MethodDelete, "/v1/conversations/c_1", ""},
		{http.MethodPost, "/v1/chat/abort", `{"conversation_id":"c_1","request_id":"r_1"}`},
		{http.MethodPost, "/v1/chat/stream", `{"text":"hello"}`},
	}
	for _, ep := range nilEndpoints {
		req := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
		rec := httptest.NewRecorder()
		srv.httpSrv.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("robinCli=nil에서 %s %s는 503이어야 함: got=%d body=%s", ep.method, ep.path, rec.Code, rec.Body.String())
		}
	}

	// 3) fallbackRemoteStatus가 robinCli=nil이어도 패닉 없이 스레드 안전하게 응답
	reqStatus := httptest.NewRequest(http.MethodGet, "/v1/remote/status", nil)
	recStatus := httptest.NewRecorder()
	srv.httpSrv.Handler.ServeHTTP(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK {
		t.Fatalf("/v1/remote/status 실패: got=%d", recStatus.Code)
	}
}

func TestProxyLibraryImageSanitizesNonImageContentType(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{}, nil, filepath.Join(t.TempDir(), "s.sock"))
	srv.imgCache.Put("https://lh3.googleusercontent.com/evil", []byte("<script>alert(1)</script>"), "text/html; charset=utf-8")
	srv.imgCache.Put("https://lh3.googleusercontent.com/svg", []byte("<svg/>"), "image/svg+xml")
	srv.imgCache.Put("https://lh3.googleusercontent.com/ok", []byte{0x89, 'P', 'N', 'G'}, "image/png; charset=binary")

	cases := []struct {
		url    string
		wantCT string
	}{
		{"https://lh3.googleusercontent.com/evil", "application/octet-stream"},
		{"https://lh3.googleusercontent.com/svg", "application/octet-stream"},
		{"https://lh3.googleusercontent.com/ok", "image/png"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/v1/library/image?url="+tc.url, nil)
		rec := httptest.NewRecorder()
		srv.handleProxyLibraryImage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s 응답 코드 200 기대, got=%d", tc.url, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != tc.wantCT {
			t.Fatalf("%s Content-Type 불일치: got=%q want=%q", tc.url, got, tc.wantCT)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("X-Content-Type-Options=nosniff 누락: got=%q", got)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestRobinClient(t *testing.T, h2RT, imgRT http.RoundTripper) *robin.Client {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	authMgr := auth.NewManager()
	if err := authMgr.ImportToken(context.Background(), "ya29.test-localapi-token"); err != nil {
		t.Fatalf("테스트 토큰 초기화 실패: %v", err)
	}
	cfg := &config.Config{
		DeviceID:   "TEST-DEV-SSE",
		DeviceName: "TestLinux",
		Locale:     "ko-KR",
		TimeZone:   "Asia/Seoul",
	}
	cli := robin.NewClient(cfg, authMgr, nil, nil)

	setHTTPClientField := func(fieldName string, rt http.RoundTripper) {
		if rt == nil {
			return
		}
		typ := reflect.TypeOf(cli).Elem()
		sf, ok := typ.FieldByName(fieldName)
		if !ok {
			t.Fatalf("robin.Client.%s 필드를 찾을 수 없습니다", fieldName)
		}
		ptr := (**http.Client)(unsafe.Add(unsafe.Pointer(cli), sf.Offset))
		*ptr = &http.Client{Transport: rt}
	}
	setHTTPClientField("h2Client", h2RT)
	setHTTPClientField("imageClient", imgRT)
	return cli
}

func buildProcessQueryGRPCFrame(convID, reqID, respID, text, thoughts string, treeCompleted bool) []byte {
	const extClientGenerateRespStream uint32 = 1003

	mr := proto.NewBuilder()
	mr.AppendString(1, respID)
	if text != "" {
		dt := proto.NewBuilder()
		dt.AppendString(1, text)
		mr.AppendMessage(2, dt.Bytes())
	}
	if thoughts != "" {
		thDt := proto.NewBuilder()
		thDt.AppendString(1, thoughts)
		th := proto.NewBuilder()
		th.AppendMessage(1, thDt.Bytes())
		mr.AppendMessage(12, th.Bytes())
	}
	if treeCompleted {
		mr.AppendInt32(19, proto.CompletenessComplete)
	} else {
		mr.AppendInt32(19, proto.CompletenessPartial)
	}

	ids := proto.NewBuilder()
	ids.AppendString(1, convID)
	ids.AppendString(2, reqID)

	cgr := proto.NewBuilder()
	cgr.AppendMessage(1, mr.Bytes())
	cgr.AppendMessage(2, ids.Bytes())
	if treeCompleted {
		cgr.AppendBool(9, true)
	}

	stream := proto.NewBuilder()
	stream.AppendMessage(1, cgr.Bytes())

	respFrame := proto.NewBuilder()
	respFrame.AppendMessage(extClientGenerateRespStream, stream.Bytes())
	return robin.FrameGRPC(respFrame.Bytes())
}

type sseEvent struct {
	Event string
	Data  string
}

func readNextSSEEvent(r *bufio.Reader) (sseEvent, error) {
	var ev sseEvent
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) && (ev.Event != "" || ev.Data != "") {
				return ev, nil
			}
			return sseEvent{}, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if ev.Event != "" || ev.Data != "" {
				return ev, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			ev.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			ev.Data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
}

func TestHandleChatStreamSSEIncrementalAndDone(t *testing.T) {
	var bodyBuf bytes.Buffer
	bodyBuf.Write(buildProcessQueryGRPCFrame("c_sse_1", "r_sse_1", "rc_1", "안녕", "생각1", false))
	bodyBuf.Write(buildProcessQueryGRPCFrame("c_sse_1", "r_sse_1", "rc_1", "안녕하세요", "생각1 -> 생각2", false))
	bodyBuf.Write(buildProcessQueryGRPCFrame("c_sse_1", "r_sse_1", "rc_1", "교체된 본문", "생각1 -> 생각2", false))
	bodyBuf.Write(buildProcessQueryGRPCFrame("c_sse_1", "r_sse_1", "rc_1", "교체된 본문!", "생각1 -> 생각2", true))

	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/grpc")
		hdr.Set("Grpc-Status", "0")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     hdr,
			Body:       io.NopCloser(bytes.NewReader(bodyBuf.Bytes())),
		}, nil
	}), nil)

	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-SSE"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"인사해줘"}`))
	rec := httptest.NewRecorder()
	srv.handleChatStream(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("SSE 상태 코드 200 기대, got=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("SSE Content-Type 불일치: got=%q", ct)
	}

	br := bufio.NewReader(rec.Body)
	var chunks []proto.ChatStreamChunk
	var doneChunk *proto.ChatStreamChunk
	for {
		ev, err := readNextSSEEvent(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("SSE 파싱 실패: %v", err)
		}
		var ch proto.ChatStreamChunk
		if err := json.Unmarshal([]byte(ev.Data), &ch); err != nil {
			t.Fatalf("SSE JSON 디코딩 실패 (event=%s data=%s): %v", ev.Event, ev.Data, err)
		}
		switch ev.Event {
		case "chunk":
			chunks = append(chunks, ch)
		case "done":
			c := ch
			doneChunk = &c
		default:
			t.Fatalf("예상치 못한 SSE 이벤트: %s (%s)", ev.Event, ev.Data)
		}
	}

	if len(chunks) != 4 {
		t.Fatalf("chunk 이벤트 4건 기대, got=%d (%+v)", len(chunks), chunks)
	}
	// 1) 첫 청크: 접두사 증가 -> Text/Thoughts 생략, Delta/ThoughtsDelta만 전송
	if chunks[0].Text != "" || chunks[0].Delta != "안녕" || chunks[0].Thoughts != "" || chunks[0].ThoughtsDelta != "생각1" {
		t.Fatalf("1번 청크 증분 불일치: %+v", chunks[0])
	}
	// 2) 두 번째 청크: 접두사 증가 -> 델타만 전송
	if chunks[1].Text != "" || chunks[1].Delta != "하세요" || chunks[1].Thoughts != "" || chunks[1].ThoughtsDelta != " -> 생각2" {
		t.Fatalf("2번 청크 증분 불일치: %+v", chunks[1])
	}
	// 3) 세 번째 청크: 비접두사 교체 -> 전체 Text 유지, Delta 비움
	if chunks[2].Text != "교체된 본문" || chunks[2].Delta != "" {
		t.Fatalf("3번 청크 비접두사 교체 불일치: %+v", chunks[2])
	}
	// 4) 네 번째 청크: 교체 본문 뒤 접두사 증가 -> 델타만 전송
	if chunks[3].Text != "" || chunks[3].Delta != "!" {
		t.Fatalf("4번 청크 증분 불일치: %+v", chunks[3])
	}
	// 5) done 이벤트: 최종 전체 Text/Thoughts 전달
	if doneChunk == nil {
		t.Fatal("done SSE 이벤트가 누락되었습니다")
	}
	if doneChunk.Text != "교체된 본문!" || doneChunk.Thoughts != "생각1 -> 생각2" || doneChunk.ConversationID != "c_sse_1" || !doneChunk.TreeCompleted {
		t.Fatalf("done 전체본 불일치: %+v", doneChunk)
	}
}

type fakeRemoteController struct {
	mu           sync.Mutex
	status       RemoteStatusSnapshot
	ch           chan robin.ToolExecEvent
	unsubscribed atomic.Bool
	annotateFn   func(turn ToolTurn, acts []proto.RemoteToolActivity)
	ensuredKeys  []string
	stopCalls    []string
	guard        *computeruse.Guard
	warm         []bool
	chromeKey    string
	stopAgentsFn func(parentConvID string) error
}

func (f *fakeRemoteController) StopLocalAgents(_ context.Context, parentConvID string) error {
	if f.stopAgentsFn != nil {
		return f.stopAgentsFn(parentConvID)
	}
	return nil
}

func (f *fakeRemoteController) RemoteStatus() RemoteStatusSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeRemoteController) SubscribeRemoteEvents() (<-chan robin.ToolExecEvent, func()) {
	return f.ch, func() {
		f.unsubscribed.Store(true)
	}
}

func (f *fakeRemoteController) SetRemoteEnabled(ctx context.Context, enabled bool) error { return nil }
func (f *fakeRemoteController) SyncRegistration(ctx context.Context) error               { return nil }
func (f *fakeRemoteController) AddConnectedFolder(ctx context.Context, dir string) error {
	return nil
}
func (f *fakeRemoteController) RemoveConnectedFolder(ctx context.Context, dir string) error {
	return nil
}
func (f *fakeRemoteController) AnnotateToolActivities(turn ToolTurn, acts []proto.RemoteToolActivity) {
	if f.annotateFn != nil {
		f.annotateFn(turn, acts)
	}
}
func (f *fakeRemoteController) EnsureProactiveSession(routingKey string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.TrimSpace(routingKey) == "" {
		return false
	}
	f.ensuredKeys = append(f.ensuredKeys, routingKey)
	return true
}

func (f *fakeRemoteController) StopConversation(convID string) {
	f.stopCalls = append(f.stopCalls, "멈춤 "+convID)
}
func (f *fakeRemoteController) ResumeConversation(convID string) {
	f.stopCalls = append(f.stopCalls, "다시 받음 "+convID)
}

func (f *fakeRemoteController) ComputerUse() *computeruse.Guard { return f.guard }
func (f *fakeRemoteController) RunFastComputerUse(_ context.Context, prompt string, onText func(string) error) (string, error) {
	if prompt == "fail" {
		return "", errors.New("크레딧이 떨어졌습니다")
	}
	_ = onText("열")
	_ = onText("열었어요")
	return "열었어요", nil
}

func (f *fakeRemoteController) SetLiveKey(context.Context, string) error { return nil }

func (f *fakeRemoteController) SetChromeKey(key string) error {
	f.chromeKey = key
	return nil
}

func (f *fakeRemoteController) WarmFastComputerUse(on bool) { f.warm = append(f.warm, on) }

func (f *fakeRemoteController) UpdateComputerUse(ctx context.Context, patch computeruse.SettingsPatch) error {
	return f.guard.UpdateSettings(patch)
}

func TestHandleChatAbortStopsThisPCEvenWhenServerCannot(t *testing.T) {
	for _, tc := range []struct {
		name, temporary string
		serverOK        bool
		want            string
	}{
		{"서버가 멈춘 보통 대화는 다시 받는다", "false", true, "멈춤 c_1, 서버, 다시 받음 c_1"},
		{"서버가 못 멈추는 임시 대화는 계속 막는다", "true", true, "멈춤 c_1, 서버"},
		{"서버에 말이 안 닿았으면 계속 막는다", "false", false, "멈춤 c_1, 서버"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := &fakeRemoteController{}
			cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if !strings.HasSuffix(req.URL.Path, robin.PathAbortGeneration) {
					t.Errorf("뜻밖의 요청: %s", req.URL.Path)
				}
				if ctrl.stopCalls[len(ctrl.stopCalls)-1] != "서버" { // 실패하면 다시 시도하므로 한 번만 적는다
					ctrl.stopCalls = append(ctrl.stopCalls, "서버")
				}
				if !tc.serverOK {
					return nil, errors.New("연결이 끊겼습니다")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/grpc"}, "Grpc-Status": []string{"0"}},
					Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
				}, nil
			}), nil)
			srv := NewServer(&config.Config{}, cli, filepath.Join(t.TempDir(), "s.sock"))
			srv.SetRemoteController(ctrl)

			body := `{"conversation_id":"c_1","request_id":"r_1","temporary":` + tc.temporary + `}`
			rec := httptest.NewRecorder()
			srv.httpSrv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/abort", strings.NewReader(body)))
			if (rec.Code == http.StatusOK) != tc.serverOK {
				t.Fatalf("상태 코드 불일치: got=%d body=%s", rec.Code, rec.Body.String())
			}
			if got := strings.Join(ctrl.stopCalls, ", "); got != tc.want {
				t.Fatalf("순서가 다릅니다: got=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestHandleEnsureRemoteSession(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{DeviceID: "DEV-REMOTE"}, nil, filepath.Join(t.TempDir(), "s.sock"))
	ctrl := &fakeRemoteController{ch: make(chan robin.ToolExecEvent, 2)}
	srv.SetRemoteController(ctrl)

	req := httptest.NewRequest(http.MethodPost, "/v1/remote/sessions/ensure", strings.NewReader(`{"routing_key":"c_ensure_1"}`))
	rec := httptest.NewRecorder()
	srv.httpSrv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("상태 코드 불일치: got=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK         bool   `json:"ok"`
		RoutingKey string `json:"routing_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("응답 파싱 실패: %v", err)
	}
	if !out.OK || out.RoutingKey != "c_ensure_1" {
		t.Fatalf("응답 불일치: %+v", out)
	}
	ctrl.mu.Lock()
	gotKeys := append([]string(nil), ctrl.ensuredKeys...)
	ctrl.mu.Unlock()
	if len(gotKeys) != 1 || gotKeys[0] != "c_ensure_1" {
		t.Fatalf("EnsureProactiveSession 호출 기록 불일치: %+v", gotKeys)
	}
	srv.httpSrv.Handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/remote/sessions/ensure", strings.NewReader(`{"routing_key":"c_temp","temporary":true}`)))
	if !srv.IsTemporaryConversation("c_temp") || srv.IsTemporaryConversation("c_ensure_1") {
		t.Fatal("임시 대화라고 알려 준 대화만 임시여야 함")
	}
}

func TestHandleChatAbortStopsParentAndLocalAgents(t *testing.T) {
	for _, tc := range []struct {
		name      string
		agentErr  error
		grpcState string
		wantCode  int
	}{
		{"둘 다 멈춤", nil, "0", http.StatusOK},
		{"도우미를 못 멈춤", errors.New("도우미가 말을 듣지 않음"), "0", http.StatusBadGateway},
		{"부모를 못 멈춤", nil, "13", http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parentAborts atomic.Int32
			cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == robin.PathAbortGeneration {
					parentAborts.Add(1)
				}
				hdr := http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {tc.grpcState}}
				return &http.Response{StatusCode: http.StatusOK, Header: hdr, Body: io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil)))}, nil
			}), nil)
			srv := NewServer(&config.Config{DeviceID: "TEST-DEV-ABORT"}, cli, filepath.Join(t.TempDir(), "s.sock"))
			var stopped []string
			srv.SetRemoteController(&fakeRemoteController{stopAgentsFn: func(parent string) error {
				stopped = append(stopped, parent)
				return tc.agentErr
			}})
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/abort", strings.NewReader(`{"conversation_id":"c_p","request_id":"r_p"}`))
			rec := httptest.NewRecorder()
			srv.handleChatAbort(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("상태 코드: got=%d want=%d body=%s", rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.agentErr != nil && !strings.Contains(rec.Body.String(), tc.agentErr.Error()) {
				t.Fatalf("왜 못 멈췄는지 알려야 함: %s", rec.Body.String())
			}
			if parentAborts.Load() != 1 || len(stopped) != 1 || stopped[0] != "c_p" {
				t.Fatalf("부모와 도우미를 모두 멈춰야 함: parent=%d agents=%v", parentAborts.Load(), stopped)
			}
		})
	}
}

func TestHandleChatStreamMonothreadAutoAttachesLocalDevice(t *testing.T) {
	var capturedBody []byte
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, robin.PathProcessQuery) {
			capturedBody, _ = io.ReadAll(req.Body)
			frame := buildProcessQueryGRPCFrame("c_mono_1", "r_1", "rc_1", "확인 완료", "", true)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/grpc"}},
				Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(frame))),
				Trailer:    http.Header{"Grpc-Status": []string{"0"}},
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/grpc"}},
			Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
			Trailer:    http.Header{"Grpc-Status": []string{"0"}},
		}, nil
	})
	cli := newTestRobinClient(t, rt, nil)
	srv := NewServer(&config.Config{
		DeviceID:   "TEST-DEV-SSE",
		DeviceName: "TestLinux",
	}, cli, filepath.Join(t.TempDir(), "s.sock"))
	ctrl := &fakeRemoteController{ch: make(chan robin.ToolExecEvent, 2)}
	srv.SetRemoteController(ctrl)

	req := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/stream",
		strings.NewReader(`{"text":"로컬 테스트","conversation_id":"c_mono_1","agent_direct_message":true}`),
	)
	rec := httptest.NewRecorder()
	srv.httpSrv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("상태 코드 불일치: got=%d body=%s", rec.Code, rec.Body.String())
	}

	ctrl.mu.Lock()
	gotKeys := append([]string(nil), ctrl.ensuredKeys...)
	ctrl.mu.Unlock()
	if len(gotKeys) != 1 || gotKeys[0] != "c_mono_1" {
		t.Fatalf("Monothread 선제 로컬 세션 연결 누락: %+v", gotKeys)
	}
	if !bytes.Contains(capturedBody, []byte("TEST-DEV-SSE")) {
		t.Fatalf("ProcessQuery 요청에 remote_device_target(TEST-DEV-SSE)이 포함되지 않았습니다")
	}
}

// 진행 중이거나 멈춘 턴에는 아직 보내지 않은 호출이 있을 수 있어 도착 여부를 묻지 않는다.
func TestAnnotateSavedTurnsAsksOnlyAboutFinishedTurns(t *testing.T) {
	acts := func() []proto.RemoteToolActivity {
		return []proto.RemoteToolActivity{{ID: "call_1", Name: "view_file", Namespace: "client", ToolName: "view_file"}}
	}
	turns := []proto.ConversationTurn{
		{TimestampUnix: 500, TargetDeviceID: "DEV-A", CompletenessState: proto.CompletenessPartial, ToolActivities: acts()},
		{TimestampUnix: 400, TargetDeviceID: "DEV-B", CompletenessState: proto.CompletenessComplete, ToolActivities: acts()},
		{TimestampUnix: 300, TargetDeviceID: "DEV-A", CompletenessState: proto.CompletenessComplete, Aborted: true, ToolActivities: acts()},
		{TimestampUnix: 200, TargetDeviceID: "DEV-A", CompletenessState: proto.CompletenessComplete},
		{TimestampUnix: 100, TargetDeviceID: "DEV-A", CompletenessState: proto.CompletenessComplete, ToolActivities: acts()},
	}
	want := map[int64]ToolTurn{
		400: {ConversationID: "c_1", DeviceID: "DEV-B", StartedUnix: 400, NextUnix: 500},
		100: {ConversationID: "c_1", DeviceID: "DEV-A", StartedUnix: 100, NextUnix: 200},
	}
	for _, order := range []string{"최신 순", "오래된 순"} {
		got := map[int64]ToolTurn{}
		srv := &Server{remoteCtrl: &fakeRemoteController{annotateFn: func(turn ToolTurn, _ []proto.RemoteToolActivity) {
			got[turn.StartedUnix] = turn
		}}}
		srv.annotateSavedTurns("c_1", turns)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: 도착 여부를 물은 턴이 다름\n got=%+v\nwant=%+v", order, got, want)
		}
		slices.Reverse(turns)
	}
}

func TestHandleChatStreamAnnotatesOnlyFinishedAnswer(t *testing.T) {
	for _, finished := range []bool{true, false} {
		tool := proto.NewBuilder()
		tool.AppendString(5, "Viewing file")
		tool.AppendString(10, "call_1")
		remy := proto.NewBuilder()
		remy.AppendMessage(1, tool.Bytes())
		status := proto.NewBuilder()
		status.AppendMessage(13, remy.Bytes())
		answer := proto.NewBuilder()
		answer.AppendMessage(6, status.Bytes())
		stream := proto.NewBuilder()
		stream.AppendMessage(1, answer.Bytes())
		resp := proto.NewBuilder()
		resp.AppendMessage(1003, stream.Bytes())

		body := append(robin.FrameGRPC(resp.Bytes()), buildProcessQueryGRPCFrame("c_1", "r_1", "rc_1", "답", "", finished)...)
		cli := newTestRobinClient(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/grpc"}, "Grpc-Status": []string{"0"}},
				Body:       io.NopCloser(bytes.NewReader(body)),
			}, nil
		}), nil)
		srv := NewServer(&config.Config{DeviceID: "DEV-A"}, cli, filepath.Join(t.TempDir(), "s.sock"))
		var asked []ToolTurn
		srv.turnWait.poll = time.Millisecond
		srv.SetRemoteController(&fakeRemoteController{annotateFn: func(turn ToolTurn, _ []proto.RemoteToolActivity) {
			asked = append(asked, turn)
		}})

		before := time.Now().Unix()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"읽어 줘","agent_task":true,"target_device_id":"DEV-A"}`))
		srv.handleChatStream(httptest.NewRecorder(), req)

		if !finished {
			if len(asked) != 0 {
				t.Fatalf("끝나지 않은 답의 도착 여부를 물음: %+v", asked)
			}
			continue
		}
		if len(asked) != 1 || asked[0].ConversationID != "c_1" || asked[0].DeviceID != "DEV-A" || asked[0].StartedUnix < before || asked[0].NextUnix != 0 {
			t.Fatalf("끝난 답의 턴 정보가 다름: %+v", asked)
		}
	}
}

func TestHandleRemoteEventsSSEInitialStatusAndLiveTool(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	srv := NewServer(&config.Config{DeviceID: "DEV-REMOTE"}, nil, filepath.Join(t.TempDir(), "s.sock"))
	ctrl := &fakeRemoteController{
		status: RemoteStatusSnapshot{
			DeviceID:          "DEV-REMOTE",
			DeviceName:        "LinuxBox",
			RemoteEnabled:     true,
			PunctualConnected: true,
			ActiveSessions:    []string{},
			ConnectedFolders:  []string{"/tmp"},
			MCPServers:        []RemoteMCPServerStatus{},
			RecentEvents:      []robin.ToolExecEvent{},
		},
		ch: make(chan robin.ToolExecEvent, 4),
	}
	srv.SetRemoteController(ctrl)

	ts := httptest.NewServer(srv.httpSrv.Handler)
	defer ts.Close()

	reqCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ts.URL+"/v1/remote/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("/v1/remote/events 연결 실패: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("예상치 못한 SSE 응답 헤더: code=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	br := bufio.NewReader(resp.Body)

	// 1) 연결 직후 초기 status 스냅샷 이벤트 수신
	firstEv, err := readNextSSEEvent(br)
	if err != nil {
		t.Fatalf("초기 status SSE 수신 실패: %v", err)
	}
	if firstEv.Event != "status" {
		t.Fatalf("첫 이벤트는 status여야 함: got=%q", firstEv.Event)
	}
	var snap1 RemoteStatusSnapshot
	if err := json.Unmarshal([]byte(firstEv.Data), &snap1); err != nil {
		t.Fatalf("초기 status JSON 파싱 실패: %v", err)
	}
	if snap1.DeviceID != "DEV-REMOTE" || !snap1.RemoteEnabled || !snap1.PunctualConnected {
		t.Fatalf("초기 status 스냅샷 불일치: %+v", snap1)
	}

	// 2) 실시간 tool 이벤트 발행 -> tool 이벤트 + 갱신된 status 이벤트 수신
	ctrl.mu.Lock()
	ctrl.status.CurrentTool = "run_shell_command"
	ctrl.mu.Unlock()
	ctrl.ch <- robin.ToolExecEvent{
		SessionID: "sess_live_1",
		ToolName:  "run_shell_command",
		Phase:     "started",
		ArgsBrief: "ls -la",
	}

	toolEv, err := readNextSSEEvent(br)
	if err != nil {
		t.Fatalf("실시간 tool SSE 수신 실패: %v", err)
	}
	if toolEv.Event != "tool" {
		t.Fatalf("두 번째 이벤트는 tool이어야 함: got=%q", toolEv.Event)
	}
	var gotTool robin.ToolExecEvent
	if err := json.Unmarshal([]byte(toolEv.Data), &gotTool); err != nil {
		t.Fatalf("tool 이벤트 JSON 파싱 실패: %v", err)
	}
	if gotTool.SessionID != "sess_live_1" || gotTool.ToolName != "run_shell_command" || gotTool.Phase != "started" {
		t.Fatalf("tool 이벤트 내용 불일치: %+v", gotTool)
	}

	statusEv2, err := readNextSSEEvent(br)
	if err != nil {
		t.Fatalf("후속 status SSE 수신 실패: %v", err)
	}
	if statusEv2.Event != "status" {
		t.Fatalf("세 번째 이벤트는 status여야 함: got=%q", statusEv2.Event)
	}
	var snap2 RemoteStatusSnapshot
	if err := json.Unmarshal([]byte(statusEv2.Data), &snap2); err != nil {
		t.Fatalf("후속 status JSON 파싱 실패: %v", err)
	}
	if snap2.CurrentTool != "run_shell_command" {
		t.Fatalf("갱신된 status CurrentTool 불일치: %+v", snap2)
	}

	// 3) 스트림 종료 시 구독 해제 콜백 실행 확인
	cancel()
	_ = resp.Body.Close()
	deadline := time.Now().Add(time.Second)
	for !ctrl.unsubscribed.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !ctrl.unsubscribed.Load() {
		t.Fatal("클라이언트 연결 종료 후 SubscribeRemoteEvents 구독 해제가 호출되지 않았습니다")
	}
}

func TestHandleProxyLibraryImageCacheHitAndNonImageDefense(t *testing.T) {
	var remoteCalls atomic.Int32
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	htmlBytes := []byte("<html><script>alert(1)</script></html>")

	cli := newTestRobinClient(t, nil, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		remoteCalls.Add(1)
		switch req.URL.Path {
		case "/ok.png":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"image/png; charset=binary"}},
				Body:       io.NopCloser(bytes.NewReader(pngBytes)),
			}, nil
		case "/not-image":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
				Body:       io.NopCloser(bytes.NewReader(htmlBytes)),
			}, nil
		case "/evil.svg":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"image/svg+xml"}},
				Body:       io.NopCloser(bytes.NewReader([]byte("<svg/>"))),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("not found")),
			}, nil
		}
	}))

	srv := NewServer(&config.Config{DeviceID: "DEV-IMG"}, cli, filepath.Join(t.TempDir(), "s.sock"))

	// 1) 정상 PNG: 첫 호출(미스 -> 원격 1회) + 두 번째 호출(캐시 히트 -> 원격 1회 유지)
	okURL := "https://lh3.googleusercontent.com/ok.png"
	for attempt := 1; attempt <= 2; attempt++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/library/image?url="+okURL, nil)
		rec := httptest.NewRecorder()
		srv.handleProxyLibraryImage(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt=%d 200 기대, got=%d", attempt, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "image/png" {
			t.Fatalf("attempt=%d Content-Type 불일치: got=%q", attempt, got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("attempt=%d nosniff 헤더 누락: got=%q", attempt, got)
		}
		if !bytes.Equal(rec.Body.Bytes(), pngBytes) {
			t.Fatalf("attempt=%d PNG 바이트 불일치", attempt)
		}
	}
	if got := remoteCalls.Load(); got != 1 {
		t.Fatalf("캐시 히트 시 원격 호출이 1회로 유지되어야 함: got=%d", got)
	}

	// 2) 원격 비-이미지(text/html, image/svg+xml) Content-Type 방어 및 캐시 히트 검증
	for _, u := range []string{
		"https://lh3.googleusercontent.com/not-image",
		"https://lh3.googleusercontent.com/evil.svg",
	} {
		before := remoteCalls.Load()
		for attempt := 1; attempt <= 2; attempt++ {
			req := httptest.NewRequest(http.MethodGet, "/v1/library/image?url="+u, nil)
			rec := httptest.NewRecorder()
			srv.handleProxyLibraryImage(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s attempt=%d 200 기대, got=%d", u, attempt, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
				t.Fatalf("%s attempt=%d 비-이미지 Content-Type 방어 실패: got=%q", u, attempt, got)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("%s attempt=%d nosniff 누락: got=%q", u, attempt, got)
			}
		}
		if remoteCalls.Load() != before+1 {
			t.Fatalf("%s 원격 호출은 캐시 히트 포함 1회여야 함: got=%d", u, remoteCalls.Load()-before)
		}
	}

	// 3) 비허용 호스트는 원격 호출 없이 502로 차단
	callsBeforeBlocked := remoteCalls.Load()
	reqBlocked := httptest.NewRequest(http.MethodGet, "/v1/library/image?url=https://evil.example.com/x.png", nil)
	recBlocked := httptest.NewRecorder()
	srv.handleProxyLibraryImage(recBlocked, reqBlocked)
	if recBlocked.Code != http.StatusBadGateway {
		t.Fatalf("비허용 호스트는 502여야 함: got=%d", recBlocked.Code)
	}
	if remoteCalls.Load() != callsBeforeBlocked {
		t.Fatalf("비허용 호스트에서 원격 HTTP 호출이 발생했습니다")
	}
}

func buildListTurnsResponseGRPCFrame(convID, reqID, respID, userText, modelText string) []byte {
	curIDs := proto.NewBuilder()
	curIDs.AppendString(1, convID)
	curIDs.AppendString(2, reqID)

	suq := proto.NewBuilder()
	suq.AppendString(1, userText)
	sgr := proto.NewBuilder()
	sgr.AppendMessage(1, suq.Bytes())

	dt := proto.NewBuilder()
	dt.AppendString(1, modelText)
	mr := proto.NewBuilder()
	mr.AppendString(1, respID)
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendInt32(19, proto.CompletenessComplete)

	sgResp := proto.NewBuilder()
	sgResp.AppendMessage(1, mr.Bytes())
	sgResp.AppendString(4, respID)

	turn := proto.NewBuilder()
	turn.AppendMessage(1, curIDs.Bytes())
	turn.AppendMessage(3, sgr.Bytes())
	turn.AppendMessage(4, sgResp.Bytes())

	resp := proto.NewBuilder()
	resp.AppendMessage(1, turn.Bytes())
	return robin.FrameGRPC(resp.Bytes())
}

func TestHandleChatStreamRetriesBeforeFirstFrameEOF(t *testing.T) {
	var calls atomic.Int32
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/grpc")
		if n == 1 {
			// 첫 시도는 프레임·Grpc-Status 없이 조기 EOF
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(nil)),
			}, nil
		}
		hdr.Set("Grpc-Status", "0")
		frame := buildProcessQueryGRPCFrame("c_retry_1", "r_retry_1", "rc_retry_1", "재시도 성공 응답", "", true)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     hdr,
			Body:       io.NopCloser(bytes.NewReader(frame)),
		}, nil
	}), nil)

	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-RETRY"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"스크린샷 설명해줘"}`))
	rec := httptest.NewRecorder()
	srv.handleChatStream(rec, req)

	if calls.Load() != 2 {
		t.Fatalf("첫 프레임 전 조기 EOF는 정확히 1회 재시도(총 2회 호출)해야 함: got=%d", calls.Load())
	}
	br := bufio.NewReader(rec.Body)
	var doneChunk *proto.ChatStreamChunk
	for {
		ev, err := readNextSSEEvent(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("SSE 파싱 실패: %v", err)
		}
		if ev.Event == "error" {
			t.Fatalf("재시도 성공 기대, error 수신: %s", ev.Data)
		}
		if ev.Event == "done" {
			var ch proto.ChatStreamChunk
			if err := json.Unmarshal([]byte(ev.Data), &ch); err != nil {
				t.Fatalf("done 디코딩 실패: %v", err)
			}
			doneChunk = &ch
		}
	}
	if doneChunk == nil || doneChunk.Text != "재시도 성공 응답" || doneChunk.ConversationID != "c_retry_1" {
		t.Fatalf("재시도 복구 결과 불일치: %+v", doneChunk)
	}
}

func TestHandleChatStreamRecoversFromMidStreamEOFViaTurns(t *testing.T) {
	var pqCalls atomic.Int32
	var turnsCalls atomic.Int32
	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/grpc")
		switch req.URL.Path {
		case robin.PathProcessQuery:
			pqCalls.Add(1)
			// 첫 프레임은 정상 수신 후 두 번째 gRPC 프레임 헤더 도중 끊겨 io.ErrUnexpectedEOF 유발
			var broken bytes.Buffer
			broken.Write(buildProcessQueryGRPCFrame("c_rec_1", "r_rec_1", "rc_part", "부분 응답", "", false))
			broken.Write([]byte{0x00, 0x00, 0x00, 0x00, 0x20, 0x01, 0x02}) // 32바이트 예고 후 2바이트에서 절단
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(broken.Bytes())),
			}, nil
		case robin.PathListConversationTurns:
			turnsCalls.Add(1)
			hdr.Set("Grpc-Status", "0")
			frame := buildListTurnsResponseGRPCFrame("c_rec_1", "r_rec_1", "rc_final", "스크린샷 분석", "복구된 최종 답변")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(frame)),
			}, nil
		default:
			t.Fatalf("예상치 못한 RPC 호출: %s", req.URL.Path)
			return nil, nil
		}
	}), nil)

	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-REC"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	srv.eofRecoverDelay = time.Millisecond
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"스크린샷 분석"}`))
	rec := httptest.NewRecorder()
	srv.handleChatStream(rec, req)

	if pqCalls.Load() != 1 {
		t.Fatalf("첫 프레임 수신 후 EOF에서는 ProcessQuery를 중복 재전송하면 안 됨: got=%d", pqCalls.Load())
	}
	if turnsCalls.Load() != 1 {
		t.Fatalf("ListConversationTurns 복구 조회 1회 기대: got=%d", turnsCalls.Load())
	}

	br := bufio.NewReader(rec.Body)
	var doneChunk *proto.ChatStreamChunk
	for {
		ev, err := readNextSSEEvent(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("SSE 파싱 실패: %v", err)
		}
		if ev.Event == "error" {
			t.Fatalf("턴 복구 성공 기대, error 수신: %s", ev.Data)
		}
		if ev.Event == "done" {
			var ch proto.ChatStreamChunk
			if err := json.Unmarshal([]byte(ev.Data), &ch); err != nil {
				t.Fatalf("done 디코딩 실패: %v", err)
			}
			doneChunk = &ch
		}
	}
	if doneChunk == nil || doneChunk.Text != "복구된 최종 답변" || doneChunk.ResponseID != "rc_final" || !doneChunk.TreeCompleted {
		t.Fatalf("조기 EOF 턴 복구 결과 불일치: %+v", doneChunk)
	}
}

func TestSubagentsPersistenceAndFiltering(t *testing.T) {
	dir := t.TempDir()
	open := func() *WorkspaceStore {
		st := &WorkspaceStore{dir: dir, runningScheds: make(map[string]bool)}
		st.load()
		return st
	}

	st := open()
	st.RecordSubagents("c_parent", []proto.SubagentActivity{
		{ConversationID: "c_parent", Title: "Self"},
		{ConversationID: "c_sub_1", Title: "Subagent 1"},
		{ConversationID: "", Title: "Untitled"},
	})
	if st.IsSubagentConversation("c_parent") {
		t.Fatal("parent conversation must not be recorded as subagent")
	}
	if !st.IsSubagentConversation("c_sub_1") {
		t.Fatal("subagent conversation should be recorded")
	}
	st2 := open()
	if !st2.IsSubagentConversation("c_sub_1") {
		t.Fatal("subagent mapping should persist across reopen")
	}

	many := make([]proto.SubagentActivity, 0, maxStoredSubagents+10)
	for i := 0; i < maxStoredSubagents+10; i++ {
		many = append(many, proto.SubagentActivity{
			ConversationID: fmt.Sprintf("c_cap_%04d", i),
			Title:          "Worker",
		})
	}
	st.RecordSubagents("c_parent", many)
	if len(st.subagentParents) > maxStoredSubagents {
		t.Fatalf("subagentParents len=%d exceeds cap %d", len(st.subagentParents), maxStoredSubagents)
	}
	if !st.IsSubagentConversation(fmt.Sprintf("c_cap_%04d", maxStoredSubagents+9)) {
		t.Fatal("newest subagent should remain tracked after eviction")
	}

	subInner := proto.NewBuilder()
	subInner.AppendString(10, "Done")
	subInner.AppendInt32(14, 1)
	subMsg := proto.NewBuilder()
	subMsg.AppendString(1, "Worker")
	subMsg.AppendString(2, "c_sub_turn")
	subMsg.AppendMessage(3, subInner.Bytes())
	remy := proto.NewBuilder()
	remy.AppendMessage(11, subMsg.Bytes())
	status := proto.NewBuilder()
	status.AppendMessage(13, remy.Bytes())

	savedResp := proto.NewBuilder()
	savedResp.AppendMessage(5, status.Bytes())
	ids := proto.NewBuilder()
	ids.AppendString(1, "c_parent")
	ids.AppendString(2, "r_1")
	turn := proto.NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(4, savedResp.Bytes())
	turnsResp := proto.NewBuilder()
	turnsResp.AppendMessage(1, turn.Bytes())

	convParent := proto.NewBuilder()
	convParent.AppendString(1, "c_parent")
	convParent.AppendString(2, "Parent chat")
	convSub := proto.NewBuilder()
	convSub.AppendString(1, "c_sub_turn")
	convSub.AppendString(2, "Sub chat")
	listResp := proto.NewBuilder()
	listResp.AppendMessage(1, convParent.Bytes())
	listResp.AppendMessage(1, convSub.Bytes())

	cli := newTestRobinClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/grpc")
		hdr.Set("Grpc-Status", "0")
		var payload []byte
		switch req.URL.Path {
		case robin.PathListConversationTurns:
			payload = robin.FrameGRPC(turnsResp.Bytes())
		case robin.PathListConversations:
			payload = robin.FrameGRPC(listResp.Bytes())
		default:
			payload = robin.FrameGRPC(nil)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     hdr,
			Body:       io.NopCloser(bytes.NewReader(payload)),
		}, nil
	}), nil)

	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-SUB"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	srv.store = st2

	reqTurns := httptest.NewRequest(http.MethodGet, "/v1/conversations/c_parent/turns", nil)
	reqTurns.SetPathValue("id", "c_parent")
	recTurns := httptest.NewRecorder()
	srv.handleListTurns(recTurns, reqTurns)
	if recTurns.Code != http.StatusOK {
		t.Fatalf("handleListTurns failed: status=%d body=%s", recTurns.Code, recTurns.Body.String())
	}
	if !srv.store.IsSubagentConversation("c_sub_turn") {
		t.Fatal("handleListTurns should record subagent conversation id")
	}

	reqList := httptest.NewRequest(http.MethodGet, "/v1/conversations", nil)
	recList := httptest.NewRecorder()
	srv.handleListConversations(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("handleListConversations failed: status=%d body=%s", recList.Code, recList.Body.String())
	}
	var filtered proto.ListConversationsResult
	if err := json.Unmarshal(recList.Body.Bytes(), &filtered); err != nil {
		t.Fatalf("unmarshal filtered conversations failed: %v", err)
	}
	if len(filtered.Conversations) != 1 || filtered.Conversations[0].ConversationID != "c_parent" {
		t.Fatalf("expected only parent conversation, got=%+v", filtered.Conversations)
	}

	reqAll := httptest.NewRequest(http.MethodGet, "/v1/conversations?include_subagents=1", nil)
	recAll := httptest.NewRecorder()
	srv.handleListConversations(recAll, reqAll)
	if recAll.Code != http.StatusOK {
		t.Fatalf("handleListConversations include_subagents failed: status=%d body=%s", recAll.Code, recAll.Body.String())
	}
	var all proto.ListConversationsResult
	if err := json.Unmarshal(recAll.Body.Bytes(), &all); err != nil {
		t.Fatalf("unmarshal all conversations failed: %v", err)
	}
	if len(all.Conversations) != 2 {
		t.Fatalf("expected 2 conversations with include_subagents=1, got=%+v", all.Conversations)
	}
}

func TestMergeRecoveredTurnAuthoritativelyUpdatesAwaitingInput(t *testing.T) {
	base := &proto.ChatStreamChunk{
		Type:          "data",
		AwaitingInput: true,
		Text:          "partial",
	}
	completed := proto.ConversationTurn{
		ConversationID:    "c_1",
		RequestID:         "r_1",
		ResponseID:        "rc_1",
		ModelText:         "done",
		AwaitingInput:     false,
		CompletenessState: proto.CompletenessComplete,
	}
	got := mergeRecoveredTurn(base, "c_1", completed)
	if got.AwaitingInput {
		t.Fatalf("expected AwaitingInput=false after recovering completed turn")
	}

	paused := proto.ConversationTurn{
		ConversationID: "c_1",
		RequestID:      "r_2",
		ResponseID:     "rc_2",
		AwaitingInput:  true,
		ActionCards:    []proto.ActionCard{{ID: "card_1"}},
	}
	gotPaused := mergeRecoveredTurn(&proto.ChatStreamChunk{Type: "data"}, "c_1", paused)
	if !gotPaused.AwaitingInput || len(gotPaused.ActionCards) != 1 {
		t.Fatalf("expected AwaitingInput=true and 1 action card, got awaiting=%v cards=%d", gotPaused.AwaitingInput, len(gotPaused.ActionCards))
	}
}
