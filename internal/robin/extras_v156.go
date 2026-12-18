package robin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"

	"github.com/sam/gemini-remote-linux/internal/proto"
)

const (
	PathGetMonothreadConversation = "/assistant.mobile.robin.RobinService/GetMonothreadConversation"
	PathListVegaTasks             = "/assistant.mobile.robin.RobinService/ListVegaTasks"
	PathGetVegaTask               = "/assistant.mobile.robin.RobinService/GetVegaTask"
	PathListVegaTaskRuns          = "/assistant.mobile.robin.RobinService/ListVegaTaskRuns"
	PathGetVegaTaskRun            = "/assistant.mobile.robin.RobinService/GetVegaTaskRun"
	PathApplyVegaTaskAction       = "/assistant.mobile.robin.RobinService/ApplyVegaTaskAction"
)

// GetMonothreadConversation은 Gemini 1.156 에이전트 연속 대화(Monothread)를 조회한다.
func (c *Client) GetMonothreadConversation(ctx context.Context, conversationID string, pageSize int32, pageToken string, includeTopicClusters bool) (*proto.MonothreadConversation, error) {
	reqBytes := proto.EncodeGetMonothreadConversationRequest(c.buildChatMetadata(), conversationID, pageSize, pageToken, includeTopicClusters)
	respBytes, err := c.invokeUnary(ctx, PathGetMonothreadConversation, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeGetMonothreadConversationResponse(respBytes)
}

// ListVegaTasks는 에이전트 백그라운드 태스크 목록을 조회한다(1.156).
func (c *Client) ListVegaTasks(ctx context.Context, scheduledOnly bool, pageSize int32, pageToken string) (*proto.ListVegaTasksResult, error) {
	reqBytes := proto.EncodeListVegaTasksRequest(c.buildChatMetadata(), scheduledOnly, pageSize, pageToken)
	respBytes, err := c.invokeUnary(ctx, PathListVegaTasks, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeListVegaTasksResponse(respBytes)
}

// GetVegaTask는 특정 에이전트 태스크의 상세 정보를 조회한다(1.156).
func (c *Client) GetVegaTask(ctx context.Context, taskID string) (*proto.VegaTask, error) {
	reqBytes := proto.EncodeGetVegaTaskRequest(c.buildChatMetadata(), taskID)
	respBytes, err := c.invokeUnary(ctx, PathGetVegaTask, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeGetVegaTaskResponse(respBytes)
}

// ListVegaTaskRuns는 에이전트 태스크 실행(Run) 목록과 진행 상태를 조회한다(1.156).
func (c *Client) ListVegaTaskRuns(ctx context.Context, taskID string, pageSize int32, pageToken string, groupByTask bool) (*proto.ListVegaTaskRunsResult, error) {
	reqBytes := proto.EncodeListVegaTaskRunsRequest(c.buildChatMetadata(), taskID, pageSize, pageToken, groupByTask)
	respBytes, err := c.invokeUnary(ctx, PathListVegaTaskRuns, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeListVegaTaskRunsResponse(respBytes)
}

// GetVegaTaskRun은 특정 에이전트 실행 인스턴스의 상세 단계(Trajectory)를 조회한다(1.156).
func (c *Client) GetVegaTaskRun(ctx context.Context, runID string) (*proto.VegaTaskRun, error) {
	reqBytes := proto.EncodeGetVegaTaskRunRequest(c.buildChatMetadata(), runID)
	respBytes, err := c.invokeUnary(ctx, PathGetVegaTaskRun, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeGetVegaTaskRunResponse(respBytes)
}

// ApplyVegaTaskAction은 에이전트 태스크/실행에 제어 액션(pause/resume/run_now/delete/stop_run/retry_run/steer_run/respond_to_input)을 적용한다(1.156).
func (c *Client) ApplyVegaTaskAction(ctx context.Context, params proto.VegaTaskActionParams) (*proto.VegaTaskActionResult, error) {
	if strings.TrimSpace(params.ClientActionID) == "" {
		var buf [8]byte
		_, _ = rand.Read(buf[:])
		params.ClientActionID = "act_" + hex.EncodeToString(buf[:])
	}
	reqBytes := proto.EncodeApplyVegaTaskActionRequest(c.buildChatMetadata(), params)
	respBytes, err := c.invokeUnary(ctx, PathApplyVegaTaskAction, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeApplyVegaTaskActionResponse(respBytes)
}
