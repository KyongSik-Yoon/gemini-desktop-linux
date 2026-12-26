package proto

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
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

// ParseAskQuestion은 answer에서 도구를 부르기 전의 글(before) 뒤에 붙은 부분만 보고, 그 끝에서 질문을 읽는다.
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
func ParseAskQuestion(call *RemoteToolActivity, answer, before string) *AskQuestionPrompt {
	if call == nil {
		return nil
	}
	from := endOfText(answer, before)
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

// endOfText는 answer에서 before가 끝나는 자리다. 카드 주소를 지우면서 앞의 글의 빈칸과 빈 줄도 함께 정리되므로,
// 길이로 재면 질문이 잘린다. 빈칸은 건너뛰고 글자만 맞춰 본다. 어긋나면 거기까지만 앞의 글로 친다.
func endOfText(answer, before string) int {
	space := func(b byte) bool { return b == ' ' || b == '\n' || b == '\t' || b == '\r' }
	end, i := 0, 0
	for k := range len(before) {
		if space(before[k]) {
			continue
		}
		for i < len(answer) && space(answer[i]) {
			i++
		}
		if i == len(answer) || answer[i] != before[k] {
			break
		}
		i++
		end = i
	}
	for end > 0 && end < len(answer) && !utf8.RuneStart(answer[end]) {
		end--
	}
	return end
}

func parseNumberedQuestions(lines []string) (questions []AskQuestionItem, start int) {
	end := len(lines)
	for want := 0; ; want-- {
		i := end
		var options []string
		for i > 0 && strings.HasPrefix(lines[i-1], "- ") {
			i--
			opt := strings.TrimSpace(lines[i][2:])
			if opt == "" {
				return nil, 0
			}
			options = append(options, opt)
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
		prompt := strings.TrimSpace(strings.Join(append([]string{first}, lines[i+1:promptEnd]...), "\n"))
		if prompt == "" {
			return nil, 0
		}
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
		if number, option = numberedLine(lines[i]); number != want || option == "" {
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
	prompt := strings.TrimSpace(strings.Join(lines[i:promptEnd], "\n"))
	if prompt == "" {
		return nil, 0
	}
	return []AskQuestionItem{{Prompt: prompt, Options: options}}, i
}

func numberedLine(line string) (int, string) {
	m := askNumberedLineRe.FindStringSubmatch(line)
	if m == nil {
		return 0, ""
	}
	n, _ := strconv.Atoi(m[1])
	return n, strings.TrimSpace(m[2])
}
