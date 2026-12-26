package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

// Server는 로컬 데스크톱 앱(Rust iced 등)과 CLI가 통신할 Unix 도메인 소켓 HTTP/SSE 서버다.
type Server struct {
	cfg        *config.Config
	robinCli   *robin.Client
	sockPath   string
	httpSrv    *http.Server
	store      *WorkspaceStore
	cards      *subagentCards
	remoteCtrl RemoteController

	avatarMu    sync.Mutex
	avatarBytes []byte
	avatarType  string
	avatarURL   string
	avatarSF    singleflightGroup[cachedImage]

	imgCache *imageCache
	imgSF    singleflightGroup[cachedImage]

	mediaMu      sync.Mutex
	mediaCache   []proto.AppArtifact
	mediaCacheAt time.Time
	mediaSF      singleflightGroup[[]proto.AppArtifact]

	notebooksCache   ttlCache[[]proto.RemoteNotebook]
	schedulesCache   ttlCache[[]proto.RemoteSchedule]
	recommendedCache ttlCache[[]proto.RecommendedSchedule]
	libraryCache     ttlCache[[]proto.AppArtifact]
	skillsCache      ttlCache[*proto.ListSkillsResult]
	importsCache     ttlCache[[]proto.ImportEntry]
	vegaTasksCache   ttlCache[*proto.ListVegaTasksResult]
	vegaRunsCache    ttlCache[*proto.ListVegaTaskRunsResult]

	baseCtxMu sync.RWMutex
	baseCtx   context.Context

	streamsMu     sync.Mutex
	nextStreamID  uint64
	activeStreams map[uint64]*activeChatStream

	// 테스트에서 조기 EOF 턴 복구 폴링 간격을 단축할 때 사용한다(0이면 기본 800ms).
	eofRecoverDelay time.Duration
	turnWait        turnWaitTiming

	detachedStreamLimit time.Duration
}

const defaultDetachedStreamLimit = time.Hour

type activeChatStream struct {
	convID string
	reqID  string
	cancel context.CancelFunc
}

func (s *Server) serverContext() context.Context {
	s.baseCtxMu.RLock()
	ctx := s.baseCtx
	s.baseCtxMu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (s *Server) registerChatStream(convID string, cancel context.CancelFunc) uint64 {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	s.nextStreamID++
	id := s.nextStreamID
	if s.activeStreams == nil {
		s.activeStreams = make(map[uint64]*activeChatStream)
	}
	s.activeStreams[id] = &activeChatStream{convID: strings.TrimSpace(convID), cancel: cancel}
	return id
}

func (s *Server) setChatStreamIDs(id uint64, convID, reqID string) {
	if id == 0 {
		return
	}
	convID = strings.TrimSpace(convID)
	reqID = strings.TrimSpace(reqID)
	if convID == "" && reqID == "" {
		return
	}
	s.streamsMu.Lock()
	if st, ok := s.activeStreams[id]; ok {
		if convID != "" && st.convID != convID {
			st.convID = convID
		}
		if reqID != "" && st.reqID != reqID {
			st.reqID = reqID
		}
	}
	s.streamsMu.Unlock()
}

func (s *Server) unregisterChatStream(id uint64) {
	if id == 0 {
		return
	}
	s.streamsMu.Lock()
	delete(s.activeStreams, id)
	s.streamsMu.Unlock()
}

func (s *Server) cancelChatStreams(convID, reqID string) {
	convID = strings.TrimSpace(convID)
	reqID = strings.TrimSpace(reqID)
	if convID == "" {
		return
	}
	s.streamsMu.Lock()
	var cancels []context.CancelFunc
	for _, st := range s.activeStreams {
		if st.convID != convID || st.cancel == nil {
			continue
		}
		if reqID != "" && st.reqID != "" && st.reqID != reqID {
			continue
		}
		cancels = append(cancels, st.cancel)
	}
	s.streamsMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func NewServer(cfg *config.Config, robinCli *robin.Client, sockPath string) *Server {
	s := &Server{
		cfg:           cfg,
		robinCli:      robinCli,
		sockPath:      sockPath,
		store:         newWorkspaceStore(),
		imgCache:      newImageCache(64<<20, 128, 10*time.Minute),
		activeStreams: make(map[uint64]*activeChatStream),
	}
	s.cards = newSubagentCards(s.store, s.latestTurn)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /v1/profile", s.handleGetProfile)
	mux.HandleFunc("GET /v1/profile/avatar", s.handleGetAvatar)
	mux.HandleFunc("GET /v1/usage", s.handleGetUsage)
	mux.HandleFunc("GET /v1/quota", s.handleCheckGeminiQuota)
	mux.HandleFunc("GET /v1/skills", s.handleListSkills)
	mux.HandleFunc("PATCH /v1/skills/{id}", s.handleSetSkillEnabled)
	mux.HandleFunc("GET /v1/imports", s.handleListImports)
	mux.HandleFunc("DELETE /v1/imports/{id}", s.handleDeleteImport)
	mux.HandleFunc("GET /v1/preferences", s.handleGetPreferences)
	mux.HandleFunc("PATCH /v1/preferences", s.handlePatchPreferences)
	mux.HandleFunc("GET /v1/models", s.handleGetModels)
	mux.HandleFunc("GET /v1/bots", s.handleListBots)
	mux.HandleFunc("GET /v1/devices", s.handleListDevices)
	mux.HandleFunc("GET /v1/remote/status", s.handleGetRemoteStatus)
	mux.HandleFunc("GET /v1/remote/events", s.handleRemoteEvents)
	mux.HandleFunc("POST /v1/remote/toggle", s.handleToggleRemote)
	mux.HandleFunc("POST /v1/remote/register", s.handleRegisterRemote)
	mux.HandleFunc("POST /v1/remote/sessions/ensure", s.handleEnsureRemoteSession)
	mux.HandleFunc("POST /v1/remote/folders", s.handleAddRemoteFolder)
	mux.HandleFunc("DELETE /v1/remote/folders", s.handleRemoveRemoteFolder)
	mux.HandleFunc("GET /v1/computer-use", s.handleGetComputerUse)
	mux.HandleFunc("PATCH /v1/computer-use", s.handlePatchComputerUse)
	mux.HandleFunc("PUT /v1/computer-use/live-key", s.handleSetLiveKey)
	mux.HandleFunc("DELETE /v1/computer-use/live-key", s.handleClearLiveKey)
	mux.HandleFunc("PUT /v1/computer-use/chrome-key", s.handleSetChromeKey)
	mux.HandleFunc("DELETE /v1/computer-use/chrome-key", s.handleClearChromeKey)
	mux.HandleFunc("GET /v1/computer-use/apps", s.handleListComputerUseApps)
	mux.HandleFunc("POST /v1/computer-use/consent", s.handleComputerUseConsent)
	mux.HandleFunc("POST /v1/computer-use/control", s.handleComputerUseControl)
	mux.HandleFunc("GET /v1/conversations", s.handleListConversations)
	mux.HandleFunc("GET /v1/conversations/search", s.handleSearchConversations)
	mux.HandleFunc("POST /v1/conversations/batch-pin", s.handleBatchPinConversations)
	mux.HandleFunc("GET /v1/conversations/{id}/turns", s.handleListTurns)
	mux.HandleFunc("POST /v1/conversations/{id}/share", s.handleShareConversation)
	mux.HandleFunc("POST /v1/conversations/{id}/branch", s.handleBranchConversation)
	mux.HandleFunc("PATCH /v1/conversations/{id}", s.handleRenameConversation)
	mux.HandleFunc("DELETE /v1/conversations/{id}", s.handleDeleteConversation)
	mux.HandleFunc("POST /v1/feedback", s.handleFeedback)
	mux.HandleFunc("GET /v1/notebooks", s.handleListNotebooks)
	mux.HandleFunc("POST /v1/notebooks", s.handleUpsertNotebook)
	mux.HandleFunc("POST /v1/notebooks/{id}/conversations", s.handleAddNotebookConversation)
	mux.HandleFunc("DELETE /v1/notebooks/{id}", s.handleDeleteNotebook)
	mux.HandleFunc("GET /v1/schedules", s.handleListSchedules)
	mux.HandleFunc("POST /v1/schedules", s.handleCreateSchedule)
	mux.HandleFunc("POST /v1/schedules/recommended", s.handleAddRecommendedSchedule)
	mux.HandleFunc("PATCH /v1/schedules/{id}", s.handlePatchSchedule)
	mux.HandleFunc("DELETE /v1/schedules/{id}", s.handleDeleteSchedule)
	mux.HandleFunc("POST /v1/schedules/{id}/run", s.handleRunScheduleNow)
	mux.HandleFunc("GET /v1/library", s.handleListLibrary)
	mux.HandleFunc("GET /v1/library/image", s.handleProxyLibraryImage)
	mux.HandleFunc("GET /v1/agent/monothread", s.handleGetAgentMonothread)
	mux.HandleFunc("GET /v1/agent/tasks", s.handleListAgentTasks)
	mux.HandleFunc("GET /v1/agent/runs", s.handleListAgentRuns)
	mux.HandleFunc("GET /v1/agent/runs/{id}", s.handleGetAgentRun)
	mux.HandleFunc("POST /v1/agent/task-action", s.handleApplyAgentTaskAction)
	mux.HandleFunc("POST /v1/chat/stream", s.handleChatStream)
	mux.HandleFunc("POST /v1/chat/abort", s.handleChatAbort)

	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

// Serve는 Unix 도메인 소켓을 바인딩하고 ctx가 취소될 때까지 요청을 처리한다.
func (s *Server) Serve(ctx context.Context) error {
	s.baseCtxMu.Lock()
	s.baseCtx = ctx
	s.baseCtxMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.sockPath), 0o700); err != nil {
		return fmt.Errorf("소켓 디렉터리 생성 실패: %w", err)
	}
	if conn, dialErr := net.DialTimeout("unix", s.sockPath, 300*time.Millisecond); dialErr == nil {
		_ = conn.Close()
		return fmt.Errorf("로컬 소켓(%s)이 이미 실행 중인 데몬에서 사용 중입니다", s.sockPath)
	}
	if err := os.Remove(s.sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("기존 소켓 파일 제거 실패 (%s): %w", s.sockPath, err)
	}

	ln, err := net.Listen("unix", s.sockPath)
	if err != nil {
		return fmt.Errorf("로컬 소켓 바인딩 실패 (%s): %w", s.sockPath, err)
	}
	if err := os.Chmod(s.sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(s.sockPath)
		return fmt.Errorf("로컬 소켓 권한 설정 실패 (%s): %w", s.sockPath, err)
	}

	go s.store.RunScheduler(ctx, s.robinCli)

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.httpSrv.Shutdown(shutCtx)
		_ = os.Remove(s.sockPath)
	}()

	fmt.Printf("[localapi] 로컬 IPC 소켓 서버 시작: %s\n", s.sockPath)
	err = s.httpSrv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

const maxJSONBodyBytes = 2 << 20 // 2MB

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	return json.NewDecoder(r.Body).Decode(dst)
}

