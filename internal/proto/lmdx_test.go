package proto

import (
	"reflect"
	"strings"
	"testing"
)

const lmdxURL = "http://googleusercontent.com/lmdx_content/"

func decodeLMDXAnswer(display, clean string, completeness int32) decodedModelResponse {
	dt := NewBuilder()
	dt.AppendString(1, display)
	mr := NewBuilder()
	mr.AppendString(1, "rc_trip")
	mr.AppendMessage(2, dt.Bytes())
	if clean != "" {
		mr.AppendString(4, clean)
	}
	mr.AppendInt32(19, completeness)
	return decodeModelResponse(mr.Bytes())
}

func TestDecodeModelResponseLiftsMaskedElicitations(t *testing.T) {
	const intro = "### 1일차\n\n사찰을 둘러봅니다.\n\n"
	const place = "* **09:00 | [기요미즈데라]"
	const tip = "**: 매일 엽니다.\n* **팁**: 다음 단계로 버스를 확인하세요."
	display := intro + lmdxURL + "AbCdEf425481\n" + place + "(http://googleusercontent.com/map_location_reference/0)" + tip + "\n\n" + lmdxURL + "GhIjKl425484"
	clean := intro + place + "()" + tip + "\n\n다음 단계\n기온 저녁 맛집 추천받기\n2일 차 카페 찾아보기"

	got := decodeLMDXAnswer(display, clean, CompletenessComplete)
	if want := intro + place + "()" + tip; got.Text != want {
		t.Fatalf("본문 = %q\n기대 = %q", got.Text, want)
	}
	want := &ElicitationsGroup{Message: "다음 단계", Items: []ElicitationItem{
		{Label: "기온 저녁 맛집 추천받기", Query: "기온 저녁 맛집 추천받기"},
		{Label: "2일 차 카페 찾아보기", Query: "2일 차 카페 찾아보기"},
	}}
	if !reflect.DeepEqual(got.Elicitations, want) {
		t.Fatalf("제안 = %+v", got.Elicitations)
	}

	// 스트림에는 정제 텍스트가 없다. 주소만 지우고, 제안은 저장된 턴을 다시 읽을 때 나온다.
	got = decodeLMDXAnswer(display, "", CompletenessComplete)
	if strings.Contains(got.Text, "lmdx_content") || !strings.HasSuffix(got.Text, "버스를 확인하세요.") || !strings.Contains(got.Text, intro+place) || got.Elicitations != nil {
		t.Fatalf("스트림 본문 = %q, 제안 = %+v", got.Text, got.Elicitations)
	}
}

func TestDecodeModelResponseKeepsOrdinaryEndings(t *testing.T) {
	const list = "비교해 봤습니다.\n\n정리\n첫째 줄\n둘째 줄"
	for name, tc := range map[string]struct{ display, clean, want string }{
		"자리표시 없음":        {list, list, list},
		"자리표시가 중간에만":     {"소개\n\n" + lmdxURL + "Ab1\n\n정리\n첫째 줄\n둘째 줄", "소개\n\n\n정리\n첫째 줄\n둘째 줄", "소개\n\n\n정리\n첫째 줄\n둘째 줄"},
		"글을 안 남긴 요소로 끝남": {list + "\n\n" + lmdxURL + "Ab1", list + "\n\n", list},
		"링크가 달라진 마지막 문단": {"소개\n\n[강](http://a.example/2)\n[절](http://a.example/0)\n[숲](http://a.example/1)\n\n" + lmdxURL + "Ab1", "소개\n\n[강]()\n[절]()\n[숲]()", "소개\n\n[강]()\n[절]()\n[숲]()"},
		"코드 속 주소":        {"예:\n\n```\n" + lmdxURL + "Ab1\n```", "", "예:\n\n```\n" + lmdxURL + "Ab1\n```"},
	} {
		got := decodeLMDXAnswer(tc.display, tc.clean, CompletenessComplete)
		if got.Text != tc.want || got.Elicitations != nil {
			t.Errorf("%s: 본문 = %q, 제안 = %+v", name, got.Text, got.Elicitations)
		}
	}
}

