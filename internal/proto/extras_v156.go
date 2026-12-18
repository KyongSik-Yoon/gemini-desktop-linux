package proto

import "strings"

// =========================================================================
// Gemini.app 1.156.8.1774 실측 Protobuf 코덱
//   - GetMonothreadConversation (Monothread 연속 에이전트 대화)
//   - ListVegaTasks / GetVegaTask (백그라운드 에이전트 태스크)
//   - ListVegaTaskRuns / GetVegaTaskRun (태스크 실행·진행 단계·입력 대기)
//   - ApplyVegaTaskAction (일시중지·재개·즉시실행·삭제·중지·재시도·조향·응답)
// =========================================================================

// MonothreadTopicCluster는 Monothread 연속 대화 내 주제 클러스터 구간 정보다.
type MonothreadTopicCluster struct {
	ClusterID      string `json:"cluster_id"`
	Label          string `json:"label"`
	StartRequestID string `json:"start_request_id,omitempty"`
	EndRequestID   string `json:"end_request_id,omitempty"`
	TurnCount      int32  `json:"turn_count,omitempty"`
	StartUnix      int64  `json:"start_unix,omitempty"`
	EndUnix        int64  `json:"end_unix,omitempty"`
	LabelSource    int32  `json:"label_source,omitempty"`
}

// MonothreadTosConsentCard는 에이전트 모드 최초 이용 약관 동의 카드 정보다.
type MonothreadTosConsentCard struct {
	TosVersionNo        int64  `json:"tos_version_no,omitempty"`
	HeaderText          string `json:"header_text,omitempty"`
	BulletMarkdown      string `json:"bullet_markdown,omitempty"`
	FooterMarkdown      string `json:"footer_markdown,omitempty"`
	ContinueLabel       string `json:"continue_label,omitempty"`
	DeclineLabel        string `json:"decline_label,omitempty"`
	AcceptedReceiptText string `json:"accepted_receipt_text,omitempty"`
}

// MonothreadConnectAppsCard는 에이전트용 Google Workspace 앱 연결 안내 카드 정보다.
type MonothreadConnectAppsCard struct {
	HeaderText           string `json:"header_text,omitempty"`
	BodyText             string `json:"body_text,omitempty"`
	FooterMarkdown       string `json:"footer_markdown,omitempty"`
	ConnectLabel         string `json:"connect_label,omitempty"`
	DeclineLabel         string `json:"decline_label,omitempty"`
	ConnectedReceiptText string `json:"connected_receipt_text,omitempty"`
}

// MonothreadConversation은 GetMonothreadConversation 응답 결과다.
type MonothreadConversation struct {
	ConversationID      string                     `json:"conversation_id"`
	Turns               []ConversationTurn         `json:"turns"`
	OlderPageToken      string                     `json:"older_page_token,omitempty"`
	InFlightRequestID   string                     `json:"in_flight_request_id,omitempty"`
	ActiveInteractionID string                     `json:"active_interaction_id,omitempty"`
	TosConsentCard      *MonothreadTosConsentCard  `json:"tos_consent_card,omitempty"`
	ConnectAppsCard     *MonothreadConnectAppsCard `json:"connect_apps_card,omitempty"`
	TopicClusters       []MonothreadTopicCluster   `json:"topic_clusters,omitempty"`
}

// EncodeGetMonothreadConversationRequest는 GetMonothreadConversationRequest를 인코딩한다.
//
//	1: string conversation_id
//	2: int32 page_size
//	3: string page_token
//	4: RequestMetadata metadata
//	9: bool include_turn_previews
//	10: bool include_topic_clusters
func EncodeGetMonothreadConversationRequest(metadata []byte, conversationID string, pageSize int32, pageToken string, includeTopicClusters bool) []byte {
	b := NewBuilder()
	if id := strings.TrimSpace(conversationID); id != "" {
		b.AppendString(1, id)
	}
	if pageSize <= 0 {
		pageSize = 30
	}
	b.AppendInt32(2, pageSize)
	if pt := strings.TrimSpace(pageToken); pt != "" {
		b.AppendString(3, pt)
	}
	if len(metadata) > 0 {
		b.AppendMessage(4, metadata)
	}
	if includeTopicClusters {
		b.AppendBool(10, true)
	}
	return b.Bytes()
}