func writeDecodeError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("요청 본문이 최대 크기(%d바이트)를 초과했습니다", maxJSONBodyBytes))
		return
	}
	writeError(w, http.StatusBadRequest, err)
}

func (s *Server) requireRobinClient(w http.ResponseWriter) bool {
	if s.robinCli == nil {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("원격 Gemini 클라이언트가 초기화되지 않았습니다"))
		return false
	}
	return true
}

func (s *Server) RecordSubagent(parentConvID, childConvID, title string) {
	if s == nil || s.store == nil {
		return
	}
	childConvID = strings.TrimSpace(childConvID)
	if childConvID == "" {
		return
	}
	s.store.RecordSubagents(parentConvID, []proto.SubagentActivity{{
		ConversationID: childConvID,
		Title:          title,
	}})
}

func (s *Server) IsSubagentConversation(convID string) bool {
	if s == nil || s.store == nil {
		return false
	}
	return s.store.IsSubagentConversation(convID)
}

func sanitizeImageContentType(ct string) string {
	mediaType := strings.TrimSpace(ct)
	if idx := strings.Index(mediaType, ";"); idx >= 0 {
		mediaType = strings.TrimSpace(mediaType[:idx])
	}
	lower := strings.ToLower(mediaType)
	if !strings.HasPrefix(lower, "image/") || lower == "image/svg+xml" {
		return "application/octet-stream"
	}
	return mediaType
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"device_id":   s.cfg.DeviceID,
		"device_name": s.cfg.DeviceName,
		"socket":      s.sockPath,
	})
}

func (s *Server) handleGetProfile(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	prof, err := s.robinCli.GetUserProfile(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, prof)
}

func (s *Server) handleGetAvatar(w http.ResponseWriter, r *http.Request) {
	s.avatarMu.Lock()
	cached := s.avatarBytes
	ct := s.avatarType
	s.avatarMu.Unlock()

	if len(cached) == 0 {
		if s.robinCli == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		img, err := s.avatarSF.Do(r.Context(), "avatar", func(ctx context.Context) (cachedImage, error) {
			prof, err := s.robinCli.GetUserProfile(ctx)
			if err != nil {
				return cachedImage{}, err
			}
			if prof.Picture == "" {
				return cachedImage{}, os.ErrNotExist
			}
			data, contentType, err := s.robinCli.FetchAvatarBytes(ctx, prof.Picture)
			if err != nil {
				return cachedImage{}, err
			}
			contentType = sanitizeImageContentType(contentType)
			s.avatarMu.Lock()
			s.avatarBytes = data
			s.avatarType = contentType
			s.avatarURL = prof.Picture
			s.avatarMu.Unlock()
			return cachedImage{data: data, contentType: contentType}, nil
		})
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				w.WriteHeader(http.StatusNotFound)
			} else {
				w.WriteHeader(http.StatusBadGateway)
			}
			return
		}
		cached = img.data
		ct = img.contentType
	}
	w.Header().Set("Content-Type", sanitizeImageContentType(ct))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(cached)
}

