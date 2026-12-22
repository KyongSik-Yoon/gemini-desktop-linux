package localapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

func buildLiveAskQuestionStatus(explanation string, stateValue int32) []byte {
	nestedInner := proto.NewBuilder()
	nestedInner.AppendString(1, "ask_question")
	nestedInner.AppendString(2, "ask_question")
	nestedF8 := proto.NewBuilder()
	nestedF8.AppendMessage(1, nestedInner.Bytes())

	tc := proto.NewBuilder()
	tc.AppendString(1, explanation)
	tc.AppendInt32(4, 1)
	tc.AppendString(5, "ask_question")
	tc.AppendMessage(8, nestedF8.Bytes())
	tc.AppendString(9, "hash_ask_question")
	tc.AppendString(10, "call_ask_1")

	state := proto.NewBuilder()
	state.AppendInt32(1, stateValue)

	remy := proto.NewBuilder()
	remy.AppendMessage(1, tc.Bytes())
	remy.AppendMessage(5, state.Bytes())

	status := proto.NewBuilder()
	status.AppendMessage(13, remy.Bytes())
	return status.Bytes()
}

func buildLiveAskQuestionProcessQueryGRPCFrame(convID, reqID, respID, explanation, markdown string) []byte {
	const extClientGenerateRespStream uint32 = 1003
	dt := proto.NewBuilder()
	dt.AppendString(1, markdown)
	mr := proto.NewBuilder()
	mr.AppendString(1, respID)
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendInt32(19, proto.CompletenessComplete)

	ids := proto.NewBuilder()
	ids.AppendString(1, convID)
	ids.AppendString(2, reqID)

	cgr := proto.NewBuilder()
	cgr.AppendMessage(1, mr.Bytes())
	cgr.AppendMessage(2, ids.Bytes())
	cgr.AppendMessage(8, buildLiveAskQuestionStatus(explanation, 2))
	cgr.AppendBool(9, true)

	stream := proto.NewBuilder()
	stream.AppendMessage(1, cgr.Bytes())

	frame := proto.NewBuilder()
	frame.AppendMessage(extClientGenerateRespStream, stream.Bytes())
	return robin.FrameGRPC(frame.Bytes())
}

func buildLiveAskQuestionTurnsGRPCFrame(convID, reqID, respID, explanation, userText string) []byte {
	emptyDt := proto.NewBuilder()
	emptyDt.AppendString(1, "")
	mr := proto.NewBuilder()
	mr.AppendString(1, respID)
	mr.AppendMessage(2, emptyDt.Bytes())
	mr.AppendString(4, "")
	mr.AppendString(7, "")

	savedQuery := proto.NewBuilder()
	savedQuery.AppendString(1, userText)
	savedReq := proto.NewBuilder()
	savedReq.AppendMessage(1, savedQuery.Bytes())

	savedResp := proto.NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendString(4, respID)
	savedResp.AppendMessage(5, buildLiveAskQuestionStatus(explanation, 2))

	ids := proto.NewBuilder()
	ids.AppendString(1, convID)
	ids.AppendString(2, reqID)

	turn := proto.NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(3, savedReq.Bytes())
	turn.AppendMessage(4, savedResp.Bytes())

	resp := proto.NewBuilder()
	resp.AppendMessage(1, turn.Bytes())
	return robin.FrameGRPC(resp.Bytes())
}

func emptyGRPCRoundTripResponse() *http.Response {
	hdr := make(http.Header)
	hdr.Set("Content-Type", "application/grpc")
	hdr.Set("Grpc-Status", "0")
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     hdr,
		Body:       io.NopCloser(bytes.NewReader(robin.FrameGRPC(nil))),
	}
}

func newIsolatedAskQuestionClient(t *testing.T, rt http.RoundTripper) (*robin.Client, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfgDir := t.TempDir()
	cli := newTestRobinClient(t, rt, nil)
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	return cli, cfgDir
}

func decodeDoneChunk(t *testing.T, body io.Reader) *proto.ChatStreamChunk {
	t.Helper()
	br := bufio.NewReader(body)
	var done *proto.ChatStreamChunk
	for {
		ev, err := readNextSSEEvent(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("SSE parse failed: %v", err)
		}
		if ev.Event == "error" {
			t.Fatalf("unexpected SSE error: %s", ev.Data)
		}
		if ev.Event == "done" {
			var ch proto.ChatStreamChunk
			if err := json.Unmarshal([]byte(ev.Data), &ch); err != nil {
				t.Fatalf("done decode failed: %v", err)
			}
			c := ch
			done = &c
		}
	}
	if done == nil {
		t.Fatal("missing done SSE event")
	}
	return done
}

