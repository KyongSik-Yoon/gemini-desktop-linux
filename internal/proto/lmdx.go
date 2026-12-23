package proto

import (
	"regexp"
	"strings"
)

const lmdxURLPath = "googleusercontent.com/lmdx_content/"

// lmdxPlaceholderRe는 꾸밈 요소(장소 카드·일정표·후속 제안 등) 자리에 서버가 넣는 한 줄짜리 주소다.
// 우리 앱은 이 요소를 그릴 줄 안다고 알리지 않으므로 서버는 내용을 주지 않는다. 주소의 글자에는 뜻이 없고 받을 때마다 다르다.
var lmdxPlaceholderRe = regexp.MustCompile(`(?m)^[ \t]*https?://googleusercontent\.com/lmdx_content/[A-Za-z0-9_-]*[ \t]*(?:\n|\z)`)

const maxLiftedSuggestions = 6

// stripLMDXPlaceholders는 본문에서 자리표시 주소를 지운다. atEnd는 글이 자리표시로 끝났는지를 뜻한다.
func stripLMDXPlaceholders(raw string) (cleaned string, atEnd bool) {
	if !strings.Contains(raw, lmdxURLPath) {
		return raw, false
	}
	raw = strings.TrimRight(raw, " \t\r\n")
	const mark = "\x00"
	marked, _ := replaceOutsideCodeWithRanges(raw, markdownCodeRanges(raw), lmdxPlaceholderRe, func(string, []string) string {
		return mark
	})
	atEnd = strings.HasSuffix(marked, mark)
	cleaned = strings.ReplaceAll(marked, mark, "")
	if atEnd {
		cleaned = strings.TrimRight(cleaned, " \t\r\n")
	}
	return cleaned, atEnd
}

// liftFlattenedElicitations는 정제 텍스트(f4) 끝에 글로 풀려 있는 후속 제안을 떼어 낸다.
//
// 자리표시로 온 요소 중 글을 남기는 것은 후속 제안뿐이고, 모양은 태그로 올 때와 같이 "안내 한 줄 + 제안 한 줄씩"이다.
// 그래서 답이 자리표시로 끝났고(호출하는 쪽이 확인), 마지막 문단이 body에는 없는 짧은 줄들일 때만 제안으로 본다.
// 질의문은 오지 않으므로 보이는 글을 그대로 보낸다.
func liftFlattenedElicitations(clean, body string) (string, *ElicitationsGroup) {
	clean = strings.TrimRight(clean, " \t\r\n")
	cut := strings.LastIndex(clean, "\n\n")
	if cut < 0 {
		return clean, nil
	}
	lines := strings.Split(clean[cut+2:], "\n")
	if len(lines) < 2 || len(lines) > 1+maxLiftedSuggestions {
		return clean, nil
	}
	inBody := make(map[string]bool)
	for line := range strings.SplitSeq(body, "\n") {
		inBody[strings.TrimSpace(line)] = true
	}
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || len([]rune(line)) > 100 || strings.ContainsAny(line[:1], "#*->|`+") ||
			strings.Contains(line, "](") || inBody[line] {
			return clean, nil
		}
		lines[i] = line
	}
	group := &ElicitationsGroup{Message: lines[0]}
	for _, label := range lines[1:] {
		group.Items = append(group.Items, ElicitationItem{Label: label, Query: label})
	}
	return strings.TrimRight(clean[:cut], " \t\r\n"), group
}
