package proto

import "testing"

func TestEncodeDecodeGetMonothreadConversation(t *testing.T) {
	metaB := NewBuilder()
	metaB.AppendString(7, "ko-KR")
	meta := metaB.Bytes()

	req := EncodeGetMonothreadConversationRequest(meta, "c_mono_1", 25, "tok_prev", true)
	fields, err := ParseFields(req)
	if err != nil {
		t.Fatalf("ParseFields(req): %v", err)
	}
	var gotID, gotTok string
	var gotSize int32
	var gotClusters bool
	for _, f := range fields {
		switch f.Num {
		case 1:
			gotID = string(f.Bytes)
		case 2:
			gotSize = int32(f.Varint)
		case 3:
			gotTok = string(f.Bytes)
		case 10:
			gotClusters = f.Varint != 0
		}
	}
	if gotID != "c_mono_1" || gotSize != 25 || gotTok != "tok_prev" || !gotClusters {
		t.Fatalf("unexpected encoded request: id=%q size=%d tok=%q clusters=%v", gotID, gotSize, gotTok, gotClusters)
	}

	// 합성 응답 디코딩 검증
	tsB := NewBuilder()
	tsB.AppendInt64(1, 1797400000)
	ts := tsB.Bytes()

	clusterB := NewBuilder()
	clusterB.AppendString(1, "cl_1")
	clusterB.AppendString(2, "Morning Brief")
	clusterB.AppendString(3, "req_1")
	clusterB.AppendString(4, "req_2")
	clusterB.AppendInt32(5, 2)
	clusterB.AppendMessage(6, ts)
	clusterB.AppendMessage(7, ts)
	clusterB.AppendInt32(8, 2)

	tosB := NewBuilder()
	tosB.AppendInt64(1, 3)
	tosB.AppendString(2, "Meet Gemini Agent")
	tosB.AppendString(3, "- Proactive help")
	tosB.AppendString(5, "Continue")

	respB := NewBuilder()
	respB.AppendString(1, "c_mono_1")
	respB.AppendString(3, "older_tok")
	respB.AppendString(4, "req_live")
	respB.AppendMessage(9, tosB.Bytes())
	respB.AppendMessage(13, clusterB.Bytes())

	got, err := DecodeGetMonothreadConversationResponse(respB.Bytes())
	if err != nil {
		t.Fatalf("DecodeGetMonothreadConversationResponse: %v", err)
	}
	if got.ConversationID != "c_mono_1" || got.OlderPageToken != "older_tok" || got.InFlightRequestID != "req_live" {
		t.Fatalf("unexpected monothread header: %+v", got)
	}
	if got.TosConsentCard == nil || got.TosConsentCard.TosVersionNo != 3 || got.TosConsentCard.HeaderText != "Meet Gemini Agent" {
		t.Fatalf("unexpected tos card: %+v", got.TosConsentCard)
	}
	if len(got.TopicClusters) != 1 || got.TopicClusters[0].Label != "Morning Brief" || got.TopicClusters[0].TurnCount != 2 {
		t.Fatalf("unexpected topic clusters: %+v", got.TopicClusters)
	}
}

