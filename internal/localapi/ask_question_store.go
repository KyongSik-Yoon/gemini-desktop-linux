package localapi

import (
	"reflect"
	"strings"
	"time"

	"github.com/sam/gemini-remote-linux/internal/proto"
)

const askQuestionsFile = "ask_questions.json"
const maxStoredAskQuestions = 256

type StoredAskQuestion struct {
	ConversationID string                   `json:"conversation_id"`
	RequestID      string                   `json:"request_id,omitempty"`
	ResponseID     string                   `json:"response_id,omitempty"`
	CallID         string                   `json:"call_id,omitempty"`
	ModelText      string                   `json:"model_text,omitempty"`
	AskQuestion    *proto.AskQuestionPrompt `json:"ask_question"`
	SavedAtUnix    int64                    `json:"saved_at_unix"`
}

func cloneAskQuestionPrompt(p *proto.AskQuestionPrompt) *proto.AskQuestionPrompt {
	if p == nil {
		return nil
	}
	cp := *p
	if p.Questions != nil {
		cp.Questions = make([]proto.AskQuestionItem, len(p.Questions))
		for i, q := range p.Questions {
			cq := q
			if q.Options != nil {
				cq.Options = append([]proto.AskQuestionOption(nil), q.Options...)
			}
			cp.Questions[i] = cq
		}
	}
	return &cp
}

func (st *WorkspaceStore) SaveAskQuestion(convID, reqID, respID, modelText string, prompt *proto.AskQuestionPrompt) {
	convID = strings.TrimSpace(convID)
	reqID = strings.TrimSpace(reqID)
	respID = strings.TrimSpace(respID)
	if convID == "" || prompt == nil || len(prompt.Questions) == 0 {
		return
	}
	callID := strings.TrimSpace(prompt.CallID)
	entry := StoredAskQuestion{
		ConversationID: convID,
		RequestID:      reqID,
		ResponseID:     respID,
		CallID:         callID,
		ModelText:      modelText,
		AskQuestion:    cloneAskQuestionPrompt(prompt),
		SavedAtUnix:    time.Now().Unix(),
	}

	st.mu.Lock()
	defer st.mu.Unlock()

	for i := range st.askQuestions {
		existing := &st.askQuestions[i]
		if existing.ConversationID != convID {
			continue
		}
		matched := (callID != "" && existing.CallID == callID) ||
			(reqID != "" && existing.RequestID == reqID) ||
			(respID != "" && existing.ResponseID == respID)
		if !matched {
			continue
		}
		if existing.RequestID == entry.RequestID &&
			existing.ResponseID == entry.ResponseID &&
			existing.CallID == entry.CallID &&
			existing.ModelText == entry.ModelText &&
			reflect.DeepEqual(existing.AskQuestion, entry.AskQuestion) {
			return
		}
		*existing = entry
		_ = st.saveFileLocked(askQuestionsFile, st.askQuestions)
		return
	}

	st.askQuestions = append(st.askQuestions, entry)
	if len(st.askQuestions) > maxStoredAskQuestions {
		st.askQuestions = st.askQuestions[len(st.askQuestions)-maxStoredAskQuestions:]
	}
	_ = st.saveFileLocked(askQuestionsFile, st.askQuestions)
}

func (st *WorkspaceStore) EnrichTurnsAskQuestions(convID string, turns []proto.ConversationTurn) {
	convID = strings.TrimSpace(convID)
	if convID == "" || len(turns) == 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range turns {
		turn := &turns[i]
		if turn.ConversationID != "" && strings.TrimSpace(turn.ConversationID) != convID {
			continue
		}
		if turn.AskQuestion != nil {
			continue
		}
		var askCallIDs []string
		hasAskActivity := false
		for _, a := range turn.ToolActivities {
			if a.Name == "ask_question" || a.ToolName == "ask_question" || a.Namespace == "ask_question" {
				hasAskActivity = true
				if id := strings.TrimSpace(a.ID); id != "" {
					askCallIDs = append(askCallIDs, id)
				}
			}
		}
		if !turn.AwaitingInput && !hasAskActivity {
			continue
		}

		var matched *StoredAskQuestion
		for _, id := range askCallIDs {
			for j := len(st.askQuestions) - 1; j >= 0; j-- {
				e := &st.askQuestions[j]
				if e.ConversationID == convID && e.CallID == id && e.AskQuestion != nil {
					matched = e
					break
				}
			}
			if matched != nil {
				break
			}
		}
		if matched == nil && strings.TrimSpace(turn.RequestID) != "" {
			reqID := strings.TrimSpace(turn.RequestID)
			for j := len(st.askQuestions) - 1; j >= 0; j-- {
				e := &st.askQuestions[j]
				if e.ConversationID == convID && e.RequestID != "" && e.RequestID == reqID && e.AskQuestion != nil {
					matched = e
					break
				}
			}
		}
		if matched == nil && strings.TrimSpace(turn.ResponseID) != "" {
			respID := strings.TrimSpace(turn.ResponseID)
			for j := len(st.askQuestions) - 1; j >= 0; j-- {
				e := &st.askQuestions[j]
				if e.ConversationID == convID && e.ResponseID != "" && e.ResponseID == respID && e.AskQuestion != nil {
					matched = e
					break
				}
			}
		}
		if matched == nil {
			continue
		}
		turn.AskQuestion = cloneAskQuestionPrompt(matched.AskQuestion)
		if strings.TrimSpace(turn.ModelText) == "" && matched.ModelText != "" {
			turn.ModelText = matched.ModelText
		}
	}
}

func (st *WorkspaceStore) DeleteAskQuestions(convID string) {
	convID = strings.TrimSpace(convID)
	if convID == "" {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	filtered := make([]StoredAskQuestion, 0, len(st.askQuestions))
	changed := false
	for _, e := range st.askQuestions {
		if e.ConversationID == convID {
			changed = true
			continue
		}
		filtered = append(filtered, e)
	}
	if !changed {
		return
	}
	st.askQuestions = filtered
	_ = st.saveFileLocked(askQuestionsFile, st.askQuestions)
}
