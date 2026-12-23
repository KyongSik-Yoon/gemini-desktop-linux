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