func liveAskQuestionMarkdown() string {
	return "**1. Which language should we use?**\n- **Go** — fast and simple\n- **Rust** - memory safe\n- Python: rapid prototyping"
}

func TestAskQuestionChatStreamPersistsAndRehydratesTurns(t *testing.T) {
	markdown := liveAskQuestionMarkdown()
	cli, _ := newIsolatedAskQuestionClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/grpc")
		hdr.Set("Grpc-Status", "0")
		switch req.URL.Path {
		case robin.PathProcessQuery:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(buildLiveAskQuestionProcessQueryGRPCFrame("c_ask_1", "r_ask_1", "rc_ask_1", "Clarify requirements", markdown))),
			}, nil
		case robin.PathListConversationTurns:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(buildLiveAskQuestionTurnsGRPCFrame("c_ask_1", "r_ask_1", "rc_ask_1", "Clarify requirements", "Build a CLI"))),
			}, nil
		default:
			return emptyGRPCRoundTripResponse(), nil
		}
	}))

	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-ASK"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	streamRec := httptest.NewRecorder()
	srv.handleChatStream(streamRec, httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"Build a CLI"}`)))
	if streamRec.Code != http.StatusOK {
		t.Fatalf("chat stream status=%d body=%s", streamRec.Code, streamRec.Body.String())
	}
	done := decodeDoneChunk(t, streamRec.Body)
	if done.ConversationID != "c_ask_1" || done.AskQuestion == nil || done.AskQuestion.CallID != "call_ask_1" {
		t.Fatalf("unexpected done chunk: %+v", done)
	}

	turnsReq := httptest.NewRequest(http.MethodGet, "/v1/conversations/c_ask_1/turns", nil)
	turnsReq.SetPathValue("id", "c_ask_1")
	turnsRec := httptest.NewRecorder()
	srv.handleListTurns(turnsRec, turnsReq)
	if turnsRec.Code != http.StatusOK {
		t.Fatalf("list turns status=%d body=%s", turnsRec.Code, turnsRec.Body.String())
	}
	var res proto.ListConversationTurnsResult
	if err := json.Unmarshal(turnsRec.Body.Bytes(), &res); err != nil {
		t.Fatalf("list turns decode failed: %v", err)
	}
	if len(res.Turns) != 1 {
		t.Fatalf("turns len=%d", len(res.Turns))
	}
	turn := res.Turns[0]
	if turn.ModelText != markdown {
		t.Fatalf("model_text not rehydrated: got=%q want=%q", turn.ModelText, markdown)
	}
	if turn.AskQuestion == nil || turn.AskQuestion.CallID != "call_ask_1" || len(turn.AskQuestion.Questions) != 1 {
		t.Fatalf("ask_question not rehydrated: %+v", turn.AskQuestion)
	}
	q := turn.AskQuestion.Questions[0]
	if q.Prompt != "Which language should we use?" || len(q.Options) != 3 || q.Options[2].Label != "Python" || q.Options[2].Description != "rapid prototyping" {
		t.Fatalf("rehydrated question mismatch: %+v", q)
	}
}

func TestAskQuestionPersistsAcrossFreshServerInstance(t *testing.T) {
	markdown := liveAskQuestionMarkdown()
	cli, cfgDir := newIsolatedAskQuestionClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/grpc")
		hdr.Set("Grpc-Status", "0")
		switch req.URL.Path {
		case robin.PathProcessQuery:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(buildLiveAskQuestionProcessQueryGRPCFrame("c_persist", "r_persist", "rc_persist", "Persist me", markdown))),
			}, nil
		case robin.PathListConversationTurns:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(buildLiveAskQuestionTurnsGRPCFrame("c_persist", "r_persist", "rc_persist", "Persist me", "Persist this"))),
			}, nil
		default:
			return emptyGRPCRoundTripResponse(), nil
		}
	}))

	srv1 := NewServer(&config.Config{DeviceID: "TEST-DEV-ASK-1"}, cli, filepath.Join(t.TempDir(), "s1.sock"))
	streamRec := httptest.NewRecorder()
	srv1.handleChatStream(streamRec, httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"Persist this"}`)))
	decodeDoneChunk(t, streamRec.Body)
	if _, err := filepath.Abs(filepath.Join(cfgDir, "gemini-remote", askQuestionsFile)); err != nil {
		t.Fatal(err)
	}

	srv2 := NewServer(&config.Config{DeviceID: "TEST-DEV-ASK-2"}, cli, filepath.Join(t.TempDir(), "s2.sock"))
	turnsReq := httptest.NewRequest(http.MethodGet, "/v1/conversations/c_persist/turns", nil)
	turnsReq.SetPathValue("id", "c_persist")
	turnsRec := httptest.NewRecorder()
	srv2.handleListTurns(turnsRec, turnsReq)
	if turnsRec.Code != http.StatusOK {
		t.Fatalf("list turns status=%d body=%s", turnsRec.Code, turnsRec.Body.String())
	}
	var res proto.ListConversationTurnsResult
	if err := json.Unmarshal(turnsRec.Body.Bytes(), &res); err != nil || len(res.Turns) != 1 {
		t.Fatalf("turns decode failed: err=%v turns=%d", err, len(res.Turns))
	}
	if res.Turns[0].AskQuestion == nil || res.Turns[0].AskQuestion.CallID != "call_ask_1" || res.Turns[0].ModelText != markdown {
		t.Fatalf("fresh server did not rehydrate ask_question: %+v", res.Turns[0])
	}
}

