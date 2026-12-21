package localapi

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/proto"
)

func (s *Server) requireComputerUse(w http.ResponseWriter) *computeruse.Guard {
	if s.remoteCtrl == nil {
		writeError(w, http.StatusServiceUnavailable, fmt.Errorf("원격 제어 컨트롤러가 연결되지 않았습니다"))
		return nil
	}
	return s.remoteCtrl.ComputerUse()
}

func (s *Server) handleGetComputerUse(w http.ResponseWriter, r *http.Request) {
	if guard := s.requireComputerUse(w); guard != nil {
		writeJSON(w, http.StatusOK, guard.State())
	}
}

func (s *Server) handlePatchComputerUse(w http.ResponseWriter, r *http.Request) {
	guard := s.requireComputerUse(w)
	if guard == nil {
		return
	}
	var patch computeruse.SettingsPatch
	if err := decodeJSONBody(w, r, &patch); err != nil {
		writeDecodeError(w, err)
		return
	}
	if err := s.remoteCtrl.UpdateComputerUse(r.Context(), patch); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, guard.State())
}

func (s *Server) handleListComputerUseApps(w http.ResponseWriter, r *http.Request) {
	if guard := s.requireComputerUse(w); guard != nil {
		writeJSON(w, http.StatusOK, map[string]any{"apps": guard.Apps()})
	}
}

func (s *Server) handleComputerUseConsent(w http.ResponseWriter, r *http.Request) {
	guard := s.requireComputerUse(w)
	if guard == nil {
		return
	}
	var req struct {
		ID       string               `json:"id"`
		Decision computeruse.Decision `json:"decision"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if err := guard.Answer(req.ID, req.Decision); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, guard.State())
}

func (s *Server) handleComputerUseControl(w http.ResponseWriter, r *http.Request) {
	guard := s.requireComputerUse(w)
	if guard == nil {
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	var err error
	switch req.Action {
	case "take":
		err = guard.TakeControl()
	case "hand_back":
		err = guard.HandBack()
	case "stop":
		guard.Stop()
	case "dismiss":
		guard.DismissStopped()
	case "warm", "cool": // 작은 창이 열리고 닫힐 때. 빠른 모드 연결을 미리 열거나 닫는다
		s.remoteCtrl.WarmFastComputerUse(req.Action == "warm")
	default:
		writeError(w, http.StatusBadRequest, fmt.Errorf("알 수 없는 동작입니다: %q", req.Action))
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, guard.State())
}

// handleSetLiveKey는 빠른 모드의 API 키를 저장한다. 키를 돌려주는 길은 없다.
func (s *Server) handleSetLiveKey(w http.ResponseWriter, r *http.Request) {
	if key, ok := readKey(w, r); ok {
		s.changeKey(w, func() error { return s.remoteCtrl.SetLiveKey(r.Context(), key) })
	}
}

func (s *Server) handleClearLiveKey(w http.ResponseWriter, r *http.Request) {
	s.changeKey(w, func() error { return s.remoteCtrl.SetLiveKey(r.Context(), "") })
}

// handleSetChromeKey는 크롬 조종의 열쇠를 저장한다. 열쇠를 돌려주는 길은 없다.
func (s *Server) handleSetChromeKey(w http.ResponseWriter, r *http.Request) {
	if key, ok := readKey(w, r); ok {
		s.changeKey(w, func() error { return s.remoteCtrl.SetChromeKey(key) })
	}
}

func (s *Server) handleClearChromeKey(w http.ResponseWriter, r *http.Request) {
	s.changeKey(w, func() error { return s.remoteCtrl.SetChromeKey("") })
}

func readKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req struct {
		Key string `json:"key"`
	}
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return "", false
	}
	if req.Key == "" {
		writeError(w, http.StatusBadRequest, fmt.Errorf("key 값이 필요합니다"))
		return "", false
	}
	return req.Key, true
}

func (s *Server) changeKey(w http.ResponseWriter, change func() error) {
	guard := s.requireComputerUse(w)
	if guard == nil {
		return
	}
	if err := change(); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, guard.State())
}

// streamFastComputerUse는 빠른 모드의 진행을 보통 대화와 같은 모양의 이벤트로 보낸다.
func (s *Server) streamFastComputerUse(w http.ResponseWriter, r *http.Request, params proto.ChatQueryParams) {
	if s.requireComputerUse(w) == nil {
		return
	}
	writeSSE, ok := startSSE(w)
	if !ok {
		return
	}
	var sent, sentThoughts string
	text, err := s.remoteCtrl.RunFastComputerUse(r.Context(), params.Text, func(all string) error {
		return writeSSE("chunk", compactStreamChunk(proto.ChatStreamChunk{Type: "data", Text: all}, &sent, &sentThoughts))
	})
	if errors.Is(err, computeruse.ErrStopped) {
		err = errors.New("멈췄습니다") // 원래 글은 모델에게 하는 말이다
	}
	if err != nil {
		_ = writeSSE("error", map[string]string{"error": err.Error()})
		return
	}
	_ = writeSSE("done", proto.ChatStreamChunk{
		Type: "end_of_data", Text: text, ModelDisplayName: "Gemini Live", CompletenessState: 2, TreeCompleted: true,
	})
}