func (s *Server) handleGetModels(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	res, err := s.robinCli.GetUserStatus(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListBots(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	bots, err := s.robinCli.ListBots(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bots": bots})
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	devices, err := s.robinCli.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devices})
}

func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	pageSize := int32(50)
	if ps := r.URL.Query().Get("page_size"); ps != "" {
		if n, err := strconv.Atoi(ps); err == nil && n > 0 && n <= 100 {
			pageSize = int32(n)
		}
	}
	pageToken := strings.TrimSpace(r.URL.Query().Get("page_token"))
	var (
		res *proto.ListConversationsResult
		err error
	)
	if pageToken != "" {
		res, err = s.robinCli.ListConversationsWithFilter(r.Context(), pageSize, pageToken, proto.ListConversationsFilter{IncludeProjects: true})
	} else {
		res, err = s.robinCli.ListAllConversations(r.Context(), pageSize)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	// 첫 대화 목록 로드 시 백그라운드로 미디어 캐시를 예열해 대화 클릭 시 동기 블로킹을 줄인다.
	s.warmMediaCacheAsync()
	if r.URL.Query().Get("include_subagents") != "1" {
		filtered := res.Conversations[:0]
		for _, c := range res.Conversations {
			if !s.store.IsSubagentConversation(c.ConversationID) {
				filtered = append(filtered, c)
			}
		}
		res.Conversations = filtered
	}
	prefs := s.store.GetPreferences()
	if len(prefs.UnreadOverrides) > 0 {
		for i := range res.Conversations {
			if ov, ok := prefs.UnreadOverrides[res.Conversations[i].ConversationID]; ok {
				res.Conversations[i].HasUnread = ov
			}
		}
	}
	if s.remoteCtrl != nil {
		if running := s.remoteCtrl.RemoteStatus().RunningSessions; len(running) > 0 {
			runningSet := make(map[string]struct{}, len(running))
			for _, id := range running {
				runningSet[id] = struct{}{}
			}
			for i := range res.Conversations {
				if _, ok := runningSet[res.Conversations[i].ConversationID]; ok {
					res.Conversations[i].InProgress = true
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetUsage(w http.ResponseWriter, r *http.Request) {
	if s.robinCli == nil {
		writeJSON(w, http.StatusOK, &proto.UsageInfo{Buckets: []proto.UsageBucket{}})
		return
	}
	info, err := s.robinCli.GetUsageInfo(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleGetPreferences(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.store.GetPreferences())
}

func (s *Server) handlePatchPreferences(w http.ResponseWriter, r *http.Request) {
	var patch map[string]any
	if err := decodeJSONBody(w, r, &patch); err != nil {
		writeDecodeError(w, err)
		return
	}
	updated, err := s.store.PatchPreferences(patch)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleSearchConversations(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"hits": []proto.SearchConversationHit{}})
		return
	}
	if !s.requireRobinClient(w) {
		return
	}
	hits, err := s.robinCli.SearchConversations(r.Context(), q, 25)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits})
}

func (s *Server) handleListNotebooks(w http.ResponseWriter, r *http.Request) {
	prefs := s.store.GetPreferences()
	merged := make([]Notebook, 0)
	seen := map[string]bool{}

	if s.robinCli != nil {
		if remotes, err := s.notebooksCache.GetOrDo(r.Context(), 15*time.Second, s.robinCli.ListGeminiNotebooks); err == nil {
			for _, rn := range remotes {
				nb := Notebook{
					ID:              rn.ID,
					Title:           rn.Title,
					SourceCount:     rn.SourceCount,
					IsRemote:        true,
					ConversationIDs: prefs.NotebookLinks[rn.ID],
					UpdatedAtUnix:   rn.UpdatedAtUnix,
				}
				merged = append(merged, nb)
				seen[rn.ID] = true
			}
		}
	}
	for _, local := range s.store.ListNotebooks() {
		if seen[local.ID] {
			continue
		}
		if local.SourceCount == 0 {
			local.SourceCount = len(local.Sources)
		}
		if len(local.ConversationIDs) == 0 {
			local.ConversationIDs = prefs.NotebookLinks[local.ID]
		}
		merged = append(merged, local)
	}
	writeJSON(w, http.StatusOK, map[string]any{"notebooks": merged})
}

func (s *Server) handleUpsertNotebook(w http.ResponseWriter, r *http.Request) {
	var nb Notebook
	if err := decodeJSONBody(w, r, &nb); err != nil {
		writeDecodeError(w, err)
		return
	}
	if nb.ID == "" && s.robinCli != nil && nb.Title != "" {
		if createdRemote, err := s.robinCli.CreateGbhNotebook(r.Context(), nb.Title); err == nil && createdRemote != nil && createdRemote.ID != "" {
			nb.ID = createdRemote.ID
			nb.IsRemote = true
			s.notebooksCache.Invalidate()
		}
	}
	nb.SourceCount = len(nb.Sources)
	saved, err := s.store.UpsertNotebook(nb)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.notebooksCache.Invalidate()
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleAddNotebookConversation(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		ConversationID string `json:"conversation_id"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if id == "" || strings.TrimSpace(req.ConversationID) == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("notebook id와 conversation_id가 필요합니다"))
		return
	}
	if err := s.store.AddConversationToNotebook(id, strings.TrimSpace(req.ConversationID)); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteNotebook(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("id가 필요합니다"))
		return
	}
	if err := s.store.DeleteNotebook(id); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.notebooksCache.Invalidate()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	var (
		wg          sync.WaitGroup
		remoteList  []proto.RemoteSchedule
		recommended []proto.RecommendedSchedule
	)
	if s.robinCli != nil {
		wg.Add(2)
		go func() {
			defer wg.Done()
			remoteList, _ = s.schedulesCache.GetOrDo(r.Context(), 15*time.Second, s.robinCli.ListRemySchedules)
		}()
		go func() {
			defer wg.Done()
			recommended, _ = s.recommendedCache.GetOrDo(r.Context(), 60*time.Second, s.robinCli.ListRecommendedSchedules)
		}()
		wg.Wait()
	}

	merged := make([]ScheduledTask, 0, len(remoteList)+8)
	seen := map[string]bool{}
	for _, rs := range remoteList {
		merged = append(merged, ScheduledTask{
			ID:                 rs.ID,
			Title:              rs.Title,
			Prompt:             rs.Prompt,
			ScheduleType:       rs.ScheduleType,
			TimeOfDay:          rs.TimeOfDay,
			ScheduleDesc:       rs.ScheduleDesc,
			IsRemote:           true,
			Enabled:            rs.Enabled,
			LastRunUnix:        rs.LastRunUnix,
			LastConversationID: rs.LastConversationID,
			LastStatus:         "서버 예약",
		})
		seen[rs.ID] = true
	}
	for _, local := range s.store.ListSchedules() {
		if seen[local.ID] {
			continue
		}
		merged = append(merged, local)
	}
	if recommended == nil {
		recommended = []proto.RecommendedSchedule{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"schedules":   merged,
		"recommended": recommended,
	})
}

func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	var task ScheduledTask
	if err := decodeJSONBody(w, r, &task); err != nil {
		writeDecodeError(w, err)
		return
	}
	if strings.TrimSpace(task.Prompt) == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("프롬프트가 비어 있습니다"))
		return
	}
	created, err := s.store.CreateSchedule(task)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, created)
}

func (s *Server) handleAddRecommendedSchedule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Prompt      string `json:"prompt"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if s.robinCli != nil && strings.TrimSpace(req.ID) != "" {
		if err := s.robinCli.AddRecommendedSchedule(r.Context(), req.ID); err == nil {
			s.schedulesCache.Invalidate()
			s.recommendedCache.Invalidate()
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "remote": true})
			return
		}
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(req.Description)
	}
	if prompt == "" {
		prompt = strings.TrimSpace(req.Title)
	}
	created, err := s.store.CreateSchedule(ScheduledTask{
		Title:        strings.TrimSpace(req.Title),
		Prompt:       prompt,
		ScheduleType: "daily",
		TimeOfDay:    "09:00",
		ScheduleDesc: "매일 오전 9:00에",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "remote": false, "schedule": created})
}

func (s *Server) handlePatchSchedule(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if req.Enabled == nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("enabled 값이 필요합니다"))
		return
	}
	updated, err := s.store.SetScheduleEnabled(id, *req.Enabled)
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if _, ok := s.store.GetSchedule(id); ok {
		if err := s.store.DeleteSchedule(id); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if s.robinCli != nil && id != "" {
		if err := s.robinCli.DeleteRemySchedule(r.Context(), id); err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		s.schedulesCache.Invalidate()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRunScheduleNow(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	task, ok := s.store.GetSchedule(id)
	if !ok {
		if s.robinCli != nil && id != "" {
			if err := s.robinCli.ExecuteRemySchedule(r.Context(), id); err == nil {
				s.schedulesCache.Invalidate()
				writeJSON(w, http.StatusOK, map[string]any{
					"ok":     true,
					"remote": true,
				})
				return
			}
			// 원격 실행 RPC가 실패하면 프롬프트로 직접 스트림 실행 시도
			if remotes, err := s.robinCli.ListRemySchedules(r.Context()); err == nil {
				for _, rs := range remotes {
					if rs.ID == id && strings.TrimSpace(rs.Prompt) != "" {
						final, serr := s.robinCli.StreamQuery(r.Context(), proto.ChatQueryParams{
							Text: rs.Prompt,
						}, nil)
						if serr != nil {
							writeError(w, http.StatusBadGateway, serr)
							return
						}
						writeJSON(w, http.StatusOK, map[string]any{
							"ok":              true,
							"conversation_id": final.ConversationID,
							"title":           final.Title,
							"excerpt":         final.Text,
						})
						return
					}
				}
			}
		}
		writeError(w, http.StatusNotFound, fmt.Errorf("예약 작업을 찾을 수 없습니다"))
		return
	}
	if !s.requireRobinClient(w) {
		return
	}
	final, err := s.robinCli.StreamQuery(r.Context(), proto.ChatQueryParams{
		Text: task.Prompt,
	}, nil)
	if err != nil {
		s.store.RecordScheduleRun(id, "", "오류: "+err.Error(), "", false)
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.store.RecordScheduleRun(id, final.ConversationID, "완료", final.Text, false)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"conversation_id": final.ConversationID,
		"title":           final.Title,
		"excerpt":         final.Text,
	})
}

func (s *Server) handleListLibrary(w http.ResponseWriter, r *http.Request) {
	items := make([]LibraryEntry, 0)
	if s.robinCli != nil {
		if arts, err := s.libraryCache.GetOrDo(r.Context(), 20*time.Second, func(ctx context.Context) ([]proto.AppArtifact, error) {
			return s.robinCli.ListGeminiAppArtifacts(ctx, 24)
		}); err == nil {
			for _, a := range arts {
				items = append(items, LibraryEntry{
					ID:             a.ID,
					Kind:           a.Kind,
					Title:          a.Title,
					URL:            a.URL,
					ContentPreview: a.ContentPreview,
					Preview:        a.ContentPreview,
					IsRemote:       true,
					ConversationID: a.ConversationID,
					CreatedAtUnix:  a.CreatedAtUnix,
				})
			}
		}
	}
	items = append(items, s.store.ListLibrary()...)
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleProxyLibraryImage(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if s.imgCache != nil {
		if data, ct, ok := s.imgCache.Get(rawURL); ok {
			w.Header().Set("Content-Type", sanitizeImageContentType(ct))
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "private, max-age=300")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		}
	}
	if s.robinCli == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	img, err := s.imgSF.Do(r.Context(), rawURL, func(ctx context.Context) (cachedImage, error) {
		data, ct, err := s.robinCli.FetchRemoteImageBytes(ctx, rawURL)
		if err != nil {
			return cachedImage{}, err
		}
		ct = sanitizeImageContentType(ct)
		if s.imgCache != nil {
			s.imgCache.Put(rawURL, data, ct)
		}
		return cachedImage{data: data, contentType: ct}, nil
	})
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", sanitizeImageContentType(img.contentType))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(img.data)
}

func (s *Server) handleShareConversation(w http.ResponseWriter, r *http.Request) {
	convID := strings.TrimSpace(r.PathValue("id"))
	if convID == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("conversation_id가 비어 있습니다"))
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeDecodeError(w, err)
			return
		}
	}

	if s.robinCli != nil {
		if shareURL, err := s.robinCli.CreateSharedConversation(r.Context(), convID, req.Title); err == nil && shareURL != "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": shareURL, "remote": true})
			return
		}
	}
	// 원격 공유 RPC가 지원되지 않는 대화(예: 임시/로컬)는 웹 링크 폴백 제공
	cleanID := strings.TrimPrefix(convID, "c_")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"url":    "https://gemini.google.com/app/" + cleanID,
		"remote": false,
	})
}

