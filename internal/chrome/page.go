package chrome

import (
	"fmt"
	"regexp"
	"strings"
)

// partBytes는 한 번에 보내는 페이지 글의 크기다. 크면 Gemini가 읽는 데 오래 걸린다.
const partBytes = 24 << 10

const maxLineRunes = 240

// emptyBox는 이름도 글도 없는 상자다. 누를 수 있는 것(cursor=pointer)은 남긴다.
var emptyBox = regexp.MustCompile(`^\s*- (generic|img|listitem|group|paragraph|region|article|separator)( \[ref=\w+\])?:?$`)

// page는 actions.js 가 읽은 페이지다. 비밀 칸의 값은 거기서 이미 지웠다.
type page struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

// show는 페이지를 답에 넣는다. 길면 나눠서 part 번째를 준다.
func (p *page) show(part int, out map[string]any) {
	parts := split(compact(p.Text), partBytes)
	part = min(max(1, part), len(parts))
	out["url"], out["title"], out["page"] = p.URL, p.Title, parts[part-1]
	if len(parts) > 1 {
		out["part"] = fmt.Sprintf("%d of %d. For the next one send {\"action\": \"read\", \"part\": %d}", part, len(parts), min(part+1, len(parts)))
	}
}

// compact는 긴 페이지에서 쓸모없는 줄을 뺀다. 짧은 페이지는 그대로 둔다.
func compact(body string) string {
	if len(body) <= partBytes {
		return body
	}
	var b strings.Builder
	for line := range strings.Lines(body) {
		line = strings.TrimRight(line, "\n")
		if strings.HasPrefix(strings.TrimSpace(line), "- /url:") || emptyBox.MatchString(line) {
			continue
		}
		if r := []rune(line); len(r) > maxLineRunes {
			line = string(r[:maxLineRunes]) + "…"
		}
		// 깊은 들여쓰기는 글만 늘린다.
		trimmed := strings.TrimLeft(line, " ")
		b.WriteString(strings.Repeat(" ", min(len(line)-len(trimmed), 12)))
		b.WriteString(trimmed)
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// split은 줄을 자르지 않고 size 이하로 나눈다. 언제나 하나 이상이다.
func split(body string, size int) []string {
	var parts []string
	var b strings.Builder
	for line := range strings.Lines(body) {
		if b.Len() > 0 && b.Len()+len(line) > size {
			parts = append(parts, b.String())
			b.Reset()
		}
		b.WriteString(line)
	}
	return append(parts, b.String())
}