func TestAskQuestionTemporaryDoesNotPersist(t *testing.T) {
	markdown := liveAskQuestionMarkdown()
	cli, _ := newIsolatedAskQuestionClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/grpc")
		hdr.Set("Grpc-Status", "0")
		if req.URL.Path == robin.PathProcessQuery {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(buildLiveAskQuestionProcessQueryGRPCFrame("c_temp", "r_temp", "rc_temp", "Temporary", markdown))),
			}, nil
		}
		return emptyGRPCRoundTripResponse(), nil
	}))

	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-ASK-TEMP"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	streamRec := httptest.NewRecorder()
	srv.handleChatStream(streamRec, httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"Temp","temporary":true}`)))
	decodeDoneChunk(t, streamRec.Body)

	turns := []proto.ConversationTurn{{
		ConversationID: "c_temp",
		RequestID:      "r_temp",
		ResponseID:     "rc_temp",
		AwaitingInput:  true,
		ToolActivities: []proto.RemoteToolActivity{{ID: "call_ask_1", Name: "ask_question"}},
	}}
	srv.store.EnrichTurnsAskQuestions("c_temp", turns)
	if turns[0].AskQuestion != nil || turns[0].ModelText != "" {
		t.Fatalf("temporary ask_question persisted: %+v", turns[0])
	}
}

func TestDeleteConversationRemovesStoredAskQuestions(t *testing.T) {
	markdown := liveAskQuestionMarkdown()
	cli, _ := newIsolatedAskQuestionClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/grpc")
		hdr.Set("Grpc-Status", "0")
		switch req.URL.Path {
		case robin.PathProcessQuery:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(buildLiveAskQuestionProcessQueryGRPCFrame("c_del", "r_del", "rc_del", "Delete me", markdown))),
			}, nil
		case robin.PathDeleteConversation:
			return emptyGRPCRoundTripResponse(), nil
		default:
			return emptyGRPCRoundTripResponse(), nil
		}
	}))

	srv := NewServer(&config.Config{DeviceID: "TEST-DEV-ASK-DEL"}, cli, filepath.Join(t.TempDir(), "s.sock"))
	streamRec := httptest.NewRecorder()
	srv.handleChatStream(streamRec, httptest.NewRequest(http.MethodPost, "/v1/chat/stream", strings.NewReader(`{"text":"Delete me"}`)))
	decodeDoneChunk(t, streamRec.Body)

	delReq := httptest.NewRequest(http.MethodDelete, "/v1/conversations/c_del", nil)
	delReq.SetPathValue("id", "c_del")
	delRec := httptest.NewRecorder()
	srv.handleDeleteConversation(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", delRec.Code, delRec.Body.String())
	}

	turns := []proto.ConversationTurn{{
		ConversationID: "c_del",
		RequestID:      "r_del",
		ResponseID:     "rc_del",
		AwaitingInput:  true,
		ToolActivities: []proto.RemoteToolActivity{{ID: "call_ask_1", Name: "ask_question"}},
	}}
	srv.store.EnrichTurnsAskQuestions("c_del", turns)
	if turns[0].AskQuestion != nil || turns[0].ModelText != "" {
		t.Fatalf("deleted conversation ask_question remained: %+v", turns[0])
	}
}

func TestStoredAskQuestionsFIFOCap(t *testing.T) {
	st := &WorkspaceStore{
		dir:           t.TempDir(),
		runningScheds: make(map[string]bool),
	}
	st.load()

	for i := 0; i < maxStoredAskQuestions+5; i++ {
		prompt := &proto.AskQuestionPrompt{
			CallID: fmt.Sprintf("call_%d", i),
			Questions: []proto.AskQuestionItem{{
				Prompt: "Which?",
				Options: []proto.AskQuestionOption{
					{Label: "A", Value: "A"},
					{Label: "B", Value: "B"},
				},
			}},
		}
		st.SaveAskQuestion(fmt.Sprintf("c_%d", i), fmt.Sprintf("r_%d", i), fmt.Sprintf("rc_%d", i), "text", prompt)
	}
	if len(st.askQuestions) != maxStoredAskQuestions {
		t.Fatalf("stored len=%d want=%d", len(st.askQuestions), maxStoredAskQuestions)
	}
	if st.askQuestions[0].ConversationID != "c_5" || st.askQuestions[len(st.askQuestions)-1].ConversationID != fmt.Sprintf("c_%d", maxStoredAskQuestions+4) {
		t.Fatalf("FIFO eviction mismatch: first=%s last=%s", st.askQuestions[0].ConversationID, st.askQuestions[len(st.askQuestions)-1].ConversationID)
	}

	evicted := []proto.ConversationTurn{{
		ConversationID: "c_0",
		AwaitingInput:  true,
		ToolActivities: []proto.RemoteToolActivity{{ID: "call_0", Name: "ask_question"}},
	}}
	st.EnrichTurnsAskQuestions("c_0", evicted)
	if evicted[0].AskQuestion != nil {
		t.Fatalf("oldest entry should be evicted: %+v", evicted[0])
	}
	kept := []proto.ConversationTurn{{
		ConversationID: "c_5",
		AwaitingInput:  true,
		ToolActivities: []proto.RemoteToolActivity{{ID: "call_5", Name: "ask_question"}},
	}}
	st.EnrichTurnsAskQuestions("c_5", kept)
	if kept[0].AskQuestion == nil || kept[0].AskQuestion.CallID != "call_5" {
		t.Fatalf("newest retained entry missing: %+v", kept[0])
	}
}

func TestEnrichTurnsAskQuestionsIgnoresUnrelatedTurns(t *testing.T) {
	st := &WorkspaceStore{
		dir:           t.TempDir(),
		runningScheds: make(map[string]bool),
	}
	st.load()
	prompt := &proto.AskQuestionPrompt{
		CallID: "call_rel",
		Questions: []proto.AskQuestionItem{{
			Prompt: "Which?",
			Options: []proto.AskQuestionOption{
				{Label: "A", Value: "A"},
				{Label: "B", Value: "B"},
			},
		}},
	}
	st.SaveAskQuestion("c_rel", "r_rel", "rc_rel", "question text", prompt)

	turns := []proto.ConversationTurn{
		{
			ConversationID: "c_rel",
			RequestID:      "r_rel",
			ResponseID:     "rc_rel",
			ToolActivities: []proto.RemoteToolActivity{{ID: "call_search", Name: "search"}},
		},
		{
			ConversationID: "c_other",
			RequestID:      "r_rel",
			ResponseID:     "rc_rel",
			AwaitingInput:  true,
			ToolActivities: []proto.RemoteToolActivity{{ID: "call_rel", Name: "ask_question"}},
		},
		{
			ConversationID: "c_rel",
			RequestID:      "r_unknown",
			ResponseID:     "rc_unknown",
			AwaitingInput:  true,
			ToolActivities: []proto.RemoteToolActivity{{ID: "call_other", Name: "ask_question"}},
		},
	}
	st.EnrichTurnsAskQuestions("c_rel", turns)
	for i, turn := range turns {
		if turn.AskQuestion != nil || turn.ModelText != "" {
			t.Fatalf("turn %d falsely enriched: %+v", i, turn)
		}
	}
}