// DecodeGetMonothreadConversationResponse는 GetMonothreadConversationResponse를 디코딩한다.
func DecodeGetMonothreadConversationResponse(data []byte) (*MonothreadConversation, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	res := &MonothreadConversation{
		Turns:         []ConversationTurn{},
		TopicClusters: []MonothreadTopicCluster{},
	}
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				res.ConversationID = strings.TrimSpace(string(f.Bytes))
			}
		case 2:
			if f.WireType == WireBytes {
				if turn, terr := decodeConversationTurn(f.Bytes); terr == nil {
					res.Turns = append(res.Turns, turn)
				}
			}
		case 3:
			if f.WireType == WireBytes {
				res.OlderPageToken = strings.TrimSpace(string(f.Bytes))
			}
		case 4:
			if f.WireType == WireBytes {
				res.InFlightRequestID = strings.TrimSpace(string(f.Bytes))
			}
		case 5:
			if f.WireType == WireBytes {
				res.ActiveInteractionID = strings.TrimSpace(string(f.Bytes))
			}
		case 9:
			if f.WireType == WireBytes {
				if card := decodeMonothreadTosConsentCard(f.Bytes); card != nil {
					res.TosConsentCard = card
				}
			}
		case 10:
			if f.WireType == WireBytes {
				if card := decodeMonothreadConnectAppsCard(f.Bytes); card != nil {
					res.ConnectAppsCard = card
				}
			}
		case 13:
			if f.WireType == WireBytes {
				if cl, ok := decodeMonothreadTopicCluster(f.Bytes); ok {
					res.TopicClusters = append(res.TopicClusters, cl)
				}
			}
		}
	}
	return res, nil
}

func decodeMonothreadTosConsentCard(data []byte) *MonothreadTosConsentCard {
	fields, err := ParseFields(data)
	if err != nil {
		return nil
	}
	var c MonothreadTosConsentCard
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireVarint {
				c.TosVersionNo = int64(f.Varint)
			}
		case 2:
			if f.WireType == WireBytes {
				c.HeaderText = strings.TrimSpace(string(f.Bytes))
			}
		case 3:
			if f.WireType == WireBytes {
				c.BulletMarkdown = strings.TrimSpace(string(f.Bytes))
			}
		case 4:
			if f.WireType == WireBytes {
				c.FooterMarkdown = strings.TrimSpace(string(f.Bytes))
			}
		case 5:
			if f.WireType == WireBytes {
				c.ContinueLabel = strings.TrimSpace(string(f.Bytes))
			}
		case 6:
			if f.WireType == WireBytes {
				c.DeclineLabel = strings.TrimSpace(string(f.Bytes))
			}
		case 7:
			if f.WireType == WireBytes {
				c.AcceptedReceiptText = strings.TrimSpace(string(f.Bytes))
			}
		}
	}
	if c.HeaderText == "" && c.BulletMarkdown == "" && c.TosVersionNo == 0 {
		return nil
	}
	return &c
}

func decodeMonothreadConnectAppsCard(data []byte) *MonothreadConnectAppsCard {
	fields, err := ParseFields(data)
	if err != nil {
		return nil
	}
	var c MonothreadConnectAppsCard
	for _, f := range fields {
		if f.WireType != WireBytes {
			continue
		}
		switch f.Num {
		case 2:
			c.HeaderText = strings.TrimSpace(string(f.Bytes))
		case 3:
			c.BodyText = strings.TrimSpace(string(f.Bytes))
		case 4:
			c.FooterMarkdown = strings.TrimSpace(string(f.Bytes))
		case 5:
			c.ConnectLabel = strings.TrimSpace(string(f.Bytes))
		case 6:
			c.DeclineLabel = strings.TrimSpace(string(f.Bytes))
		case 7:
			c.ConnectedReceiptText = strings.TrimSpace(string(f.Bytes))
		}
	}
	if c.HeaderText == "" && c.BodyText == "" {
		return nil
	}
	return &c
}