// 글자가 하나씩 와도 주소 조각이 비치지 않고, 앞서 보낸 글이 바뀌지 않아야 한다.
func TestLMDXPlaceholderNeverShowsWhileStreaming(t *testing.T) {
	display := "일정입니다.\n\n" + lmdxURL + "AbCdEf425481\n* 첫 장소\n\n" + lmdxURL + "GhIjKl425484"
	prev := ""
	for i := 1; i <= len(display); i++ {
		if i < len(display) && display[i]&0xC0 == 0x80 {
			continue
		}
		got := decodeLMDXAnswer(display[:i], "", CompletenessPartial).Text
		if strings.Contains(got, "googleusercontent") || strings.Contains(got, "http://") {
			t.Fatalf("주소 조각이 보임: %q", got)
		}
		if !strings.HasPrefix(got, strings.TrimRight(prev, " \t\r\n")) && !strings.HasPrefix(prev, got) {
			t.Fatalf("앞의 글이 바뀜: %q → %q", prev, got)
		}
		prev = got
	}
	if prev != "일정입니다.\n\n* 첫 장소" {
		t.Fatalf("마지막 = %q", prev)
	}
}

const itineraryWidget = `<TemplateWidget templateName="travel_itinerary" header_title="교토" component_placeholder_id="im_1">

` + "```json" + `
{"title":"교토 1박 2일","destination":"Kyoto","durationSummary":"2 Days","days":[{"title":"Day 1: 사찰","dateLabel":"오전","stops":[
 {"placeId":"PID1","name":"기요미즈데라","timeSlot":"09:00","duration":"2 hr","notes":"본당 *무대*를 봅니다.","transitToNext":{"duration":"15 min","distance":"1.6 km","summary":"버스"}},
 {"name":"하나미코지","notes":"밤 산책"}]}]}
` + "```" + `
</TemplateWidget>`

func turnWithAnswer(id, display, clean string, completeness int32) []byte {
	dt := NewBuilder()
	dt.AppendString(1, display)
	mr := NewBuilder()
	mr.AppendString(1, id)
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendString(4, clean)
	mr.AppendInt32(19, completeness)
	saved := NewBuilder()
	saved.AppendMessage(1, mr.Bytes())
	ids := NewBuilder()
	ids.AppendString(1, "c_1")
	ids.AppendString(2, "r_1")
	turn := NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(4, saved.Bytes())
	list := NewBuilder()
	list.AppendMessage(1, turn.Bytes())
	return list.Bytes()
}

func TestRevealTurnPutsHiddenItineraryBack(t *testing.T) {
	const card = `<EntityCard entity_type="place" entity_id="PID2" title="난젠지" />`
	const suggestions = `<ElicitationsGroup message="다음 단계"><Elicitation label="맛집 찾기" query="교토 저녁 맛집을 추천해 줘."/></ElicitationsGroup>`
	const mapLine = "http://googleusercontent.com/map_content/3\n\n"
	masked := "소개[span_1](start_span)입니다[span_1](end_span).\n\n" + lmdxURL + "Ab1\n\n" + mapLine + lmdxURL + "Cd2\n* [난젠지](http://googleusercontent.com/map_location_reference/0)에 갑니다.\n\n" + lmdxURL + "Ef3"
	full := "소개[span_1](start_span)입니다[span_1](end_span).\n\n" + itineraryWidget + "\n\n" + mapLine + card + "\n* [난젠지](http://googleusercontent.com/map_location_reference/0)에 갑니다.\n\n" + suggestions
	fullClean := "소개입니다.\n\n" + itineraryWidget + "\n\n\n\n" + card + "\n* [난젠지]()에 갑니다.\n\n" + suggestions
	list := turnWithAnswer("rc_1", masked, "소개입니다.\n\n\n\n* [난젠지]()에 갑니다.\n\n다음 단계\n맛집 찾기", CompletenessComplete)

	res, err := DecodeListConversationTurnsResponse(list)
	if err != nil || len(res.Hidden) != 1 || res.Hidden[0].RequestID != "r_1" || res.Hidden[0].ResponseID != "rc_1" {
		t.Fatalf("가려진 답 = %+v, 오류 = %v", res.Hidden, err)
	}
	text, ok := RevealTurn(turnWithAnswer("rc_1", full, fullClean, CompletenessComplete), res.Hidden[0])
	if !ok {
		t.Fatal("원문과 맞지 않는다고 함")
	}
	res, _ = DecodeListConversationTurnsRevealed(list, map[string]RevealedText{"rc_1": text})
	want := "소개입니다.\n\n### 교토 1박 2일\n\nKyoto · 2 Days\n\n#### Day 1: 사찰\n\n오전\n\n" +
		"- **09:00** [기요미즈데라](https://www.google.com/maps/search/?api=1&query=%EA%B8%B0%EC%9A%94%EB%AF%B8%EC%A6%88%EB%8D%B0%EB%9D%BC&query_place_id=PID1) (2 hr)  \n" +
		"  본당 \\*무대\\*를 봅니다.  \n  → 15 min · 1.6 km · 버스\n- 하나미코지  \n  밤 산책\n\n" +
		"* [난젠지](https://www.google.com/maps/search/?api=1&query=%EB%82%9C%EC%A0%A0%EC%A7%80&query_place_id=PID2)에 갑니다."
	turn := res.Turns[0]
	if turn.ModelText != want {
		t.Fatalf("본문 = %q\n기대 = %q", turn.ModelText, want)
	}
	if turn.Elicitations == nil || turn.Elicitations.Items[0].Query != "교토 저녁 맛집을 추천해 줘." {
		t.Fatalf("제안 = %+v", turn.Elicitations)
	}
	if len(res.Hidden) != 0 {
		t.Fatalf("채운 답이 아직 가려졌다고 나옴: %+v", res.Hidden)
	}
}

