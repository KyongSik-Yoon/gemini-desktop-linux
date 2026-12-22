package proto

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// AskQuestionItem은 Gemini가 고르라고 한 질문 하나다. 도구의 선택지에는 설명 칸이 없어 글 하나가 곧 답이다.
type AskQuestionItem struct {
	Prompt  string   `json:"prompt"`
	Options []string `json:"options"`
}

// AskQuestionPrompt는 ask_question 도구가 사용자에게 물은 것이다.
type AskQuestionPrompt struct {
	CallID string `json:"call_id,omitempty"`
	Title  string `json:"title,omitempty"`
	// Text는 서버가 답 글 끝에 붙인 질문 부분이다. 화면은 이만큼만 카드로 바꾸고 앞의 글은 그대로 보인다.
	Text      string            `json:"text"`
	Questions []AskQuestionItem `json:"questions"`
}

var askNumberedLineRe = regexp.MustCompile(`^(\d{1,2})\. (.+)$`)

// FindAskQuestionCall은 ask_question 도구 호출을 찾는다.
func FindAskQuestionCall(activities []RemoteToolActivity) *RemoteToolActivity {
	for i := range activities {
		if activities[i].ToolName == "ask_question" || activities[i].Name == "ask_question" {
			return &activities[i]
		}
	}
	return nil
}

// ParseAskQuestion은 도구를 부른 뒤에 붙은 글(answer[from:])의 끝에서 질문을 읽는다.
//
// 서버는 질문을 데이터로 주지 않고, 도구에 넘긴 값을 정해진 모양의 글로 바꿔 답 끝에 한 번에 붙인다.
//
//	질문이 하나면      질문이 여럿이면
//	  질문               1. 질문
//	  1. 선택지           - 선택지
//	  2. 선택지           - 선택지
//	                     (빈 줄)
//	                     2. 질문 …
//
// 끝에서부터 이 모양과 똑같을 때만 읽는다. Gemini가 직접 쓴 앞의 글에도 목록이 있을 수 있기 때문이다.
// 여러 개를 골라도 되는 질문인지는 서버가 알려 주지 않는다.
func ParseAskQuestion(call *RemoteToolActivity, answer string, from int) *AskQuestionPrompt {
	if call == nil {
		return nil
	}
	if from < 0 || from > len(answer) {
		from = 0
	}
	lines := strings.Split(strings.TrimRight(answer[from:], " \n"), "\n")
	questions, start := parseNumberedQuestions(lines)
	if len(questions) == 0 {
		questions, start = parseSingleQuestion(lines)
	}
	if len(questions) == 0 {
		return nil
	}
	head := answer[:from] + strings.Join(lines[:start], "\n")
	return &AskQuestionPrompt{
		CallID:    call.ID,
		Title:     call.Explanation,
		Text:      answer[len(strings.TrimRight(head, " \n")):],
		Questions: questions,
	}
}

func parseNumberedQuestions(lines []string) (questions []AskQuestionItem, start int) {
	end := len(lines)
	for want := 0; ; want-- {
		i := end
		var options []string
		for i > 0 && strings.HasPrefix(lines[i-1], "- ") {
			i--
			options = append(options, strings.TrimSpace(lines[i][2:]))
		}
		if len(options) < 2 {
			return nil, 0
		}
		slices.Reverse(options)
		promptEnd := i
		var number int
		var first string
		for i > 0 && lines[i-1] != "" && number == 0 {
			i--
			number, first = numberedLine(lines[i])
		}
		if number == 0 || (want != 0 && number != want) {
			return nil, 0
		}
		want = number
		prompt := strings.Join(append([]string{first}, lines[i+1:promptEnd]...), "\n")
		questions = append(questions, AskQuestionItem{Prompt: prompt, Options: options})
		if number == 1 {
			slices.Reverse(questions)
			return questions, i
		}
		for i > 0 && lines[i-1] == "" {
			i--
		}
		end = i
	}
}

func parseSingleQuestion(lines []string) (questions []AskQuestionItem, start int) {
	i := len(lines)
	number, option := numberedLine(lines[i-1])
	if number < 2 {
		return nil, 0
	}
	options := make([]string, number)
	for want := number; want > 0; want-- {
		if i == 0 {
			return nil, 0
		}
		i--
		if number, option = numberedLine(lines[i]); number != want {
			return nil, 0
		}
		options[want-1] = option
	}
	promptEnd := i
	for i > 0 && lines[i-1] != "" {
		i--
	}
	if i == promptEnd {
		return nil, 0
	}
	return []AskQuestionItem{{Prompt: strings.Join(lines[i:promptEnd], "\n"), Options: options}}, i
}

func numberedLine(line string) (int, string) {
	m := askNumberedLineRe.FindStringSubmatch(line)
	if m == nil {
		return 0, ""
	}
	n, _ := strconv.Atoi(m[1])
	return n, strings.TrimSpace(m[2])
}