func decodeMonothreadTopicCluster(data []byte) (MonothreadTopicCluster, bool) {
	fields, err := ParseFields(data)
	if err != nil {
		return MonothreadTopicCluster{}, false
	}
	var cl MonothreadTopicCluster
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				cl.ClusterID = strings.TrimSpace(string(f.Bytes))
			}
		case 2:
			if f.WireType == WireBytes {
				cl.Label = strings.TrimSpace(string(f.Bytes))
			}
		case 3:
			if f.WireType == WireBytes {
				cl.StartRequestID = strings.TrimSpace(string(f.Bytes))
			}
		case 4:
			if f.WireType == WireBytes {
				cl.EndRequestID = strings.TrimSpace(string(f.Bytes))
			}
		case 5:
			if f.WireType == WireVarint {
				cl.TurnCount = int32(f.Varint)
			}
		case 6:
			if f.WireType == WireBytes {
				cl.StartUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 7:
			if f.WireType == WireBytes {
				cl.EndUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 8:
			if f.WireType == WireVarint {
				cl.LabelSource = int32(f.Varint)
			}
		}
	}
	if cl.ClusterID == "" && cl.Label == "" {
		return MonothreadTopicCluster{}, false
	}
	return cl, true
}

// =========================================================================
// Vega Tasks (Gemini 1.156 백그라운드 에이전트 태스크 & 실행 이력)
// =========================================================================

// VegaTaskStatus 열거형 (VegaTask.Status)
const (
	VegaTaskStatusUnspecified int32 = 0
	VegaTaskStatusActive      int32 = 1
	VegaTaskStatusPaused      int32 = 2
	VegaTaskStatusCompleted   int32 = 3
)

// VegaTaskRunState 열거형 (VegaTaskRunState)
const (
	VegaRunStateUnspecified int32 = 0
	VegaRunStateQueued      int32 = 1
	VegaRunStateRunning     int32 = 2
	VegaRunStateNeedsInput  int32 = 3
	VegaRunStateCompleted   int32 = 4
	VegaRunStateFailed      int32 = 5
	VegaRunStateStopped     int32 = 6
)

// VegaTaskControl 열거형 (VegaTaskControl)
const (
	VegaTaskControlUnspecified int32 = 0
	VegaTaskControlPause       int32 = 1
	VegaTaskControlResume      int32 = 2
	VegaTaskControlRunNow      int32 = 3
	VegaTaskControlDelete      int32 = 4
)

// VegaRunControl 열거형 (VegaRunControl)
const (
	VegaRunControlUnspecified int32 = 0
	VegaRunControlStop        int32 = 1
	VegaRunControlRetry       int32 = 2 // 1.159 추가
)

// VegaTaskStatusLabel은 VegaTask.status 코드를 문자열로 변환한다.
func VegaTaskStatusLabel(s int32) string {
	switch s {
	case VegaTaskStatusActive:
		return "active"
	case VegaTaskStatusPaused:
		return "paused"
	case VegaTaskStatusCompleted:
		return "completed"
	default:
		return "unspecified"
	}
}

// VegaRunStateLabel은 VegaTaskRunState 코드를 문자열로 변환한다.
func VegaRunStateLabel(s int32) string {
	switch s {
	case VegaRunStateQueued:
		return "queued"
	case VegaRunStateRunning:
		return "running"
	case VegaRunStateNeedsInput:
		return "needs_input"
	case VegaRunStateCompleted:
		return "completed"
	case VegaRunStateFailed:
		return "failed"
	case VegaRunStateStopped:
		return "stopped"
	default:
		return "unspecified"
	}
}

// VegaStepStateLabel은 VegaTrajectoryStep.StepState 코드를 문자열로 변환한다.
func VegaStepStateLabel(s int32) string {
	switch s {
	case 1:
		return "in_progress"
	case 2:
		return "done"
	case 3:
		return "waiting_for_input"
	case 4:
		return "failed"
	default:
		return "unspecified"
	}
}

// VegaTask는 백그라운드 에이전트 태스크(일회성/반복) 정의다.
type VegaTask struct {
	TaskID          string `json:"task_id"`
	Revision        int64  `json:"revision,omitempty"`
	Title           string `json:"title"`
	Description     string `json:"description,omitempty"`
	Status          int32  `json:"status,omitempty"`
	StatusLabel     string `json:"status_label,omitempty"`
	ScheduleSummary string `json:"schedule_summary,omitempty"`
	NextRunUnix     int64  `json:"next_run_unix,omitempty"`
	CreatedUnix     int64  `json:"created_unix,omitempty"`
	UpdatedUnix     int64  `json:"updated_unix,omitempty"`
	PrimaryKind     int32  `json:"primary_kind,omitempty"`
	ConversationID  string `json:"conversation_id,omitempty"`
	SupportsRunNow  bool   `json:"supports_run_now,omitempty"`
	Source          int32  `json:"source,omitempty"`
}

