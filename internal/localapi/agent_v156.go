package localapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sam/gemini-remote-linux/internal/proto"
)

// handleGetAgentMonothread는 Gemini 1.156 에이전트 연속 대화(Monothread)를 조회한다.
func (s *Server) handleGetAgentMonothread(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	q := r.URL.Query()
	convID := strings.TrimSpace(q.Get("conversation_id"))
	pageToken := strings.TrimSpace(q.Get("page_token"))
	pageSize := int32(30)
	if raw := strings.TrimSpace(q.Get("page_size")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			pageSize = int32(n)
		}
	}
	includeClusters := q.Get("include_topic_clusters") != "0" && !strings.EqualFold(q.Get("include_topic_clusters"), "false")

	res, err := s.robinCli.GetMonothreadConversation(r.Context(), convID, pageSize, pageToken, includeClusters)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if res == nil {
		res = &proto.MonothreadConversation{
			Turns:         []proto.ConversationTurn{},
			TopicClusters: []proto.MonothreadTopicCluster{},
		}
	}
	parentConvID := res.ConversationID
	if parentConvID == "" {
		parentConvID = convID
	}
	for i := range res.Turns {
		if len(res.Turns[i].Subagents) > 0 {
			s.store.RecordSubagents(parentConvID, res.Turns[i].Subagents)
		}
	}
	if s.remoteCtrl != nil && res.ConversationID != "" {
		for i := range res.Turns {
			if len(res.Turns[i].ToolActivities) > 0 {
				s.remoteCtrl.AnnotateToolActivities(res.ConversationID, res.Turns[i].ToolActivities)
			}
		}
	}
	writeJSON(w, http.StatusOK, res)
}

// handleListAgentTasks는 Gemini 1.156 백그라운드 에이전트 태스크(VegaTask) 목록을 조회한다.
func (s *Server) handleListAgentTasks(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	q := r.URL.Query()
	scheduledOnly := q.Get("scheduled_only") == "1" || strings.EqualFold(q.Get("scheduled_only"), "true")
	pageToken := strings.TrimSpace(q.Get("page_token"))
	forceRefresh := q.Get("refresh") == "1" || strings.EqualFold(q.Get("refresh"), "true")
	pageSize := int32(30)
	if raw := strings.TrimSpace(q.Get("page_size")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			pageSize = int32(n)
		}
	}

	var (
		res *proto.ListVegaTasksResult
		err error
	)
	if !forceRefresh && !scheduledOnly && pageToken == "" && pageSize == 30 {
		res, err = s.vegaTasksCache.GetOrDo(r.Context(), 15*time.Second, func(ctx context.Context) (*proto.ListVegaTasksResult, error) {
			return s.robinCli.ListVegaTasks(ctx, false, 30, "")
		})
	} else {
		res, err = s.robinCli.ListVegaTasks(r.Context(), scheduledOnly, pageSize, pageToken)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if res == nil {
		res = &proto.ListVegaTasksResult{Tasks: []proto.VegaTask{}}
	}
	writeJSON(w, http.StatusOK, res)
}

// handleListAgentRuns는 Gemini 1.156 에이전트 실행(VegaTaskRun) 목록과 상태를 조회한다.
func (s *Server) handleListAgentRuns(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	q := r.URL.Query()
	taskID := strings.TrimSpace(q.Get("task_id"))
	pageToken := strings.TrimSpace(q.Get("page_token"))
	groupByTask := q.Get("group_by_task") == "1" || strings.EqualFold(q.Get("group_by_task"), "true")
	forceRefresh := q.Get("refresh") == "1" || strings.EqualFold(q.Get("refresh"), "true")
	pageSize := int32(30)
	if raw := strings.TrimSpace(q.Get("page_size")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			pageSize = int32(n)
		}
	}

	var (
		res *proto.ListVegaTaskRunsResult
		err error
	)
	if !forceRefresh && taskID == "" && pageToken == "" && !groupByTask && pageSize == 30 {
		res, err = s.vegaRunsCache.GetOrDo(r.Context(), 10*time.Second, func(ctx context.Context) (*proto.ListVegaTaskRunsResult, error) {
			return s.robinCli.ListVegaTaskRuns(ctx, "", 30, "", false)
		})
	} else {
		res, err = s.robinCli.ListVegaTaskRuns(r.Context(), taskID, pageSize, pageToken, groupByTask)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if res == nil {
		res = &proto.ListVegaTaskRunsResult{Runs: []proto.VegaTaskRun{}}
	}
	writeJSON(w, http.StatusOK, res)
}

// handleGetAgentRun은 특정 에이전트 실행의 상세 Trajectory를 조회한다.
func (s *Server) handleGetAgentRun(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if runID == "" {
		writeError(w, http.StatusBadRequest, errors.New("run_id가 필요합니다"))
		return
	}
	run, err := s.robinCli.GetVegaTaskRun(r.Context(), runID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

// handleApplyAgentTaskAction은 에이전트 태스크/실행에 제어 액션을 적용하고 캐시를 무효화한다.
func (s *Server) handleApplyAgentTaskAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireRobinClient(w) {
		return
	}
	var params proto.VegaTaskActionParams
	if err := decodeJSONBody(w, r, &params); err != nil {
		writeDecodeError(w, err)
		return
	}
	if strings.TrimSpace(params.Action) == "" {
		writeError(w, http.StatusBadRequest, errors.New("action이 필요합니다"))
		return
	}
	if strings.TrimSpace(params.TaskID) == "" && strings.TrimSpace(params.RunID) == "" {
		writeError(w, http.StatusBadRequest, errors.New("task_id 또는 run_id가 필요합니다"))
		return
	}
	res, err := s.robinCli.ApplyVegaTaskAction(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.vegaTasksCache.Invalidate()
	s.vegaRunsCache.Invalidate()
	writeJSON(w, http.StatusOK, res)
}
