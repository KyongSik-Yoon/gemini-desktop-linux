package proto

import (
	"reflect"
	"testing"
)

// 아래 글은 실서버가 보낸 모양 그대로다(내용만 줄임).
const (
	askSingle = "新しいPCで使いたい開発ツールはどれですか？\n1. Neovim（軽量・高速なキーボード中心のエディタ）\n2. Docker（コンテナで開発環境を再現・分離）"
	askTwo    = "1. 어떤 방식으로 진행할까요?\n- A안 - 빠름: 하루 안에 끝\n- B안 - 균형: 3일 안에\n\n2. When do you want to go?\n- Spring (March to May)\n- Autumn (September to November)\n- Temples, shrines, and historic districts"
	askIntro  = "1. **Kyoto was the capital.**\n   - Emperor Kanmu moved it in 794.\n   - Its grid follows Chang'an.\n2. **It has 17 heritage sites.**\n   - Kinkaku-ji is one.\n   - Nijo Castle is another.\n\nLet me know a bit about your trip below."
)

func TestParseAskQuestionReadsServerText(t *testing.T) {
	call := &RemoteToolActivity{ID: "call_1", Name: "ask_question", ToolName: "ask_question", Explanation: "여행 선호도 확인"}
	two := []AskQuestionItem{
		{"어떤 방식으로 진행할까요?", []string{"A안 - 빠름: 하루 안에 끝", "B안 - 균형: 3일 안에"}},
		{"When do you want to go?", []string{"Spring (March to May)", "Autumn (September to November)", "Temples, shrines, and historic districts"}},
	}
	for _, tc := range []struct {
		name, answer, before string
		text                 string
		want                 []AskQuestionItem
	}{
		{"질문 하나", askSingle, "", askSingle, []AskQuestionItem{{"新しいPCで使いたい開発ツールはどれですか？", []string{"Neovim（軽量・高速なキーボード中心のエディタ）", "Docker（コンテナで開発環境を再現・分離）"}}}},
		{"질문 둘", askTwo, "", askTwo, two},
		{"앞의 글에 있는 목록은 질문이 아니다", askIntro + "\n\n" + askTwo, askIntro, "\n\n" + askTwo, two},
		{"앞의 글의 빈 줄이 나중에 정리돼도 질문이 잘리지 않는다", "소개\n\n목록\n\n" + askTwo, " 소개\n\n\n\n\n\n목록 \n", "\n\n" + askTwo, two},
		{"앞의 글 끝이 달라졌으면 같은 데까지만 뺀다", "가나\n\n" + askTwo, "가낙", "\n\n" + askTwo, two},
		{"어디부터 질문인지 몰라도 끝에서 읽는다", askIntro + "\n\n" + askTwo, "", "\n\n" + askTwo, two},
		{"여러 줄 질문", "골라 주세요.\n기본은 1번입니다.\n1. 예\n2. 아니요\n", "", "골라 주세요.\n기본은 1번입니다.\n1. 예\n2. 아니요\n", []AskQuestionItem{{"골라 주세요.\n기본은 1번입니다.", []string{"예", "아니요"}}}},
		{"아직 질문이 안 붙음", askIntro, askIntro, "", nil},
		{"선택지가 하나", "1. 할까요?\n- 예", "", "", nil},
		{"번호가 빈다", "골라 주세요\n1. 예\n3. 아니요", "", "", nil},
		{"질문 번호가 빈다", "1. 할까요?\n- 예\n- 아니요\n\n3. 언제?\n- 지금\n- 나중", "", "", nil},
		{"물음 없는 목록", "1. 예\n2. 아니요", "", "", nil},
		{"번호 없는 물음", "골라 주세요\n- 예\n- 아니요", "", "", nil},
		{"빈 글", "", "", "", nil},
	} {
		got := ParseAskQuestion(call, tc.answer, tc.before)
		if tc.want == nil {
			if got != nil {
				t.Errorf("%s: 카드가 없어야 함: %+v", tc.name, got)
			}
			continue
		}
		want := &AskQuestionPrompt{CallID: "call_1", Title: "여행 선호도 확인", Text: tc.text, Questions: tc.want}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s\n got=%+v\nwant=%+v", tc.name, got, want)
		}
	}
	if got := ParseAskQuestion(FindAskQuestionCall([]RemoteToolActivity{{ID: "c", ToolName: "web_search"}}), askTwo, ""); got != nil {
		t.Errorf("ask_question 을 부르지 않은 답은 카드가 아니다: %+v", got)
	}
}