// VegaChoiceOption은 VegaPendingInput 선택지 항목이다.
type VegaChoiceOption struct {
	OptionID string `json:"option_id"`
	Label    string `json:"label"`
	Subtitle string `json:"subtitle,omitempty"`
}

// VegaPendingInput은 사용자 확인/선택을 기다리는 에이전트 입력 요청이다.
type VegaPendingInput struct {
	InputID         string             `json:"input_id"`
	ActionChipLabel string             `json:"action_chip_label,omitempty"`
	Prompt          string             `json:"prompt,omitempty"`
	Options         []VegaChoiceOption `json:"options,omitempty"`
	AllowFreeText   bool               `json:"allow_free_text,omitempty"`
	ReviewHeading   string             `json:"review_heading,omitempty"`
	ConfirmLabel    string             `json:"confirm_label,omitempty"`
	PendingHash     string             `json:"pending_hash,omitempty"`
}

// VegaTrajectoryStep은 에이전트 실행 단계(Trajectory) 단일 항목이다.
type VegaTrajectoryStep struct {
	State             int32  `json:"state,omitempty"`
	StateLabel        string `json:"state_label,omitempty"`
	TimestampUnix     int64  `json:"timestamp_unix,omitempty"`
	Text              string `json:"text,omitempty"`
	Kind              int32  `json:"kind,omitempty"`
	Detail            string `json:"detail,omitempty"`
	NarrationMarkdown string `json:"narration_markdown,omitempty"`
	IconHint          string `json:"icon_hint,omitempty"`
}

// VegaTaskRun은 에이전트 태스크의 단일 실행 인스턴스다.
type VegaTaskRun struct {
	RunID                string               `json:"run_id"`
	TaskID               string               `json:"task_id,omitempty"`
	Revision             int64                `json:"revision,omitempty"`
	Title                string               `json:"title"`
	Recurring            bool                 `json:"recurring,omitempty"`
	State                int32                `json:"state,omitempty"`
	StateLabel           string               `json:"state_label,omitempty"`
	ActivityKind         int32                `json:"activity_kind,omitempty"`
	ActivityText         string               `json:"activity_text,omitempty"`
	Summary              string               `json:"summary,omitempty"`
	PendingInput         *VegaPendingInput    `json:"pending_input,omitempty"`
	CreatedUnix          int64                `json:"created_unix,omitempty"`
	StartedUnix          int64                `json:"started_unix,omitempty"`
	EndedUnix            int64                `json:"ended_unix,omitempty"`
	UpdatedUnix          int64                `json:"updated_unix,omitempty"`
	Steps                []VegaTrajectoryStep `json:"steps,omitempty"`
	PrimaryKind          int32                `json:"primary_kind,omitempty"`
	ConversationID       string               `json:"conversation_id,omitempty"`
	SourceConversationID string               `json:"source_conversation_id,omitempty"`
	Source               int32                `json:"source,omitempty"`
	CanRetry             bool                 `json:"can_retry,omitempty"` // 1.159 추가
}

// ListVegaTasksResult는 ListVegaTasks 응답 결과다.
type ListVegaTasksResult struct {
	Tasks         []VegaTask `json:"tasks"`
	NextPageToken string     `json:"next_page_token,omitempty"`
	TotalSize     int32      `json:"total_size,omitempty"`
}

// ListVegaTaskRunsResult는 ListVegaTaskRuns 응답 결과다.
type ListVegaTaskRunsResult struct {
	Runs          []VegaTaskRun `json:"runs"`
	NextPageToken string        `json:"next_page_token,omitempty"`
}

// VegaTaskActionParams는 ApplyVegaTaskAction 요청 파라미터다.
type VegaTaskActionParams struct {
	ClientActionID   string `json:"client_action_id,omitempty"`
	TaskID           string `json:"task_id,omitempty"`
	RunID            string `json:"run_id,omitempty"`
	ExpectedRevision int64  `json:"expected_revision,omitempty"`
	// Action: "pause", "resume", "run_now", "delete", "stop_run", "retry_run", "steer_run", "respond_to_input"
	Action           string `json:"action"`
	SteerMessage     string `json:"steer_message,omitempty"`
	InputID          string `json:"input_id,omitempty"`
	SelectedOptionID string `json:"selected_option_id,omitempty"`
	FreeText         string `json:"free_text,omitempty"`
	Confirmed        bool   `json:"confirmed,omitempty"`
	PendingHash      string `json:"pending_hash,omitempty"`
}