func (s *Server) handleFeedback(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ConversationID string `json:"conversation_id"`
		RequestID      string `json:"request_id"`
		ResponseID     string `json:"response_id"`
		Positive       bool   `json:"positive"`
		Comment        string `json:"comment"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if strings.TrimSpace(req.ConversationID) == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("conversation_id가 필요합니다"))
		return
	}
	if s.robinCli != nil {
		if err := s.robinCli.WriteFeedback(r.Context(), req.ConversationID, req.RequestID, req.ResponseID, req.Positive, req.Comment); err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "remote": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "remote": false})
}

func (s *Server) handleListTurns(w http.ResponseWriter, r *http.Request) {
	convID := strings.TrimSpace(r.PathValue("id"))
	if convID == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("conversation_id가 비어 있습니다"))
		return
	}
	if !s.requireRobinClient(w) {
		return
	}
	pageSize := int32(50)
	if ps := r.URL.Query().Get("page_size"); ps != "" {
		if n, err := strconv.Atoi(ps); err == nil && n > 0 && n <= 100 {
			pageSize = int32(n)
		}
	}
	pageToken := r.URL.Query().Get("page_token")
	res, err := s.robinCli.ListConversationTurns(r.Context(), convID, pageSize, pageToken)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.enrichGeneratedImages(r.Context(), convID, res.Turns)
	s.store.AttachAskQuestions(convID, res.Turns)
	s.attachSubagents(convID, res.Turns)
	s.annotateSavedTurns(convID, res.Turns)
	writeJSON(w, http.StatusOK, res)
}

// annotateSavedTurns는 저장된 턴에서 이 PC에 도착하지 않은 도구 호출을 표시한다.
// 진행 중이거나, 사용자가 멈췄거나, 사용자의 답을 기다리는 턴에는 아직 보내지 않은 호출이 남아 있을 수 있어 건너뛴다.
func (s *Server) annotateSavedTurns(convID string, turns []proto.ConversationTurn) {
	if s.remoteCtrl == nil {
		return
	}
	for i := range turns {
		t := &turns[i]
		if len(t.ToolActivities) == 0 || t.CompletenessState == proto.CompletenessPartial || t.Aborted || t.AwaitingInput {
			continue
		}
		var next int64
		for j := range turns {
			if at := turns[j].TimestampUnix; at > t.TimestampUnix && (next == 0 || at < next) {
				next = at
			}
		}
		s.remoteCtrl.AnnotateToolActivities(ToolTurn{
			ConversationID: convID,
			DeviceID:       t.TargetDeviceID,
			StartedUnix:    t.TimestampUnix,
			NextUnix:       next,
		}, t.ToolActivities)
	}
}

// invalidateMediaCache는 새 이미지·미디어가 생성되었을 때 미디어 캐시의 신선도 타임스탬프를 즉시 무효화한다.
func (s *Server) invalidateMediaCache() {
	s.mediaMu.Lock()
	s.mediaCacheAt = time.Time{}
	s.mediaMu.Unlock()
}

// warmMediaCacheAsync는 미디어 캐시가 비어 있거나 TTL 만료 상태일 때 백그라운드로 비동기 갱신한다.
func (s *Server) warmMediaCacheAsync() {
	if s.robinCli == nil {
		return
	}
	const ttl = 30 * time.Second
	s.mediaMu.Lock()
	fresh := !s.mediaCacheAt.IsZero() && time.Since(s.mediaCacheAt) < ttl
	s.mediaMu.Unlock()
	if fresh {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.getCachedMediaArtifacts(ctx, false)
	}()
}

// getCachedMediaArtifacts는 생성 이미지 아티팩트 목록을 30초 TTL로 캐시하고 동시 요청을 singleflight로 병합한다.
func (s *Server) getCachedMediaArtifacts(ctx context.Context, forceRefresh bool) []proto.AppArtifact {
	const ttl = 30 * time.Second
	s.mediaMu.Lock()
	if !forceRefresh && !s.mediaCacheAt.IsZero() && time.Since(s.mediaCacheAt) < ttl {
		cached := s.mediaCache
		s.mediaMu.Unlock()
		return cached
	}
	s.mediaMu.Unlock()

	media, err := s.mediaSF.Do(ctx, "media_artifacts", func(runCtx context.Context) ([]proto.AppArtifact, error) {
		fetched, err := s.robinCli.ListGeminiMediaArtifacts(runCtx, 80)
		if err != nil {
			return nil, err
		}
		s.mediaMu.Lock()
		s.mediaCache = fetched
		s.mediaCacheAt = time.Now()
		s.mediaMu.Unlock()
		return fetched, nil
	})
	if err != nil {
		s.mediaMu.Lock()
		fallback := s.mediaCache
		s.mediaMu.Unlock()
		return fallback
	}
	return media
}

// enrichGeneratedImages는 서버 미디어 아티팩트의 실제 생성 이미지 URL을 해당 대화 턴에 매칭해 채운다.
// 플레이스홀더(`image_generation_content/`)가 없는 생성 이미지 턴도 ResponseID/RequestID 정확 매칭으로 복구하되,
// 일반 텍스트 대화 클릭 시에는 stale-while-revalidate 방식으로 동기 블로킹을 피한다.
func (s *Server) enrichGeneratedImages(ctx context.Context, convID string, turns []proto.ConversationTurn) {
	if s.robinCli == nil || len(turns) == 0 {
		return
	}
	hasPlaceholder := false
	for i := range turns {
		if strings.Contains(turns[i].ModelText, "googleusercontent.com/image_generation_content/") {
			hasPlaceholder = true
			break
		}
	}

	var media []proto.AppArtifact
	if hasPlaceholder {
		media = s.getCachedMediaArtifacts(ctx, false)
	} else {
		const ttl = 30 * time.Second
		s.mediaMu.Lock()
		cached := s.mediaCache
		stale := s.mediaCacheAt.IsZero() || time.Since(s.mediaCacheAt) >= ttl
		s.mediaMu.Unlock()
		if stale {
			s.warmMediaCacheAsync()
		}
		media = cached
	}
	filterConv := func(all []proto.AppArtifact) []proto.AppArtifact {
		var out []proto.AppArtifact
		for _, m := range all {
			if m.ConversationID == convID && m.URL != "" {
				out = append(out, m)
			}
		}
		return out
	}

	convMedia := filterConv(media)
	// 플레이스홀더가 있는데 캐시에 해당 대화의 미디어가 없으면 1회 강제 갱신(방금 생성된 이미지 대응)
	if len(convMedia) == 0 && hasPlaceholder {
		media = s.getCachedMediaArtifacts(ctx, true)
		convMedia = filterConv(media)
	}
	if len(convMedia) == 0 {
		return
	}

	// 오래된 생성 순서대로 정렬해 다중 이미지 턴에서 플레이스홀더 순번과 맞춘다.
	for i := 0; i < len(convMedia)-1; i++ {
		for j := i + 1; j < len(convMedia); j++ {
			if convMedia[j].CreatedAtUnix < convMedia[i].CreatedAtUnix {
				convMedia[i], convMedia[j] = convMedia[j], convMedia[i]
			}
		}
	}

	used := make([]bool, len(convMedia))
	// 1차: ResponseID / RequestID 정확 매칭 (플레이스홀더 유무와 무관하게 매칭)
	for i := range turns {
		t := &turns[i]
		for mi, m := range convMedia {
			if used[mi] {
				continue
			}
			if (m.ResponseID != "" && m.ResponseID == t.ResponseID) ||
				(m.RequestID != "" && m.RequestID == t.RequestID) {
				t.GeneratedImages = append(t.GeneratedImages, proto.GeneratedImage{
					URL:   m.URL,
					Title: m.Title,
				})
				used[mi] = true
			}
		}
	}
	// 2차: ID가 일치하지 않은 남은 플레이스홀더 턴은 생성 시각 근접 매칭(±180초)
	// 한 턴이 플레이스홀더 개수를 초과해 인접 턴의 이미지까지 흡수하지 않도록 상한을 둔다.
	for i := range turns {
		t := &turns[i]
		needed := strings.Count(t.ModelText, "googleusercontent.com/image_generation_content/")
		if len(t.GeneratedImages) > 0 || needed == 0 {
			continue
		}
		for mi, m := range convMedia {
			if used[mi] {
				continue
			}
			diff := m.CreatedAtUnix - t.TimestampUnix
			if diff < 0 {
				diff = -diff
			}
			if diff <= 180 || len(convMedia) == 1 {
				t.GeneratedImages = append(t.GeneratedImages, proto.GeneratedImage{
					URL:   m.URL,
					Title: m.Title,
				})
				used[mi] = true
				if len(t.GeneratedImages) >= needed {
					break
				}
			}
		}
	}
}

func (s *Server) handleRenameConversation(w http.ResponseWriter, r *http.Request) {
	convID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Title  string `json:"title"`
		Pinned *bool  `json:"pinned"`
		Unread *bool  `json:"unread"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if convID == "" || (strings.TrimSpace(req.Title) == "" && req.Pinned == nil && req.Unread == nil) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("conversation_id와 title, pinned 또는 unread가 필요합니다"))
		return
	}
	if strings.TrimSpace(req.Title) != "" {
		if !s.requireRobinClient(w) {
			return
		}
		if err := s.robinCli.RenameConversation(r.Context(), convID, req.Title); err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
	}
	if req.Pinned != nil {
		if !s.requireRobinClient(w) {
			return
		}
		if err := s.robinCli.PinConversation(r.Context(), convID, *req.Pinned); err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
	}
	if req.Unread != nil {
		_ = s.store.SetUnreadOverride(convID, *req.Unread)
		if s.robinCli != nil {
			_ = s.robinCli.MarkConversationUnread(r.Context(), convID, *req.Unread)
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	convID := strings.TrimSpace(r.PathValue("id"))
	if convID == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("conversation_id가 비어 있습니다"))
		return
	}
	if !s.requireRobinClient(w) {
		return
	}
	s.cancelChatStreams(convID, "")
	if err := s.robinCli.DeleteConversation(r.Context(), convID); err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.store.DeleteAskQuestions(convID)
	go s.deleteLocalSubagents(r.Context(), convID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleChatAbort(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ConversationID string `json:"conversation_id"`
		RequestID      string `json:"request_id"`
		Temporary      bool   `json:"temporary"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if req.ConversationID == "" || req.RequestID == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("conversation_id와 request_id가 필요합니다"))
		return
	}
	if !s.requireRobinClient(w) {
		return
	}
	// 서버는 임시 대화의 중단 요청에 성공이라고 답하고도 하던 일을 계속한다. 그래서 이 PC의 도구부터 끊고,
	// 서버가 정말 멈추는 보통 대화만 다시 받는다. 그래야 휴대폰에서 이어 쓴 질문이 막히지 않는다.
	// 부모와 도우미는 함께 멈춘다. 한쪽이 실패해도 다른 쪽은 멈춰야 한다.
	s.cancelChatStreams(req.ConversationID, req.RequestID)
	var wg sync.WaitGroup
	var helperErr error
	if s.remoteCtrl != nil {
		s.remoteCtrl.StopConversation(req.ConversationID)
		wg.Go(func() { helperErr = s.remoteCtrl.StopLocalAgents(r.Context(), req.ConversationID) })
	}
	err := s.robinCli.AbortGeneration(r.Context(), req.ConversationID, req.RequestID)
	wg.Wait()
	if s.remoteCtrl != nil && err == nil && !req.Temporary {
		s.remoteCtrl.ResumeConversation(req.ConversationID)
	}
	if err := errors.Join(err, helperErr); err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// startSSE는 이벤트 스트림을 열고 이벤트 하나를 보내는 함수를 돌려준다. 그 함수는 여러 고루틴에서 불러도 된다.
func startSSE(w http.ResponseWriter) (func(event string, payload any) error, bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("스트리밍 플러시를 지원하지 않습니다"))
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	var mu sync.Mutex
	return func(event string, payload any) error {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return err
		}
		// Flusher.Flush는 오류를 버린다. 이미 끊긴 앱에 보낸 것을 받은 것으로 세지 않도록 오류를 본다.
		return http.NewResponseController(w).Flush()
	}, true
}

func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request) {
	var params proto.ChatQueryParams
	if err := decodeJSONBody(w, r, &params); err != nil {
		writeDecodeError(w, err)
		return
	}
	if strings.TrimSpace(params.Text) == "" && len(params.FilePaths) == 0 && len(params.Attachments) == 0 {
		writeError(w, http.StatusBadRequest, fmt.Errorf("text 또는 첨부 파일이 필요합니다"))
		return
	}
	if params.FastComputerUse {
		s.streamFastComputerUse(w, r, params)
		return
	}
	if !s.requireRobinClient(w) {
		return
	}

	writeSSE, ok := startSSE(w)
	if !ok {
		return
	}

	// Monothread(agent_direct_message) 요청은 에이전트 모드로 취급하고,
	// 대상 기기가 비어 있으면 원격 제어가 활성화된 로컬 PC를 기본 대상으로 연결한다.
	if params.AgentDirectMessage {
		params.AgentTask = true
		if strings.TrimSpace(params.TargetDeviceID) == "" &&
			s.cfg.IsRemoteEnabled() &&
			strings.TrimSpace(s.cfg.DeviceID) != "" {
			params.TargetDeviceID = s.cfg.DeviceID
			if strings.TrimSpace(params.TargetDeviceName) == "" {
				params.TargetDeviceName = s.cfg.DeviceName
			}
		}
	}

	// 이 PC를 대상으로 한 에이전트 작업이면 로컬 세션 모드(TargetIsLocalSession=true)로 전환하고
	// Punctual 깨우기 대신 데몬의 ExecuteRemoteTools 스트림을 선제 연결한다.
	proactiveLocal := false
	proactiveStarted := false
	if params.AgentTask && s.remoteCtrl != nil && s.cfg.IsRemoteEnabled() &&
		os.Getenv("GEMINI_DISABLE_LOCAL_SESSION") != "1" &&
		strings.EqualFold(strings.TrimSpace(params.TargetDeviceID), strings.TrimSpace(s.cfg.DeviceID)) {
		if cid := strings.TrimSpace(params.ConversationID); cid != "" {
			if s.remoteCtrl.EnsureProactiveSession(cid) {
				params.TargetIsLocalSession = true
				params.TargetDeliveryToken = ""
				proactiveLocal = true
				proactiveStarted = true
			}
		} else {
			params.TargetIsLocalSession = true
			params.TargetDeliveryToken = ""
			proactiveLocal = true
		}
	}

	var sseMu sync.Mutex
	sseClosed := false
	abortable := false
	safeWriteSSE := func(event string, payload any) error {
		sseMu.Lock()
		defer sseMu.Unlock()
		if sseClosed {
			return context.Canceled
		}
		if r.Context().Err() != nil {
			sseClosed = true
			return r.Context().Err()
		}
		if err := writeSSE(event, payload); err != nil {
			sseClosed = true
			return err
		}
		if event == "chunk" {
			if ch, ok := payload.(proto.ChatStreamChunk); ok &&
				strings.TrimSpace(ch.ConversationID) != "" &&
				strings.TrimSpace(ch.RequestID) != "" {
				abortable = true
			}
		}
		return nil
	}

	var streamCtx context.Context
	var cancelStream context.CancelFunc
	var streamID uint64
	if params.Temporary {
		streamCtx, cancelStream = context.WithCancel(r.Context())
	} else {
		streamCtx, cancelStream = context.WithCancel(s.serverContext())
		streamID = s.registerChatStream(params.ConversationID, cancelStream)
	}

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		defer cancelStream()
		defer s.unregisterChatStream(streamID)
		registeredConvID := strings.TrimSpace(params.ConversationID)
		registeredReqID := ""
		defer func() {
			if rec := recover(); rec != nil {
				fmt.Printf("[localapi] chat/stream 패닉 복구 (conv=%s, panic=%v)\n%s\n", registeredConvID, rec, debug.Stack())
				_ = safeWriteSSE("error", map[string]string{"error": "internal error"})
			}
		}()

		cards := s.cards.openStream(streamCtx, params.Temporary, func(parent string, subs []proto.SubagentActivity) error {
			_ = safeWriteSSE("chunk", proto.ChatStreamChunk{Type: "subagents", ConversationID: parent, Subagents: subs})
			return nil
		})
		defer cards.close()
		cards.note(params.ConversationID, "")
		startedUnix := time.Now().Unix()
		var lastState int32
		var prevSentText, prevSentThoughts string
		onChunk := func(chunk proto.ChatStreamChunk) error {
			if err := streamCtx.Err(); err != nil {
				return err
			}
			if chunk.CompletenessState != 0 {
				lastState = chunk.CompletenessState
			}
			cid := strings.TrimSpace(chunk.ConversationID)
			rid := strings.TrimSpace(chunk.RequestID)
			if (cid != "" && cid != registeredConvID) || (rid != "" && rid != registeredReqID) {
				if cid != "" {
					registeredConvID = cid
				}
				if rid != "" {
					registeredReqID = rid
				}
				s.setChatStreamIDs(streamID, registeredConvID, registeredReqID)
			}
			if proactiveLocal && !proactiveStarted && cid != "" {
				proactiveStarted = true
				s.remoteCtrl.EnsureProactiveSession(chunk.ConversationID)
			}
			if len(chunk.Subagents) > 0 {
				parentID := cid
				if parentID == "" {
					parentID = strings.TrimSpace(params.ConversationID)
				}
				s.store.RecordSubagents(parentID, chunk.Subagents)
			}
			cards.note(chunk.ConversationID, chunk.RequestID)
			wire := compactStreamChunk(chunk, &prevSentText, &prevSentThoughts)
			if werr := safeWriteSSE("chunk", wire); werr != nil {
				sseMu.Lock()
				canDetach := abortable && !params.Temporary
				sseMu.Unlock()
				if !canDetach {
					cancelStream()
					return werr
				}
			}
			return nil
		}
		final, err := s.robinCli.StreamQuery(streamCtx, params, onChunk)
		// 창을 닫아 연결이 끊긴 때에도 받은 질문은 남긴다. 다시 열었을 때 서버에는 질문이 없다.
		if !params.Temporary && streamCtx.Err() == nil && final != nil && final.AskQuestion != nil {
			s.store.SaveAskQuestion(final.ConversationID, final.RequestID, final.AskQuestion)
		}
		if err == nil && streamCtx.Err() != nil {
			return
		}
		if err != nil {
			convID := strings.TrimSpace(params.ConversationID)
			reqID := ""
			if final != nil {
				if c := strings.TrimSpace(final.ConversationID); c != "" {
					convID = c
				}
				reqID = strings.TrimSpace(final.RequestID)
			}
			if !params.Temporary && convID != "" && streamCtx.Err() == nil && robin.IsStreamEOFError(err) {
				if recovered, ok := s.recoverChatTurnAfterEOF(streamCtx, convID, reqID, params.ParentRequestID, final); ok {
					fmt.Printf("[localapi] chat/stream 조기 EOF 후 턴 재조회로 응답 복구 (conv=%s, req=%s)\n", convID, recovered.RequestID)
					final = recovered
					err = nil
				}
			}
		}
		if err != nil {
			convIDForLog := strings.TrimSpace(params.ConversationID)
			if final != nil && strings.TrimSpace(final.ConversationID) != "" {
				convIDForLog = strings.TrimSpace(final.ConversationID)
			}
			fmt.Printf("[localapi] chat/stream 실패 (conv=%s, attachments=%d, err=%v)\n", convIDForLog, len(params.FilePaths)+len(params.Attachments), err)
			if werr := safeWriteSSE("error", map[string]string{"error": err.Error()}); werr != nil && !errors.Is(werr, context.Canceled) {
				fmt.Printf("[localapi] chat/stream error SSE 전송 실패 (conv=%s, err=%v)\n", convIDForLog, werr)
			}
			return
		}
		// 임시 대화는 서버에 턴이 남지 않아 물어볼 수 없다.
		if !params.Temporary && streamLeftTurnRunning(final) {
			// 앱이 떠나면 알릴 곳이 없으므로 그만 지켜본다. 다시 열면 저장된 턴을 읽는다.
			waitCtx, stopWait := context.WithCancel(streamCtx)
			defer stopWait()
			defer context.AfterFunc(r.Context(), stopWait)()
			final = s.waitTurnEnd(waitCtx, final, onChunk)
			if streamCtx.Err() != nil {
				return
			}
			lastState = final.CompletenessState
		}
		// 새 응답이 미디어·아티팩트·도구·첨부를 포함할 때만 미디어/라이브러리 캐시를 선택적으로 무효화한다.
		hasMediaOrArtifact := len(params.FilePaths) > 0 ||
			len(params.Attachments) > 0 ||
			len(final.Artifacts) > 0 ||
			len(final.ToolActivities) > 0 ||
			strings.Contains(final.Text, "googleusercontent.com/image_generation_content/") ||
			strings.Contains(final.Text, "immersive_entry_chip/")
		if hasMediaOrArtifact {
			s.invalidateMediaCache()
			s.libraryCache.Invalidate()
		}
		if !params.Temporary && len(params.FilePaths) > 0 {
			entries := make([]LibraryEntry, 0, len(params.FilePaths))
			for _, fp := range params.FilePaths {
				ext := strings.ToLower(filepath.Ext(fp))
				kind := "file"
				switch ext {
				case ".png", ".jpg", ".jpeg", ".webp", ".gif":
					kind = "image"
				case ".wav", ".mp3", ".m4a", ".ogg", ".flac":
					kind = "audio"
				}
				entries = append(entries, LibraryEntry{
					Kind:           kind,
					Title:          filepath.Base(fp),
					Path:           fp,
					Preview:        params.Text,
					ConversationID: final.ConversationID,
				})
			}
			s.store.AddLibraryEntries(entries)
		}
		if len(final.Subagents) > 0 {
			parentID := strings.TrimSpace(final.ConversationID)
			if parentID == "" {
				parentID = strings.TrimSpace(params.ConversationID)
			}
			s.store.RecordSubagents(parentID, final.Subagents)
		}
		// 연결이 먼저 닫혀 답이 아직 끝나지 않았으면 판단하지 않는다. 다시 열 때 저장된 턴으로 판단한다.
		// 사용자의 답을 기다리며 멈춘 턴도 같다. 아직 보내지 않은 호출이 남아 있을 수 있다.
		if s.remoteCtrl != nil && len(final.ToolActivities) > 0 && lastState != proto.CompletenessPartial && !final.AwaitingInput {
			targetConvID := strings.TrimSpace(final.ConversationID)
			if targetConvID == "" {
				targetConvID = strings.TrimSpace(params.ConversationID)
			}
			s.remoteCtrl.AnnotateToolActivities(ToolTurn{
				ConversationID: targetConvID,
				DeviceID:       params.TargetDeviceID,
				StartedUnix:    startedUnix,
			}, final.ToolActivities)
		}
		cards.note(final.ConversationID, final.RequestID)
		final.Subagents = append(final.Subagents, cards.close()...)
		if werr := safeWriteSSE("done", final); werr != nil && !errors.Is(werr, context.Canceled) {
			fmt.Printf("[localapi] chat/stream done SSE 전송 실패 (conv=%s, err=%v)\n", final.ConversationID, werr)
		}
	}()

	select {
	case <-doneCh:
	case <-r.Context().Done():
		sseMu.Lock()
		sseClosed = true
		detach := abortable && !params.Temporary
		sseMu.Unlock()
		if !detach {
			cancelStream()
			return
		}
		limitDur := s.detachedStreamLimit
		if limitDur <= 0 {
			limitDur = defaultDetachedStreamLimit
		}
		limit := time.AfterFunc(limitDur, cancelStream)
		context.AfterFunc(streamCtx, func() { limit.Stop() })
	}
}

func (s *Server) recoverChatTurnAfterEOF(
	ctx context.Context,
	convID, reqID, parentReqID string,
	base *proto.ChatStreamChunk,
) (*proto.ChatStreamChunk, bool) {
	delay := s.eofRecoverDelay
	if delay <= 0 {
		delay = 800 * time.Millisecond
	}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return nil, false
			}
		}
		res, err := s.robinCli.ListConversationTurns(ctx, convID, 5, "")
		if err != nil || res == nil || len(res.Turns) == 0 {
			continue
		}
		s.store.AttachAskQuestions(convID, res.Turns)
		turn, ok := findRecoveredTurn(res.Turns, reqID, parentReqID)
		if !ok {
			continue
		}
		hasPayload := strings.TrimSpace(turn.ModelText) != "" ||
			len(turn.Artifacts) > 0 ||
			len(turn.GeneratedImages) > 0 ||
			len(turn.ToolActivities) > 0 ||
			len(turn.Subagents) > 0 ||
			len(turn.ActionCards) > 0 ||
			turn.FollowUp != nil ||
			turn.Elicitations != nil ||
			turn.AwaitingInput ||
			turn.Aborted ||
			turn.CompletenessState == proto.CompletenessPartial // 아직 도는 턴이다. 끝날 때까지는 waitTurnEnd가 기다린다
		if !hasPayload {
			continue
		}
		if base != nil && turn.CompletenessState != proto.CompletenessPartial && len(turn.ModelText) < len(base.Text) && strings.TrimSpace(turn.ModelText) == "" {
			continue
		}
		return mergeRecoveredTurn(base, convID, turn), true
	}
	return nil, false
}

func findRecoveredTurn(turns []proto.ConversationTurn, reqID, parentReqID string) (proto.ConversationTurn, bool) {
	if reqID != "" {
		for _, t := range turns {
			if t.RequestID == reqID {
				return t, true
			}
		}
		return proto.ConversationTurn{}, false
	}
	var best proto.ConversationTurn
	found := false
	for _, t := range turns {
		if parentReqID != "" && t.RequestID == parentReqID {
			continue
		}
		if !found || t.TimestampUnix >= best.TimestampUnix {
			best = t
			found = true
		}
	}
	return best, found
}

func mergeRecoveredTurn(base *proto.ChatStreamChunk, convID string, turn proto.ConversationTurn) *proto.ChatStreamChunk {
	out := &proto.ChatStreamChunk{
		Type:           "done",
		ConversationID: convID,
		TreeCompleted:  true,
	}
	if base != nil {
		cp := *base
		out = &cp
		out.Type = "done"
		out.TreeCompleted = true
		if out.ConversationID == "" {
			out.ConversationID = convID
		}
	}
	if turn.ConversationID != "" {
		out.ConversationID = turn.ConversationID
	}
	if turn.RequestID != "" {
		out.RequestID = turn.RequestID
	}
	if turn.ResponseID != "" {
		out.ResponseID = turn.ResponseID
	}
	if turn.ModelText != "" {
		out.Text = turn.ModelText
	}
	if turn.Thoughts != "" {
		out.Thoughts = turn.Thoughts
	}
	if turn.StatusText != "" {
		out.StatusText = turn.StatusText
	}
	if turn.ModelAttribution != "" {
		out.ModelAttribution = turn.ModelAttribution
	}
	if turn.ModelDisplayName != "" {
		out.ModelDisplayName = turn.ModelDisplayName
	}
	if turn.BardModeID != "" {
		out.BardModeID = turn.BardModeID
	}
	if turn.MemorySaved {
		out.MemorySaved = true
	}
	if len(turn.SegmentBreaks) > 0 {
		out.SegmentBreaks = turn.SegmentBreaks
	}
	if len(turn.CollapsedBrowsers) > 0 {
		out.CollapsedBrowsers = turn.CollapsedBrowsers
	}
	if len(turn.ToolActivities) > 0 {
		out.ToolActivities = turn.ToolActivities
	}
	if len(turn.Subagents) > 0 {
		out.Subagents = proto.MergeSubagentActivities(out.Subagents, turn.Subagents)
	}
	if len(turn.Artifacts) > 0 {
		out.Artifacts = turn.Artifacts
	}
	if len(turn.ActionCards) > 0 {
		out.ActionCards = turn.ActionCards
	}
	if turn.FollowUp != nil {
		out.FollowUp = turn.FollowUp
	}
	if turn.Elicitations != nil {
		out.Elicitations = turn.Elicitations
	}
	if turn.CompletenessState != 0 {
		out.CompletenessState = turn.CompletenessState
	}
	out.Aborted = turn.Aborted
	out.AwaitingInput = turn.AwaitingInput
	if turn.AskQuestion != nil {
		out.AskQuestion = turn.AskQuestion
	}
	return out
}

// compactStreamChunk는 순수 접두사 증가 구간에서 누적 전체 Text/Thoughts 재전송을 생략해
// SSE 직렬화·전송 비용을 O(N²)에서 O(N)으로 낮춘다. 비접두사 교체 시에는 전체 텍스트를 유지한다.
func compactStreamChunk(chunk proto.ChatStreamChunk, prevText, prevThoughts *string) proto.ChatStreamChunk {
	if chunk.Type != "data" {
		return chunk
	}
	if chunk.Text != "" {
		if strings.HasPrefix(chunk.Text, *prevText) {
			delta := chunk.Text[len(*prevText):]
			*prevText = chunk.Text
			chunk.Delta = delta
			chunk.Text = ""
		} else {
			*prevText = chunk.Text
			chunk.Delta = ""
		}
	} else if chunk.Delta != "" {
		*prevText += chunk.Delta
	}
	if chunk.Thoughts != "" {
		if strings.HasPrefix(chunk.Thoughts, *prevThoughts) {
			delta := chunk.Thoughts[len(*prevThoughts):]
			*prevThoughts = chunk.Thoughts
			chunk.ThoughtsDelta = delta
			chunk.Thoughts = ""
		} else {
			*prevThoughts = chunk.Thoughts
			chunk.ThoughtsDelta = ""
		}
	} else if chunk.ThoughtsDelta != "" {
		*prevThoughts += chunk.ThoughtsDelta
	}
	return chunk
}

// handleBranchConversation은 특정 대화 턴에서 새 대화방으로 분기한다.
func (s *Server) handleBranchConversation(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	convID := strings.TrimSpace(r.PathValue("id"))
	if convID == "" {
		writeError(w, http.StatusBadRequest, errors.New("conversation id가 필요합니다"))
		return
	}
	var body struct {
		RequestID  string `json:"request_id"`
		ResponseID string `json:"response_id"`
	}
	if r.Body != nil {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, fmt.Errorf("잘못된 JSON 본문: %w", err))
			return
		}
	}
	reqID := strings.TrimSpace(body.RequestID)
	respID := strings.TrimSpace(body.ResponseID)
	if reqID == "" || respID == "" {
		turns, err := s.robinCli.ListConversationTurns(r.Context(), convID, 1, "")
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		if len(turns.Turns) == 0 {
			writeError(w, http.StatusBadRequest, errors.New("분기할 대화 턴을 찾을 수 없습니다"))
			return
		}
		if reqID == "" {
			reqID = turns.Turns[0].RequestID
		}
		if respID == "" {
			respID = turns.Turns[0].ResponseID
		}
	}
	conv, err := s.robinCli.BranchConversation(r.Context(), convID, reqID, respID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversation": conv})
}

// handleListSkills는 서버 스킬 목록을 조회한다(기본 목록은 20초 TTL 캐시 + singleflight).
func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	q := r.URL.Query()
	includeContent := q.Get("include_content") == "1" || strings.EqualFold(q.Get("include_content"), "true")
	pageToken := strings.TrimSpace(q.Get("page_token"))
	pageSize := int32(50)
	if ps := strings.TrimSpace(q.Get("page_size")); ps != "" {
		if n, err := strconv.Atoi(ps); err == nil && n > 0 && n <= 100 {
			pageSize = int32(n)
		}
	}
	forceRefresh := q.Get("refresh") == "1" || strings.EqualFold(q.Get("refresh"), "true")
	if !includeContent && pageToken == "" && pageSize == 50 && !forceRefresh {
		res, err := s.skillsCache.GetOrDo(r.Context(), 20*time.Second, func(ctx context.Context) (*proto.ListSkillsResult, error) {
			return s.robinCli.ListSkills(ctx, false, 50, "")
		})
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	res, err := s.robinCli.ListSkills(r.Context(), includeContent, pageSize, pageToken)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleSetSkillEnabled는 서버 스킬의 활성/비활성 상태를 변경한다.
func (s *Server) handleSetSkillEnabled(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	skillID := strings.TrimSpace(r.PathValue("id"))
	if skillID == "" {
		writeError(w, http.StatusBadRequest, errors.New("skill id가 필요합니다"))
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("잘못된 JSON 본문: %w", err))
		return
	}
	updated, err := s.robinCli.SetSkillEnabled(r.Context(), skillID, body.Enabled)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.skillsCache.Invalidate()
	writeJSON(w, http.StatusOK, map[string]any{"skill": updated})
}

// handleCheckGeminiQuota는 CheckGeminiQuota RPC로 실시간 쿼터 정보를 조회한다.
func (s *Server) handleCheckGeminiQuota(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	var contexts []proto.QuotaContext
	q := r.URL.Query()
	var qc proto.QuotaContext
	hasCtx := false
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("mode"))); err == nil && v != 0 {
		qc.Mode = int32(v)
		hasCtx = true
	}
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("action"))); err == nil && v != 0 {
		qc.Action = int32(v)
		hasCtx = true
	}
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("user_tier"))); err == nil && v != 0 {
		qc.UserTier = int32(v)
		hasCtx = true
	}
	if hasCtx {
		contexts = append(contexts, qc)
	}
	res, err := s.robinCli.CheckGeminiQuota(r.Context(), contexts)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleBatchPinConversations는 여러 대화방을 한 번에 고정하거나 고정 해제한다(1.153).
func (s *Server) handleBatchPinConversations(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	var body struct {
		ConversationIDs []string `json:"conversation_ids"`
		Pinned          bool     `json:"pinned"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeDecodeError(w, err)
		return
	}
	if len(body.ConversationIDs) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("conversation_ids가 필요합니다"))
		return
	}
	if err := s.robinCli.BatchPinConversations(r.Context(), body.ConversationIDs, body.Pinned); err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"count":  len(body.ConversationIDs),
		"pinned": body.Pinned,
	})
}

// handleListImports는 외부 AI 대화 가져오기 이력 목록을 조회한다(20초 TTL 캐시 + singleflight).
func (s *Server) handleListImports(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	forceRefresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	var (
		entries []proto.ImportEntry
		err     error
	)
	if forceRefresh {
		entries, err = s.robinCli.ListImports(r.Context())
	} else {
		entries, err = s.importsCache.GetOrDo(r.Context(), 20*time.Second, s.robinCli.ListImports)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if entries == nil {
		entries = []proto.ImportEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// handleDeleteImport는 특정 외부 AI 가져오기 기록을 삭제하고 캐시를 무효화한다.
func (s *Server) handleDeleteImport(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	importID := strings.TrimSpace(r.PathValue("id"))
	if importID == "" {
		writeError(w, http.StatusBadRequest, errors.New("import id가 필요합니다"))
		return
	}
	if err := s.robinCli.DeleteImport(r.Context(), importID); err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.importsCache.Invalidate()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