func TestRevealLMDXNeverShowsMarkupItCannotDraw(t *testing.T) {
	for name, tc := range map[string]struct{ element, want string }{
		"모르는 틀":    {`<TemplateWidget templateName="chart" header_title="금리">{"a":1}</TemplateWidget>`, "가\n\n> **금리**: this card can't be shown here yet.\n\n나"},
		"깨진 일정표":   {`<TemplateWidget templateName="travel_itinerary">{"days":</TemplateWidget>`, "가\n\n> This card can't be shown here yet.\n\n나"},
		"본문 없는 꾸밈": {`<Divider kind="thin" />`, "가\n\n나"},
	} {
		full := "가\n\n" + tc.element + "\n\n나"
		got, ok := revealLMDX("가\n\n"+lmdxURL+"Ab1\n\n나", full, full)
		if !ok || got.Clean != tc.want {
			t.Errorf("%s: %v %q", name, ok, got.Clean)
		}
	}
	for name, full := range map[string]string{
		"앞이 다름":  "다\n\n<Divider />\n\n나",
		"뒤가 다름":  "가\n\n<Divider />\n\n다",
		"안 닫힘":   "가\n\n<TemplateWidget>\n\n나",
		"여전히 가림": "가\n\n" + lmdxURL + "Zz9\n\n나",
	} {
		if got, ok := revealLMDX("가\n\n"+lmdxURL+"Ab1\n\n나", full, full); ok {
			t.Errorf("%s: 맞지 않는 원문을 받아들임: %q", name, got.Clean)
		}
	}
}

func TestOnlyFinishedAnswersAreReadAgain(t *testing.T) {
	for name, data := range map[string][]byte{
		"쓰는 중":    turnWithAnswer("rc_1", "가\n\n"+lmdxURL+"Ab1", "가", CompletenessPartial),
		"가린 곳 없음": turnWithAnswer("rc_1", "가\n\nhttp://googleusercontent.com/map_content/3", "가", CompletenessComplete),
	} {
		if res, err := DecodeListConversationTurnsResponse(data); err != nil || len(res.Hidden) != 0 {
			t.Errorf("%s: 가려진 답 = %+v, 오류 = %v", name, res.Hidden, err)
		}
	}
}

func TestMapPlaceholderIsHiddenWhileStreaming(t *testing.T) {
	display := "숙소입니다.\n\nhttp://googleusercontent.com/map_content/0\n\n### 동쪽"
	for i := 1; i <= len(display); i++ {
		if got := decodeLMDXAnswer(display[:i], "", CompletenessPartial).Text; strings.Contains(got, "http://") {
			t.Fatalf("주소 조각이 보임: %q", got)
		}
	}
	if got := decodeLMDXAnswer(display, "", CompletenessComplete).Text; got != "숙소입니다.\n\n\n### 동쪽" {
		t.Fatalf("본문 = %q", got)
	}
}