// VegaTaskActionResult는 ApplyVegaTaskAction 응답 결과다.
type VegaTaskActionResult struct {
	ClientActionID string       `json:"client_action_id,omitempty"`
	Code           int32        `json:"code,omitempty"`
	Message        string       `json:"message,omitempty"`
	Task           *VegaTask    `json:"task,omitempty"`
	Run            *VegaTaskRun `json:"run,omitempty"`
}

// EncodeListVegaTasksRequest는 ListVegaTasksRequest를 인코딩한다.
//
//	1: bool scheduled_only
//	2: int32 page_size
//	3: string page_token
//	100: RequestMetadata request_metadata
func EncodeListVegaTasksRequest(metadata []byte, scheduledOnly bool, pageSize int32, pageToken string) []byte {
	b := NewBuilder()
	if scheduledOnly {
		b.AppendBool(1, true)
	}
	if pageSize <= 0 {
		pageSize = 30
	}
	b.AppendInt32(2, pageSize)
	if pt := strings.TrimSpace(pageToken); pt != "" {
		b.AppendString(3, pt)
	}
	if len(metadata) > 0 {
		b.AppendMessage(100, metadata)
	}
	return b.Bytes()
}

// DecodeListVegaTasksResponse는 ListVegaTasksResponse를 디코딩한다.
func DecodeListVegaTasksResponse(data []byte) (*ListVegaTasksResult, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	res := &ListVegaTasksResult{Tasks: []VegaTask{}}
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				if t, ok := decodeVegaTask(f.Bytes); ok {
					res.Tasks = append(res.Tasks, t)
				}
			}
		case 2:
			if f.WireType == WireBytes {
				res.NextPageToken = strings.TrimSpace(string(f.Bytes))
			}
		case 3:
			if f.WireType == WireVarint {
				res.TotalSize = int32(f.Varint)
			}
		}
	}
	return res, nil
}

// EncodeGetVegaTaskRequest는 GetVegaTaskRequest를 인코딩한다.
func EncodeGetVegaTaskRequest(metadata []byte, taskID string) []byte {
	b := NewBuilder()
	b.AppendString(1, strings.TrimSpace(taskID))
	if len(metadata) > 0 {
		b.AppendMessage(100, metadata)
	}
	return b.Bytes()
}

// DecodeGetVegaTaskResponse는 GetVegaTaskResponse를 디코딩한다.
func DecodeGetVegaTaskResponse(data []byte) (*VegaTask, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if f.Num == 1 && f.WireType == WireBytes {
			if t, ok := decodeVegaTask(f.Bytes); ok {
				return &t, nil
			}
		}
	}
	return nil, nil
}

// EncodeListVegaTaskRunsRequest는 ListVegaTaskRunsRequest를 인코딩한다.
//
//	1: string task_id
//	3: int32 page_size
//	4: string page_token
//	6: bool group_by_task
//	100: RequestMetadata request_metadata
func EncodeListVegaTaskRunsRequest(metadata []byte, taskID string, pageSize int32, pageToken string, groupByTask bool) []byte {
	b := NewBuilder()
	if tid := strings.TrimSpace(taskID); tid != "" {
		b.AppendString(1, tid)
	}
	if pageSize <= 0 {
		pageSize = 30
	}
	b.AppendInt32(3, pageSize)
	if pt := strings.TrimSpace(pageToken); pt != "" {
		b.AppendString(4, pt)
	}
	if groupByTask {
		b.AppendBool(6, true)
	}
	if len(metadata) > 0 {
		b.AppendMessage(100, metadata)
	}
	return b.Bytes()
}

// DecodeListVegaTaskRunsResponse는 ListVegaTaskRunsResponse를 디코딩한다.
func DecodeListVegaTaskRunsResponse(data []byte) (*ListVegaTaskRunsResult, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	res := &ListVegaTaskRunsResult{Runs: []VegaTaskRun{}}
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				if r, ok := decodeVegaTaskRun(f.Bytes); ok {
					res.Runs = append(res.Runs, r)
				}
			}
		case 2:
			if f.WireType == WireBytes {
				res.NextPageToken = strings.TrimSpace(string(f.Bytes))
			}
		}
	}
	return res, nil
}

