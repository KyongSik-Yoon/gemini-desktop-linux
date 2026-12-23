package proto

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

const (
	lmdxURLPath = "googleusercontent.com/lmdx_content/"
	mapURLPath  = "googleusercontent.com/map_content/"
)

// lmdxPlaceholderRe는 꾸밈 요소(장소 카드·일정표·후속 제안 등) 자리에 서버가 넣는 한 줄짜리 주소다.
// 주소의 글자에는 뜻이 없고 받을 때마다 다르다. 원래 내용은 턴 하나를 원문 표기로 다시 읽어야 온다(RevealTurn).
// 지도 자리(map_content)는 정제 텍스트에서 늘 빠지므로, 정제 텍스트가 없는 스트림에서도 같이 지운다.
var lmdxPlaceholderRe = regexp.MustCompile(`(?m)^[ \t]*https?://googleusercontent\.com/(?:lmdx_content/[A-Za-z0-9_-]*|map_content/\d*)[ \t]*(?:\n|\z)`)

const maxLiftedSuggestions = 6

// stripLMDXPlaceholders는 본문에서 자리표시 주소를 지운다. atEnd는 글이 자리표시로 끝났는지를 뜻한다.
func stripLMDXPlaceholders(raw string) (cleaned string, atEnd bool) {
	if !strings.Contains(raw, lmdxURLPath) && !strings.Contains(raw, mapURLPath) {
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

// capabilityOriginalMarkup을 알리면 서버가 꾸밈 요소를 주소로 가리지 않고 원문 표기 그대로 준다.
// 대신 응답이 수백 KB 커지므로, 스트림이나 목록 조회가 아니라 가려진 답 하나를 다시 읽을 때만 쓴다.
const capabilityOriginalMarkup = 968

// HiddenResponse는 내용이 자리표시 주소로 가려져 온 다 된 답이다.
type HiddenResponse struct {
	ConversationID string
	RequestID      string
	ResponseID     string
	display        string
}

// RevealedText는 가려진 요소를 우리가 그릴 수 있는 마크다운으로 바꿔 넣은 답이다.
type RevealedText struct {
	Display string
	Clean   string
}

// EncodeGetConversationTurnRequest는 답 하나를 원문 표기로 다시 읽는 요청을 만든다.
func EncodeGetConversationTurnRequest(metadata []byte, h HiddenResponse) []byte {
	caps := NewBuilder()
	caps.AppendInt32(2, capabilityOriginalMarkup)
	capField := NewBuilder()
	capField.AppendMessage(6, caps.Bytes()) // client_capabilities
	meta := append(append([]byte(nil), metadata...), capField.Bytes()...)

	b := NewBuilder()
	b.AppendString(1, h.ConversationID)
	b.AppendString(2, h.RequestID)
	b.AppendString(3, h.ResponseID)
	b.AppendMessage(6, meta)
	return b.Bytes()
}

// RevealTurn은 원문 표기로 다시 읽은 응답에서 h의 가려진 요소를 찾아 바꿔 넣는다.
// 가린 글과 원문이 어긋나면 거짓을 돌려주고, 부르는 쪽은 가려진 답을 그대로 쓴다.
func RevealTurn(data []byte, h HiddenResponse) (RevealedText, bool) {
	turn := firstBytesField(data, 1)
	fields, err := ParseFields(firstBytesField(turn, 4))
	if err != nil {
		return RevealedText{}, false
	}
	for _, f := range fields {
		if f.Num != 1 || f.WireType != WireBytes || string(firstBytesField(f.Bytes, 1)) != h.ResponseID {
			continue
		}
		return revealLMDX(h.display, decodeDisplayText(firstBytesField(f.Bytes, 2)), string(firstBytesField(f.Bytes, 4)))
	}
	return RevealedText{}, false
}

func firstBytesField(data []byte, num uint32) []byte {
	fields, err := ParseFields(data)
	if err != nil {
		return nil
	}
	for _, f := range fields {
		if f.Num == num && f.WireType == WireBytes {
			return f.Bytes
		}
	}
	return nil
}

var (
	lmdxURLRe     = regexp.MustCompile(`https?://googleusercontent\.com/lmdx_content/[A-Za-z0-9_-]*`)
	lmdxOpenTagRe = regexp.MustCompile(`^<([A-Z][A-Za-z0-9]*)((?:\s+[A-Za-z_][\w-]*="[^"]*")*)\s*(/?)>`)
)

type lmdxElement struct {
	raw, name, body string
	attrs           map[string]string
}

// revealLMDX는 masked의 자리표시마다 full의 같은 자리에 있는 요소를 찾는다. 요소 밖의 글이 서로 같아야 한다.
func revealLMDX(masked, full, clean string) (RevealedText, bool) {
	masked, full = spanTagRe.ReplaceAllString(masked, ""), spanTagRe.ReplaceAllString(full, "")
	codeRanges := markdownCodeRanges(masked)
	var display strings.Builder
	var places []lmdxElement
	last, rest := 0, full
	for _, loc := range lmdxURLRe.FindAllStringIndex(masked, -1) {
		if overlapsAnyRange(loc[0], loc[1], codeRanges) {
			continue
		}
		between := masked[last:loc[0]]
		after, ok := strings.CutPrefix(rest, between)
		if !ok {
			return RevealedText{}, false
		}
		el, ok := parseLMDXElement(after)
		if !ok {
			return RevealedText{}, false
		}
		shown, isSuggestion := el.markdown()
		inClean := shown
		if isSuggestion {
			inClean = ""
		}
		if strings.Contains(clean, el.raw) {
			clean = strings.Replace(clean, el.raw, inClean, 1)
		} else if inClean != "" {
			return RevealedText{}, false
		}
		if el.name == "EntityCard" && el.attrs["entity_type"] == "place" {
			places = append(places, el)
		}
		display.WriteString(between)
		display.WriteString(shown)
		last, rest = loc[1], after[len(el.raw):]
	}
	if last == 0 || rest != masked[last:] {
		return RevealedText{}, false
	}
	display.WriteString(rest)
	for _, p := range places {
		clean = linkPlace(clean, p.attrs["title"], p.attrs["entity_id"])
	}
	return RevealedText{Display: display.String(), Clean: tidyBlankLines(clean)}, true
}

func tidyBlankLines(s string) string {
	s, _ = replaceOutsideCodeWithRanges(s, markdownCodeRanges(s), excessiveNewlinesRe, func(string, []string) string {
		return "\n\n"
	})
	return strings.TrimSpace(s)
}

func parseLMDXElement(s string) (lmdxElement, bool) {
	m := lmdxOpenTagRe.FindStringSubmatch(s)
	if m == nil {
		return lmdxElement{}, false
	}
	el := lmdxElement{raw: m[0], name: m[1], attrs: parseXMLAttrs(m[2])}
	if m[3] == "/" {
		return el, true
	}
	closing := "</" + el.name + ">"
	end := strings.Index(s, closing)
	if end < 0 {
		return lmdxElement{}, false
	}
	el.raw, el.body = s[:end+len(closing)], strings.TrimSpace(s[len(m[0]):end])
	return el, true
}

// markdown은 요소를 마크다운으로 바꾼다. 후속 제안은 원문을 남겨 단추를 만드는 쪽이 읽게 한다.
func (el lmdxElement) markdown() (text string, isSuggestion bool) {
	switch el.name {
	case "FollowUp", "ElicitationsGroup":
		return el.raw, true
	case "TemplateWidget":
		if el.attrs["templateName"] == "travel_itinerary" {
			if md, ok := itineraryMarkdown(el.body); ok {
				return md, false
			}
		}
	}
	if el.body == "" {
		return "", false // 장소 카드처럼 본문 옆에 붙는 꾸밈
	}
	title := el.attrs["header_title"]
	if title == "" {
		title = el.attrs["title"]
	}
	if title == "" {
		return "> This card can't be shown here yet.", false
	}
	return "> **" + escapeMarkdownInline(title) + "**: this card can't be shown here yet.", false
}

type itinerary struct {
	Title           string `json:"title"`
	Destination     string `json:"destination"`
	DurationSummary string `json:"durationSummary"`
	Days            []struct {
		Title               string `json:"title"`
		DateLabel           string `json:"dateLabel"`
		NeighborhoodSummary string `json:"neighborhoodSummary"`
		Stops               []struct {
			PlaceID       string `json:"placeId"`
			Name          string `json:"name"`
			TimeSlot      string `json:"timeSlot"`
			Duration      string `json:"duration"`
			Notes         string `json:"notes"`
			TransitToNext struct {
				Duration string `json:"duration"`
				Distance string `json:"distance"`
				Summary  string `json:"summary"`
			} `json:"transitToNext"`
		} `json:"stops"`
	} `json:"days"`
}

// itineraryMarkdown은 여행 일정표를 날짜별 목록으로 바꾼다.
func itineraryMarkdown(body string) (string, bool) {
	body = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(body, "```json"), "```"), "```"))
	var it itinerary
	if err := json.Unmarshal([]byte(body), &it); err != nil || len(it.Days) == 0 {
		return "", false
	}
	var blocks []string
	add := func(prefix, text string) {
		if text != "" {
			blocks = append(blocks, prefix+text)
		}
	}
	add("### ", escapeMarkdownInline(it.Title))
	add("", escapeMarkdownInline(joinNonEmpty(" · ", it.Destination, it.DurationSummary)))
	for _, day := range it.Days {
		add("#### ", escapeMarkdownInline(day.Title))
		add("", escapeMarkdownInline(joinNonEmpty(" · ", day.DateLabel, day.NeighborhoodSummary)))
		var stops []string
		for _, s := range day.Stops {
			name := escapeMarkdownInline(s.Name)
			if link := placeURL(s.Name, s.PlaceID); link != "" {
				name = "[" + name + "](" + link + ")"
			}
			lines := []string{"- " + joinNonEmpty(" ", boldOrEmpty(s.TimeSlot), name, parenOrEmpty(s.Duration))}
			if s.Notes != "" {
				lines = append(lines, escapeMarkdownInline(s.Notes))
			}
			if move := joinNonEmpty(" · ", s.TransitToNext.Duration, s.TransitToNext.Distance, s.TransitToNext.Summary); move != "" {
				lines = append(lines, "→ "+escapeMarkdownInline(move))
			}
			stops = append(stops, strings.Join(lines, "  \n  "))
		}
		add("", strings.Join(stops, "\n"))
	}
	return strings.Join(blocks, "\n\n"), true
}

func boldOrEmpty(s string) string {
	if s == "" {
		return ""
	}
	return "**" + escapeMarkdownInline(s) + "**"
}

func parenOrEmpty(s string) string {
	if s == "" {
		return ""
	}
	return "(" + escapeMarkdownInline(s) + ")"
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := parts[:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

var markdownInlineEscaper = strings.NewReplacer("\\", "\\\\", "*", "\\*", "_", "\\_", "`", "\\`", "[", "\\[", "]", "\\]", "<", "\\<", "\n", " ")

func escapeMarkdownInline(s string) string {
	return markdownInlineEscaper.Replace(strings.TrimSpace(s))
}

func placeURL(name, placeID string) string {
	if name == "" || placeID == "" {
		return ""
	}
	return "https://www.google.com/maps/search/?" + url.Values{"api": {"1"}, "query": {name}, "query_place_id": {placeID}}.Encode()
}

// linkPlace는 정제 텍스트에 빈 링크로 남은 장소 이름을 지도 링크로 잇는다.
func linkPlace(clean, name, placeID string) string {
	if link := placeURL(name, placeID); link != "" {
		return strings.ReplaceAll(clean, "["+name+"]()", "["+name+"]("+link+")")
	}
	return clean
}
