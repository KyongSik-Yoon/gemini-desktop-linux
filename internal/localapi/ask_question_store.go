package localapi

import (
	"slices"
	"strings"

	"github.com/sam/gemini-remote-linux/internal/proto"
)

const (
	askQuestionsFile      = "ask_questions.json"
	maxStoredAskQuestions = 256
)

// storedAskQuestion은 어느 턴에서 무엇을 물었는지다. 서버는 저장된 턴에 질문을 남기지 않으므로,
// 여기 적어 두지 않으면 대화를 다시 열 때 질문이 사라진다.
type storedAskQuestion struct {
	ConversationID string                   `json:"conversation_id"`
	RequestID      string                   `json:"request_id"`
	Question       *proto.AskQuestionPrompt `json:"question"`
}

func (st *WorkspaceStore) SaveAskQuestion(convID, reqID string, question *proto.AskQuestionPrompt) {
	if convID == "" || reqID == "" || question == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.askQuestions = slices.DeleteFunc(st.askQuestions, func(q storedAskQuestion) bool {
		return q.ConversationID == convID && q.RequestID == reqID
	})
	st.askQuestions = append(st.askQuestions, storedAskQuestion{convID, reqID, question})
	if over := len(st.askQuestions) - maxStoredAskQuestions; over > 0 {
		st.askQuestions = slices.Delete(st.askQuestions, 0, over)
	}
	_ = st.saveFileLocked(askQuestionsFile, st.askQuestions)
}

// AttachAskQuestions는 적어 둔 질문을 저장된 턴에 되돌려 놓는다. 멈춘 턴의 질문은 더 답할 것이 아니라 건너뛴다.
func (st *WorkspaceStore) AttachAskQuestions(convID string, turns []proto.ConversationTurn) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range turns {
		turn := &turns[i]
		if turn.Aborted || turn.RequestID == "" {
			continue
		}
		for _, q := range st.askQuestions {
			if q.ConversationID != convID || q.RequestID != turn.RequestID || q.Question == nil {
				continue
			}
			turn.AskQuestion = q.Question
			if !strings.HasSuffix(turn.ModelText, q.Question.Text) {
				turn.ModelText = strings.TrimLeft(turn.ModelText+q.Question.Text, "\n")
			}
			break
		}
	}
}

func (st *WorkspaceStore) DeleteAskQuestions(convID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	before := len(st.askQuestions)
	st.askQuestions = slices.DeleteFunc(st.askQuestions, func(q storedAskQuestion) bool { return q.ConversationID == convID })
	if len(st.askQuestions) != before {
		_ = st.saveFileLocked(askQuestionsFile, st.askQuestions)
	}
}