// EncodeGetVegaTaskRunRequest는 GetVegaTaskRunRequest를 인코딩한다.
func EncodeGetVegaTaskRunRequest(metadata []byte, runID string) []byte {
	b := NewBuilder()
	b.AppendString(1, strings.TrimSpace(runID))
	if len(metadata) > 0 {
		b.AppendMessage(100, metadata)
	}
	return b.Bytes()
}

// DecodeGetVegaTaskRunResponse는 GetVegaTaskRunResponse를 디코딩한다.
func DecodeGetVegaTaskRunResponse(data []byte) (*VegaTaskRun, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if f.Num == 1 && f.WireType == WireBytes {
			if r, ok := decodeVegaTaskRun(f.Bytes); ok {
				return &r, nil
			}
		}
	}
	return nil, nil
}

// EncodeApplyVegaTaskActionRequest는 ApplyVegaTaskActionRequest를 인코딩한다.
func EncodeApplyVegaTaskActionRequest(metadata []byte, p VegaTaskActionParams) []byte {
	act := NewBuilder()
	if cid := strings.TrimSpace(p.ClientActionID); cid != "" {
		act.AppendString(1, cid)
	}
	if tid := strings.TrimSpace(p.TaskID); tid != "" {
		act.AppendString(2, tid)
	}
	if rid := strings.TrimSpace(p.RunID); rid != "" {
		act.AppendString(3, rid)
	}
	if p.ExpectedRevision > 0 {
		act.AppendInt64(4, p.ExpectedRevision)
	}
	switch strings.ToLower(strings.TrimSpace(p.Action)) {
	case "pause":
		act.AppendInt32(6, VegaTaskControlPause)
	case "resume":
		act.AppendInt32(6, VegaTaskControlResume)
	case "run_now":
		act.AppendInt32(6, VegaTaskControlRunNow)
	case "delete":
		act.AppendInt32(6, VegaTaskControlDelete)
	case "stop", "stop_run":
		act.AppendInt32(7, VegaRunControlStop)
	case "retry", "retry_run":
		act.AppendInt32(7, VegaRunControlRetry)
	case "respond_to_input", "respond":
		ans := NewBuilder()
		if p.InputID != "" {
			ans.AppendString(1, p.InputID)
		}
		if p.SelectedOptionID != "" {
			ans.AppendString(2, p.SelectedOptionID)
		}
		if p.FreeText != "" {
			ans.AppendString(3, p.FreeText)
		}
		if p.Confirmed {
			ans.AppendBool(4, true)
		}
		if p.PendingHash != "" {
			ans.AppendString(5, p.PendingHash)
		}
		act.AppendMessage(8, ans.Bytes())
	case "steer", "steer_run":
		st := NewBuilder()
		if msg := strings.TrimSpace(p.SteerMessage); msg != "" {
			st.AppendString(1, msg)
		}
		act.AppendMessage(9, st.Bytes())
	}

	b := NewBuilder()
	b.AppendMessage(1, act.Bytes())
	if len(metadata) > 0 {
		b.AppendMessage(100, metadata)
	}
	return b.Bytes()
}

// DecodeApplyVegaTaskActionResponse는 ApplyVegaTaskActionResponse를 디코딩한다.
func DecodeApplyVegaTaskActionResponse(data []byte) (*VegaTaskActionResult, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	res := &VegaTaskActionResult{}
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				res.ClientActionID = strings.TrimSpace(string(f.Bytes))
			}
		case 2:
			if f.WireType == WireVarint {
				res.Code = int32(f.Varint)
			}
		case 3:
			if f.WireType == WireBytes {
				res.Message = strings.TrimSpace(string(f.Bytes))
			}
		case 4: // VegaTaskUpdate (1: task, 2: run)
			if f.WireType == WireBytes {
				uf, _ := ParseFields(f.Bytes)
				for _, u := range uf {
					if u.WireType != WireBytes {
						continue
					}
					switch u.Num {
					case 1:
						if t, ok := decodeVegaTask(u.Bytes); ok {
							res.Task = &t
						}
					case 2:
						if r, ok := decodeVegaTaskRun(u.Bytes); ok {
							res.Run = &r
						}
					}
				}
			}
		}
	}
	return res, nil
}

