package localapi

import (
	"fmt"
	"net/http"

	"github.com/sam/gemini-remote-linux/internal/computeruse"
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