func TestVegaTasksAndRunsCodec(t *testing.T) {
	metaB := NewBuilder()
	metaB.AppendString(7, "ko-KR")
	meta := metaB.Bytes()

	// ListVegaTasks
	req := EncodeListVegaTasksRequest(meta, true, 15, "p2")
	rf, err := ParseFields(req)
	if err != nil {
		t.Fatalf("ParseFields(list tasks): %v", err)
	}
	var hasMeta bool
	for _, f := range rf {
		if f.Num == 100 && f.WireType == WireBytes {
			hasMeta = true
		}
	}
	if !hasMeta {
		t.Fatalf("expected request_metadata at field 100")
	}

	schedB := NewBuilder()
	schedB.AppendString(11, "Every day at 8:00 AM")

	taskB := NewBuilder()
	taskB.AppendString(1, "task_1")
	taskB.AppendInt64(2, 4)
	taskB.AppendString(3, "Daily Tech Digest")
	taskB.AppendString(4, "Summarize top releases")
	taskB.AppendInt32(5, VegaTaskStatusActive)
	taskB.AppendMessage(6, schedB.Bytes())
	taskB.AppendString(101, "c_task_1")
	taskB.AppendBool(102, true)
	taskBytes := taskB.Bytes()

	listRespB := NewBuilder()
	listRespB.AppendMessage(1, taskBytes)
	listRespB.AppendString(2, "next_t")
	listRespB.AppendInt32(3, 1)

	tasksRes, err := DecodeListVegaTasksResponse(listRespB.Bytes())
	if err != nil {
		t.Fatalf("DecodeListVegaTasksResponse: %v", err)
	}
	if len(tasksRes.Tasks) != 1 || tasksRes.Tasks[0].TaskID != "task_1" || tasksRes.Tasks[0].StatusLabel != "active" || tasksRes.Tasks[0].ScheduleSummary != "Every day at 8:00 AM" || !tasksRes.Tasks[0].SupportsRunNow {
		t.Fatalf("unexpected tasks result: %+v", tasksRes)
	}

	// ListVegaTaskRuns + PendingInput + TrajectoryStep
	actB := NewBuilder()
	actB.AppendInt32(1, 3)
	actB.AppendString(2, "Searching the web")

	stepB := NewBuilder()
	stepB.AppendInt32(1, 2)
	stepB.AppendString(3, "Checked release notes")
	stepB.AppendString(103, "Found Gemini 1.156")

	optB := NewBuilder()
	optB.AppendString(1, "opt_yes")
	optB.AppendString(2, "Approve")

	choiceB := NewBuilder()
	choiceB.AppendString(2, "Send email?")
	choiceB.AppendMessage(3, optB.Bytes())
	choiceB.AppendBool(4, true)

	piB := NewBuilder()
	piB.AppendString(1, "inp_1")
	piB.AppendString(2, "Review")
	piB.AppendMessage(3, choiceB.Bytes())
	piB.AppendString(5, "hash_1")

	runB := NewBuilder()
	runB.AppendString(1, "run_1")
	runB.AppendString(2, "task_1")
	runB.AppendInt64(3, 2)
	runB.AppendString(4, "Daily Tech Digest")
	runB.AppendBool(5, true)
	runB.AppendInt32(6, VegaRunStateNeedsInput)
	runB.AppendMessage(7, actB.Bytes())
	runB.AppendString(8, "Waiting for confirmation")
	runB.AppendMessage(9, piB.Bytes())
	runB.AppendMessage(15, stepB.Bytes())
	runB.AppendString(101, "c_run_1")
	runBytes := runB.Bytes()

	runsRespB := NewBuilder()
	runsRespB.AppendMessage(1, runBytes)

	runsRes, err := DecodeListVegaTaskRunsResponse(runsRespB.Bytes())
	if err != nil {
		t.Fatalf("DecodeListVegaTaskRunsResponse: %v", err)
	}
	if len(runsRes.Runs) != 1 {
		t.Fatalf("expected 1 run, got %d", len(runsRes.Runs))
	}
	run := runsRes.Runs[0]
	if run.StateLabel != "needs_input" || run.ActivityText != "Searching the web" || len(run.Steps) != 1 || run.Steps[0].NarrationMarkdown != "Found Gemini 1.156" {
		t.Fatalf("unexpected run: %+v", run)
	}
	if run.PendingInput == nil || run.PendingInput.InputID != "inp_1" || len(run.PendingInput.Options) != 1 || run.PendingInput.Options[0].Label != "Approve" {
		t.Fatalf("unexpected pending input: %+v", run.PendingInput)
	}

	// ApplyVegaTaskAction
	actReq := EncodeApplyVegaTaskActionRequest(meta, VegaTaskActionParams{
		ClientActionID:   "act_1",
		TaskID:           "task_1",
		RunID:            "run_1",
		ExpectedRevision: 2,
		Action:           "stop_run",
	})
	af, err := ParseFields(actReq)
	if err != nil || len(af) < 2 {
		t.Fatalf("EncodeApplyVegaTaskActionRequest failed: %v", err)
	}

	updB := NewBuilder()
	updB.AppendMessage(2, runBytes)

	actRespB := NewBuilder()
	actRespB.AppendString(1, "act_1")
	actRespB.AppendInt32(2, 0)
	actRespB.AppendString(3, "ok")
	actRespB.AppendMessage(4, updB.Bytes())

	actRes, err := DecodeApplyVegaTaskActionResponse(actRespB.Bytes())
	if err != nil {
		t.Fatalf("DecodeApplyVegaTaskActionResponse: %v", err)
	}
	if actRes.ClientActionID != "act_1" || actRes.Run == nil || actRes.Run.RunID != "run_1" {
		t.Fatalf("unexpected action result: %+v", actRes)
	}
}