func decodeVegaTask(data []byte) (VegaTask, bool) {
	fields, err := ParseFields(data)
	if err != nil {
		return VegaTask{}, false
	}
	var t VegaTask
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				t.TaskID = strings.TrimSpace(string(f.Bytes))
			}
		case 2:
			if f.WireType == WireVarint {
				t.Revision = int64(f.Varint)
			}
		case 3:
			if f.WireType == WireBytes {
				t.Title = strings.TrimSpace(string(f.Bytes))
			}
		case 4:
			if f.WireType == WireBytes {
				t.Description = strings.TrimSpace(string(f.Bytes))
			}
		case 5:
			if f.WireType == WireVarint {
				t.Status = int32(f.Varint)
			}
		case 6: // VegaTaskSchedule (11: summary)
			if f.WireType == WireBytes {
				sf, _ := ParseFields(f.Bytes)
				for _, s := range sf {
					if s.Num == 11 && s.WireType == WireBytes {
						t.ScheduleSummary = strings.TrimSpace(string(s.Bytes))
					}
				}
			}
		case 7:
			if f.WireType == WireBytes {
				t.NextRunUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 8:
			if f.WireType == WireBytes {
				t.CreatedUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 9:
			if f.WireType == WireBytes {
				t.UpdatedUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 14:
			if f.WireType == WireVarint {
				t.PrimaryKind = int32(f.Varint)
			}
		case 101:
			if f.WireType == WireBytes {
				t.ConversationID = strings.TrimSpace(string(f.Bytes))
			}
		case 102:
			if f.WireType == WireVarint {
				t.SupportsRunNow = f.Varint != 0
			}
		case 103:
			if f.WireType == WireVarint {
				t.Source = int32(f.Varint)
			}
		}
	}
	t.StatusLabel = VegaTaskStatusLabel(t.Status)
	if t.TaskID == "" && t.Title == "" {
		return VegaTask{}, false
	}
	return t, true
}

func decodeVegaTaskRun(data []byte) (VegaTaskRun, bool) {
	fields, err := ParseFields(data)
	if err != nil {
		return VegaTaskRun{}, false
	}
	var r VegaTaskRun
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				r.RunID = strings.TrimSpace(string(f.Bytes))
			}
		case 2:
			if f.WireType == WireBytes {
				r.TaskID = strings.TrimSpace(string(f.Bytes))
			}
		case 3:
			if f.WireType == WireVarint {
				r.Revision = int64(f.Varint)
			}
		case 4:
			if f.WireType == WireBytes {
				r.Title = strings.TrimSpace(string(f.Bytes))
			}
		case 5:
			if f.WireType == WireVarint {
				r.Recurring = f.Varint != 0
			}
		case 6:
			if f.WireType == WireVarint {
				r.State = int32(f.Varint)
			}
		case 7: // VegaActivityStatus (1: kind, 2: text)
			if f.WireType == WireBytes {
				af, _ := ParseFields(f.Bytes)
				for _, a := range af {
					switch a.Num {
					case 1:
						if a.WireType == WireVarint {
							r.ActivityKind = int32(a.Varint)
						}
					case 2:
						if a.WireType == WireBytes {
							r.ActivityText = strings.TrimSpace(string(a.Bytes))
						}
					}
				}
			}
		case 8:
			if f.WireType == WireBytes {
				r.Summary = strings.TrimSpace(string(f.Bytes))
			}
		case 9:
			if f.WireType == WireBytes {
				if pi := decodeVegaPendingInput(f.Bytes); pi != nil {
					r.PendingInput = pi
				}
			}
		case 11:
			if f.WireType == WireBytes {
				r.CreatedUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 12:
			if f.WireType == WireBytes {
				r.StartedUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 13:
			if f.WireType == WireBytes {
				r.EndedUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 14:
			if f.WireType == WireBytes {
				r.UpdatedUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 15:
			if f.WireType == WireBytes {
				if st, ok := decodeVegaTrajectoryStep(f.Bytes); ok {
					r.Steps = append(r.Steps, st)
				}
			}
		case 18:
			if f.WireType == WireVarint {
				r.PrimaryKind = int32(f.Varint)
			}
		case 101:
			if f.WireType == WireBytes {
				r.ConversationID = strings.TrimSpace(string(f.Bytes))
			}
		case 103:
			if f.WireType == WireVarint {
				r.Source = int32(f.Varint)
			}
		case 106:
			if f.WireType == WireVarint {
				r.CanRetry = f.Varint != 0
			}
		case 107:
			if f.WireType == WireBytes {
				r.SourceConversationID = strings.TrimSpace(string(f.Bytes))
			}
		}
	}
	r.StateLabel = VegaRunStateLabel(r.State)
	if r.RunID == "" && r.Title == "" {
		return VegaTaskRun{}, false
	}
	return r, true
}

func decodeVegaTrajectoryStep(data []byte) (VegaTrajectoryStep, bool) {
	fields, err := ParseFields(data)
	if err != nil {
		return VegaTrajectoryStep{}, false
	}
	var st VegaTrajectoryStep
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireVarint {
				st.State = int32(f.Varint)
			}
		case 2:
			if f.WireType == WireBytes {
				st.TimestampUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 3:
			if f.WireType == WireBytes {
				st.Text = strings.TrimSpace(string(f.Bytes))
			}
		case 101:
			if f.WireType == WireVarint {
				st.Kind = int32(f.Varint)
			}
		case 102:
			if f.WireType == WireBytes {
				st.Detail = strings.TrimSpace(string(f.Bytes))
			}
		case 103:
			if f.WireType == WireBytes {
				st.NarrationMarkdown = strings.TrimSpace(string(f.Bytes))
			}
		case 104:
			if f.WireType == WireBytes {
				st.IconHint = strings.TrimSpace(string(f.Bytes))
			}
		}
	}
	st.StateLabel = VegaStepStateLabel(st.State)
	if st.Text == "" && st.Detail == "" && st.NarrationMarkdown == "" {
		return VegaTrajectoryStep{}, false
	}
	return st, true
}