func TestDecodeConversationTurnAwaitingInputWithEmptyText(t *testing.T) {
	state := NewBuilder()
	state.AppendInt32(1, 2)
	remy := NewBuilder()
	remy.AppendMessage(5, state.Bytes())
	status := NewBuilder()
	status.AppendMessage(13, remy.Bytes())

	mr := NewBuilder()
	mr.AppendString(1, "rc_empty")

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendString(4, "rc_empty")
	savedResp.AppendMessage(5, status.Bytes())
	savedResp.AppendInt32(10, 1)

	ids := NewBuilder()
	ids.AppendString(1, "c_wait")
	ids.AppendString(2, "r_wait")

	turn := NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(4, savedResp.Bytes())

	resp := NewBuilder()
	resp.AppendMessage(1, turn.Bytes())

	decoded, err := DecodeListConversationTurnsResponse(resp.Bytes())
	if err != nil || len(decoded.Turns) != 1 {
		t.Fatalf("decode failed: turns=%d err=%v", len(decoded.Turns), err)
	}
	if !decoded.Turns[0].AwaitingInput {
		t.Fatalf("expected AwaitingInput=true: %+v", decoded.Turns[0])
	}

	mrOnly := NewBuilder()
	mrOnly.AppendString(1, "rc_only")
	savedRespField10 := NewBuilder()
	savedRespField10.AppendMessage(1, mrOnly.Bytes())
	savedRespField10.AppendInt32(10, 1)
	turnField10 := NewBuilder()
	turnField10.AppendMessage(1, ids.Bytes())
	turnField10.AppendMessage(4, savedRespField10.Bytes())
	respField10 := NewBuilder()
	respField10.AppendMessage(1, turnField10.Bytes())

	decodedField10, err := DecodeListConversationTurnsResponse(respField10.Bytes())
	if err != nil || len(decodedField10.Turns) != 1 || decodedField10.Turns[0].AwaitingInput {
		t.Fatalf("expected field #10 alone not to set AwaitingInput: %+v err=%v", decodedField10, err)
	}

	savedRespRemy := NewBuilder()
	savedRespRemy.AppendMessage(1, mrOnly.Bytes())
	savedRespRemy.AppendMessage(5, status.Bytes())
	turnRemy := NewBuilder()
	turnRemy.AppendMessage(1, ids.Bytes())
	turnRemy.AppendMessage(4, savedRespRemy.Bytes())
	respRemy := NewBuilder()
	respRemy.AppendMessage(1, turnRemy.Bytes())

	decodedRemy, err := DecodeListConversationTurnsResponse(respRemy.Bytes())
	if err != nil || len(decodedRemy.Turns) != 1 || !decodedRemy.Turns[0].AwaitingInput {
		t.Fatalf("expected remy state #5.#1=2 to set AwaitingInput=true: %+v err=%v", decodedRemy, err)
	}
}

func FuzzParseAskQuestion(f *testing.F) {
	f.Add(askIntro+"\n\n"+askTwo, askIntro, "Clarifying scope")
	f.Add(askSingle, "", "Choose tool")
	f.Add("intro\n\n\n1. Q?\n- A\n- B", "intro  \n", "Title")
	f.Add("가나\n\n1. 선택?\n- 예\n- 아니요", "가낙", "제목")
	f.Add("", "", "")
	f.Add("1. Q?\n- only one", "", "Bad")
	f.Add("Prompt\n1. Opt1\n2. Opt2\n", "", "Single")

	f.Fuzz(func(t *testing.T, answer, before, title string) {
		call := &RemoteToolActivity{ID: "call_fuzz", Name: "ask_question", ToolName: "ask_question", Explanation: title}
		got := ParseAskQuestion(call, answer, before)
		if got == nil {
			return
		}
		if len(got.Questions) == 0 {
			t.Fatalf("returned prompt with empty questions: %+v", got)
		}
		if got.Text == "" {
			t.Fatalf("returned prompt with empty text: %+v", got)
		}
		if got.CallID != call.ID || got.Title != title {
			t.Fatalf("mismatched metadata: got=%+v", got)
		}
		for i, q := range got.Questions {
			if len(q.Options) < 2 {
				t.Fatalf("question %d has fewer than 2 options: %+v", i, q)
			}
			for j, opt := range q.Options {
				if opt == "" {
					t.Fatalf("question %d option %d is empty: %+v", i, j, q)
				}
			}
			if q.Prompt == "" {
				t.Fatalf("question %d has empty prompt: %+v", i, q)
			}
		}
	})
}