// TestVegaRunRetryCodec는 1.159 추가분(can_retry #106, VEGA_RUN_CONTROL_RETRY=2)의 와이어 위치를 고정한다.
func TestVegaRunRetryCodec(t *testing.T) {
	runB := NewBuilder()
	runB.AppendString(1, "run_f")
	runB.AppendInt32(6, VegaRunStateFailed)
	runB.AppendBool(106, true)
	respB := NewBuilder()
	respB.AppendMessage(1, runB.Bytes())
	res, err := DecodeListVegaTaskRunsResponse(respB.Bytes())
	if err != nil || len(res.Runs) != 1 {
		t.Fatalf("DecodeListVegaTaskRunsResponse: res=%+v err=%v", res, err)
	}
	if !res.Runs[0].CanRetry || res.Runs[0].StateLabel != "failed" {
		t.Fatalf("unexpected run: %+v", res.Runs[0])
	}

	for action, want := range map[string]uint64{"stop_run": 1, "retry_run": 2} {
		req := EncodeApplyVegaTaskActionRequest(nil, VegaTaskActionParams{RunID: "run_f", Action: action})
		outer, err := ParseFields(req)
		if err != nil || len(outer) != 1 || outer[0].Num != 1 {
			t.Fatalf("%s: unexpected request: %+v err=%v", action, outer, err)
		}
		inner, err := ParseFields(outer[0].Bytes)
		if err != nil {
			t.Fatalf("%s: ParseFields(action): %v", action, err)
		}
		var got uint64
		for _, f := range inner {
			if f.Num == 7 && f.WireType == WireVarint {
				got = f.Varint
			}
		}
		if got != want {
			t.Fatalf("%s: run_control = %d, want %d", action, got, want)
		}
	}
}

func TestChatQueryParamsAgentDirectMessage(t *testing.T) {
	metaB := NewBuilder()
	metaB.AppendString(7, "ko-KR")
	meta := metaB.Bytes()

	f1, _, _ := EncodeProcessQueryFrames(meta, ChatQueryParams{
		Text:               "hello agent",
		ConversationID:     "c_mono_1",
		AgentDirectMessage: true,
	})
	fields, err := ParseFields(f1)
	if err != nil {
		t.Fatalf("ParseFields(f1): %v", err)
	}
	var found bool
	for _, f := range fields {
		if f.Num != extProcessQueryInitialReq || f.WireType != WireBytes {
			continue
		}
		initFields, _ := ParseFields(f.Bytes)
		for _, inf := range initFields {
			if inf.Num != extClientGenerateFeature || inf.WireType != WireBytes {
				continue
			}
			featFields, _ := ParseFields(inf.Bytes)
			for _, ff := range featFields {
				if ff.Num != 1 || ff.WireType != WireBytes {
					continue
				}
				genFields, _ := ParseFields(ff.Bytes)
				for _, gf := range genFields {
					if gf.Num == 61 && gf.WireType == WireVarint && gf.Varint == 1 {
						found = true
					}
				}
			}
		}
	}
	if !found {
		t.Fatalf("expected is_agent_direct_message (field 61) to be set in ClientGenerateRequest")
	}
}