func decodeVegaPendingInput(data []byte) *VegaPendingInput {
	fields, err := ParseFields(data)
	if err != nil {
		return nil
	}
	var pi VegaPendingInput
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				pi.InputID = strings.TrimSpace(string(f.Bytes))
			}
		case 2:
			if f.WireType == WireBytes {
				pi.ActionChipLabel = strings.TrimSpace(string(f.Bytes))
			}
		case 3: // VegaChoiceInput (2: prompt, 3: options, 4: allow_free_text)
			if f.WireType == WireBytes {
				cf, _ := ParseFields(f.Bytes)
				for _, c := range cf {
					switch c.Num {
					case 2:
						if c.WireType == WireBytes {
							pi.Prompt = strings.TrimSpace(string(c.Bytes))
						}
					case 3:
						if c.WireType == WireBytes {
							of, _ := ParseFields(c.Bytes)
							var opt VegaChoiceOption
							for _, o := range of {
								if o.WireType != WireBytes {
									continue
								}
								switch o.Num {
								case 1:
									opt.OptionID = strings.TrimSpace(string(o.Bytes))
								case 2:
									opt.Label = strings.TrimSpace(string(o.Bytes))
								case 3:
									opt.Subtitle = strings.TrimSpace(string(o.Bytes))
								}
							}
							if opt.OptionID != "" || opt.Label != "" {
								pi.Options = append(pi.Options, opt)
							}
						}
					case 4:
						if c.WireType == WireVarint {
							pi.AllowFreeText = c.Varint != 0
						}
					}
				}
			}
		case 4: // VegaReviewInput (1: heading, 3: confirm_label)
			if f.WireType == WireBytes {
				rf, _ := ParseFields(f.Bytes)
				for _, rv := range rf {
					if rv.WireType != WireBytes {
						continue
					}
					switch rv.Num {
					case 1:
						pi.ReviewHeading = strings.TrimSpace(string(rv.Bytes))
					case 3:
						pi.ConfirmLabel = strings.TrimSpace(string(rv.Bytes))
					}
				}
			}
		case 5:
			if f.WireType == WireBytes {
				pi.PendingHash = strings.TrimSpace(string(f.Bytes))
			}
		}
	}
	if pi.InputID == "" && pi.Prompt == "" && pi.ReviewHeading == "" {
		return nil
	}
	return &pi
}
