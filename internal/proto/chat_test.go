package proto

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestEncodeProcessQueryFramesAndDecodeResponse(t *testing.T) {
	meta := EncodeChatRequestMetadata("ko-KR", "Asia/Seoul", "test-device-id")
	f1, f2, f3 := EncodeProcessQueryFrames(meta, ChatQueryParams{
		Text:           "안녕하세요",
		ConversationID: "c_123",
		Temporary:      true,
	})

	// Frame 1: turn_sequence_number(1)=1, ProcessQueryInitialRequest(1000) 내부에 1001/1004/1010 중첩 확인
	p1, err := ParseFields(f1)
	if err != nil {
		t.Fatalf("Frame 1 파싱 실패: %v", err)
	}
	var initBytes []byte
	for _, f := range p1 {
		if f.Num == extProcessQueryInitialReq {
			initBytes = f.Bytes
		}
	}
	if len(initBytes) == 0 {
		t.Fatalf("Frame 1에 ext 1000(initial) 누락")
	}
	initFields, err := ParseFields(initBytes)
	if err != nil {
		t.Fatalf("InitialRequest 파싱 실패: %v", err)
	}
	seen := map[uint32]bool{}
	for _, f := range initFields {
		seen[f.Num] = true
	}
	for _, reqExt := range []uint32{1, extClientGenerateFeature, extPrefetchInputFeature, extHalfCloseFeature} {
		if !seen[reqExt] {
			t.Fatalf("InitialRequest에 필수 필드/확장 %d 누락", reqExt)
		}
	}

	// Frame 2: PrefetchInputRequest(1007).query(1) == "안녕하세요"
	p2, err := ParseFields(f2)
	if err != nil {
		t.Fatalf("Frame 2 파싱 실패: %v", err)
	}
	var gotQuery string
	for _, f := range p2 {
		if f.Num == extPrefetchInputReq {
			sub, _ := ParseFields(f.Bytes)
			for _, sf := range sub {
				if sf.Num == 1 {
					gotQuery = string(sf.Bytes)
				}
			}
		}
	}
	if gotQuery != "안녕하세요" {
		t.Fatalf("Frame 2 질의 불일치: got=%q", gotQuery)
	}

	// Frame 3: PrefetchInputRequest(1007).commit(2) == Empty (WireBytes, len 0)
	p3, err := ParseFields(f3)
	if err != nil {
		t.Fatalf("Frame 3 파싱 실패: %v", err)
	}
	var commitFound bool
	for _, f := range p3 {
		if f.Num == extPrefetchInputReq {
			sub, _ := ParseFields(f.Bytes)
			for _, sf := range sub {
				if sf.Num == 2 && sf.WireType == WireBytes && len(sf.Bytes) == 0 {
					commitFound = true
				}
			}
		}
	}
	if !commitFound {
		t.Fatalf("Frame 3에 Empty commit(field 2, WireBytes) 누락")
	}

	// ProcessQueryResponse 디코딩 검증
	dt := NewBuilder()
	dt.AppendString(1, "반갑습니다!")
	thDt := NewBuilder()
	thDt.AppendString(1, "인사말 작성 중")
	th := NewBuilder()
	th.AppendMessage(1, thDt.Bytes())
	mr := NewBuilder()
	mr.AppendString(1, "rc_1")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendMessage(12, th.Bytes())
	mr.AppendInt32(19, CompletenessComplete)

	ids := NewBuilder()
	ids.AppendString(1, "c_abc")
	ids.AppendString(2, "r_xyz")

	tu := NewBuilder()
	tu.AppendString(1, "인사 대화")

	cgr := NewBuilder()
	cgr.AppendMessage(1, mr.Bytes())
	cgr.AppendMessage(2, ids.Bytes())
	cgr.AppendMessage(4, tu.Bytes())
	cgr.AppendBool(9, true)
	cgr.AppendString(30, "Gemini 3")

	stream := NewBuilder()
	stream.AppendMessage(1, cgr.Bytes())

	respFrame := NewBuilder()
	respFrame.AppendMessage(extClientGenerateRespStream, stream.Bytes())

	chunks, err := DecodeProcessQueryResponseFrame(respFrame.Bytes())
	if err != nil || len(chunks) != 1 {
		t.Fatalf("응답 디코딩 실패: chunks=%d err=%v", len(chunks), err)
	}
	c := chunks[0]
	if c.ConversationID != "c_abc" || c.RequestID != "r_xyz" || c.ResponseID != "rc_1" ||
		c.Text != "반갑습니다!" || c.Thoughts != "인사말 작성 중" || c.Title != "인사 대화" || !c.TreeCompleted {
		t.Fatalf("디코딩 결과 불일치: %+v", c)
	}
}

func TestDecodeConversationTurnRichFields(t *testing.T) {
	// 사용자 첨부 이미지 (SavedUserQuery.f5.f4)
	dim := NewBuilder()
	dim.AppendInt32(1, 485)
	dim.AppendInt32(2, 1000)

	attItem := NewBuilder()
	attItem.AppendString(3, "sample.jpg")
	attItem.AppendString(4, "https://lh3.googleusercontent.com/gg/sample")
	attItem.AppendString(12, "image/jpeg")
	attItem.AppendMessage(16, dim.Bytes())

	attList := NewBuilder()
	attList.AppendMessage(4, attItem.Bytes())

	uq := NewBuilder()
	uq.AppendString(1, "이미지 편집해줘")
	uq.AppendMessage(5, attList.Bytes())

	savedReq := NewBuilder()
	savedReq.AppendMessage(1, uq.Bytes())
	target := NewBuilder() // SavedRemoteDeviceTarget
	target.AppendString(1, "DEV-TARGET")
	target.AppendString(2, "linux-box")
	savedReq.AppendMessage(8, target.Bytes())

	// Canvas 아티팩트 (ModelResponse.f13)
	artMeta := NewBuilder()
	artMeta.AppendString(1, "c_1_demo.tsx")
	artMeta.AppendString(13, "react")

	artCode := NewBuilder()
	artCode.AppendString(1, "export default function App() { return null; }")
	artCode.AppendString(2, "react")

	artF1 := NewBuilder()
	artF1.AppendMessage(5, artCode.Bytes())
	artF3 := NewBuilder()
	artF3.AppendMessage(1, artF1.Bytes())

	art := NewBuilder()
	art.AppendMessage(1, artMeta.Bytes())
	art.AppendMessage(3, artF3.Bytes())
	art.AppendString(6, "Demo Canvas App")
	art.AppendString(7, "https://gemini.google.com/app/1?canvas-id=demo")

	mr := NewBuilder()
	mr.AppendString(1, "rc_10")
	mr.AppendString(4, "결과입니다.\nhttp://googleusercontent.com/immersive_entry_chip/0")
	mr.AppendMessage(13, art.Bytes())

	// 예약 작업 제목 (StatusUpdateResponse.f13.f9)
	remy := NewBuilder()
	remy.AppendString(9, "일일 브리핑")
	st := NewBuilder()
	st.AppendMessage(13, remy.Bytes())

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendString(4, "rc_10")
	savedResp.AppendMessage(5, st.Bytes())
	savedResp.AppendBool(11, true) // aborted

	ids := NewBuilder()
	ids.AppendString(1, "c_1")
	ids.AppendString(2, "r_1")

	schedFlag := NewBuilder()
	schedFlag.AppendInt32(1, 1)

	turn := NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(3, savedReq.Bytes())
	turn.AppendMessage(4, savedResp.Bytes())
	turn.AppendMessage(17, schedFlag.Bytes())

	resp := NewBuilder()
	resp.AppendMessage(1, turn.Bytes())

	decoded, err := DecodeListConversationTurnsResponse(resp.Bytes())
	if err != nil || len(decoded.Turns) != 1 {
		t.Fatalf("턴 디코딩 실패: turns=%d err=%v", len(decoded.Turns), err)
	}
	got := decoded.Turns[0]
	if len(got.UserAttachments) != 1 || got.UserAttachments[0].Name != "sample.jpg" ||
		got.UserAttachments[0].Width != 485 || got.UserAttachments[0].Height != 1000 {
		t.Fatalf("사용자 첨부 디코딩 불일치: %+v", got.UserAttachments)
	}
	if len(got.Artifacts) != 1 || got.Artifacts[0].Title != "Demo Canvas App" ||
		got.Artifacts[0].Language != "react" || got.Artifacts[0].Content == "" ||
		got.Artifacts[0].URL == "" {
		t.Fatalf("Canvas 아티팩트 디코딩 불일치: %+v", got.Artifacts)
	}
	if !got.IsScheduledRun || got.ScheduledTitle != "일일 브리핑" || !got.Aborted {
		t.Fatalf("예약/중단 메타 디코딩 불일치: sched=%v title=%q aborted=%v", got.IsScheduledRun, got.ScheduledTitle, got.Aborted)
	}
	if got.TargetDeviceID != "DEV-TARGET" {
		t.Fatalf("턴이 향한 기기 디코딩 불일치: %q", got.TargetDeviceID)
	}
	if raw, err := json.Marshal(got); err != nil || strings.Contains(string(raw), "DEV-TARGET") {
		t.Fatalf("기기 식별자가 JSON으로 새어 나감: %s (err=%v)", raw, err)
	}
}

func TestCleanToolStatusTextAndDedup(t *testing.T) {
	got := cleanToolStatusText("{tool_logo_placeholder} {tool_name_placeholder}에 연결 중", "YouTube")
	if got != "YouTube에 연결 중" {
		t.Fatalf("플레이스홀더 정제 실패: %q", got)
	}

	deduped := dedupToolActivities([]RemoteToolActivity{
		{Name: "YouTube", Action: "YouTube에 연결 중"},
		{Name: "YouTube", Action: "YouTube에 연결 중"},
		{Name: "Google Search", Action: "검색 중"},
	})
	if len(deduped) != 2 {
		t.Fatalf("중복 도구 활동 제거 실패: %+v", deduped)
	}
}

func TestEncodeAndDecodeDriveAttachment(t *testing.T) {
	f1, f2, f3 := EncodeProcessQueryFrames(nil, ChatQueryParams{
		Text: "드라이브 파일 분석",
		Attachments: []ChatAttachment{
			{
				Name:            "report.pdf",
				MimeType:        "application/pdf",
				DriveResourceID: "1abcDEF_drive_id",
			},
		},
	})
	if len(f1) == 0 || len(f2) == 0 || len(f3) == 0 {
		t.Fatal("프레임 인코딩 실패")
	}

	// SavedUserAttachments (field 5: DriveFile) 디코딩 검증
	df := NewBuilder()
	df.AppendString(1, "1abcDEF_drive_id")
	df.AppendString(2, "report.pdf")
	df.AppendString(3, "application/pdf")

	att := NewBuilder()
	att.AppendMessage(5, df.Bytes())

	decoded := decodeSavedUserAttachments(att.Bytes())
	if len(decoded) != 1 {
		t.Fatalf("드라이브 첨부 디코딩 개수 불일치: %+v", decoded)
	}
	wantURL := "https://drive.google.com/file/d/1abcDEF_drive_id/view"
	if decoded[0].URL != wantURL || decoded[0].Name != "report.pdf" || decoded[0].MimeType != "application/pdf" {
		t.Fatalf("드라이브 첨부 디코딩 값 불일치: %+v", decoded[0])
	}
}

func TestDecodeModelResponseExtractsFollowUpAndElicitations(t *testing.T) {
	displayRaw := "오늘 파주는 맑고 쌀쌀합니다.\n\n" +
		`<FollowUp label="옷차림 가이드를 정리해 드릴까요?" query="파주 날씨에 맞는 옷차림 가이드를 정리해 주세요."/>` + "\n\n" +
		`<ElicitationsGroup message="추가로 살펴볼 수 있는 내용입니다:">` + "\n" +
		`  <Elicitation label="기온별 옷차림 기준표" query="기온별 추천 옷차림 기준표를 만들어 주세요."/>` + "\n" +
		`  <Elicitation label="11월 평년 기후 특징" query="파주시 11월 평년 기후 특징을 알려 주세요."/>` + "\n" +
		`</ElicitationsGroup>`
	cleanRaw := "오늘 파주는 맑고 쌀쌀합니다.\n\n옷차림 가이드를 정리해 드릴까요?\n\n추가로 살펴볼 수 있는 내용입니다:\n기온별 옷차림 기준표\n11월 평년 기후 특징"

	dt := NewBuilder()
	dt.AppendString(1, displayRaw)
	mr := NewBuilder()
	mr.AppendString(1, "rc_weather")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendString(4, cleanRaw)

	got := decodeModelResponse(mr.Bytes())
	if got.Text != "오늘 파주는 맑고 쌀쌀합니다." {
		t.Fatalf("후속 태그 분리 후 본문 불일치: %q", got.Text)
	}
	if got.FollowUp == nil || got.FollowUp.Label != "옷차림 가이드를 정리해 드릴까요?" ||
		got.FollowUp.Query != "파주 날씨에 맞는 옷차림 가이드를 정리해 주세요." {
		t.Fatalf("FollowUp 파싱 불일치: %+v", got.FollowUp)
	}
	if got.Elicitations == nil || got.Elicitations.Message != "추가로 살펴볼 수 있는 내용입니다:" ||
		len(got.Elicitations.Items) != 2 || got.Elicitations.Items[1].Label != "11월 평년 기후 특징" {
		t.Fatalf("ElicitationsGroup 파싱 불일치: %+v", got.Elicitations)
	}

	// 스트리밍 도중 미완성 꼬리 태그가 본문에 원시 XML로 노출되지 않아야 한다.
	partial := "답변 본문입니다.\n\n<ElicitationsGroup message=\"추가 탐색\">\n  <Elicitation label=\"항목"
	cleaned, fu, el, had := extractInteractiveSuggestions(partial)
	if !had || fu != nil || el != nil || cleaned != "답변 본문입니다." {
		t.Fatalf("스트리밍 미완성 태그 마스킹 실패: cleaned=%q fu=%+v el=%+v had=%v", cleaned, fu, el, had)
	}
}

func TestDecodeModelResponsePreservesLiteralTagsInCodeAndProse(t *testing.T) {
	body := "- `internal/proto/chat.go`: 응답 본문에서 `<FollowUp>`·`<ElicitationsGroup>` 태그를 분리합니다.\n\n" +
		"```xml\n<ElicitationsGroup message=\"예시\">\n  <Elicitation label=\"A\" query=\"A\"/>\n</ElicitationsGroup>\n```\n\n" +
		"문장 중 <ElicitationsGroup> 언급도 그대로 유지되어야 합니다."

	dt := NewBuilder()
	dt.AppendString(1, body)
	mr := NewBuilder()
	mr.AppendString(1, "rc_literal")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendString(4, body)
	mr.AppendInt32(19, CompletenessComplete)

	got := decodeModelResponse(mr.Bytes())
	if got.Text != body {
		t.Fatalf("코드/산문 속 리터럴 태그가 잘렸습니다:\ngot =%q\nwant=%q", got.Text, body)
	}
	if got.FollowUp != nil || got.Elicitations != nil {
		t.Fatalf("코드 속 예시 태그가 실제 후속 제안으로 오인되었습니다: followUp=%+v elicitations=%+v", got.FollowUp, got.Elicitations)
	}

	// 스트리밍 중간 청크(CompletenessPartial)에서도 백틱 인라인 코드 뒤 텍스트가 잘리지 않아야 한다.
	mrPartial := NewBuilder()
	mrPartial.AppendString(1, "rc_partial_literal")
	mrPartial.AppendMessage(2, dt.Bytes())
	mrPartial.AppendInt32(19, CompletenessPartial)
	gotPartial := decodeModelResponse(mrPartial.Bytes())
	if gotPartial.Text != body {
		t.Fatalf("부분 스트리밍 중 코드/산문 속 리터럴 태그가 잘렸습니다:\ngot =%q\nwant=%q", gotPartial.Text, body)
	}
}

func TestMarkdownCodeRangesLinearOnUnclosedBackticks(t *testing.T) {
	// 1) 닫히지 않은 증가 길이 백틱 런이 대량 반복되는 병적 입력(기존 O(N^2) 유발 케이스)
	var b strings.Builder
	for k := 1; k <= 350; k++ {
		b.WriteString(strings.Repeat("`", k))
		b.WriteString(" x ")
	}
	pathological := b.String()

	start := time.Now()
	ranges := markdownCodeRanges(pathological)
	elapsed := time.Since(start)
	if len(ranges) != 0 {
		t.Fatalf("짝이 없는 증가 길이 백틱 런에서는 코드 범위가 없어야 함: got=%d", len(ranges))
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("markdownCodeRanges가 선형 시간 내에 완료되지 않았습니다: elapsed=%v", elapsed)
	}

	// 2) 닫히지 않은 백틱 + 정상 인라인 코드 + 펜스 코드 블록 혼합 정확성 검증
	mixed := strings.Repeat("` ", 1000) + "``valid `code` span`` trailing `\n```go\nfmt.Println(`hi`)\n```\nend"
	mixedRanges := markdownCodeRanges(mixed)
	if len(mixedRanges) != 2 {
		// 앞의 1000개 단일 백틱은 짝수 개(500쌍)이므로 500쌍 + ``valid...`` 1개 + 펜스 1개 = 502개
		if len(mixedRanges) != 502 {
			t.Fatalf("혼합 입력 코드 범위 개수 불일치: got=%d", len(mixedRanges))
		}
	}
	if got := mixed[mixedRanges[500][0]:mixedRanges[500][1]]; got != "``valid `code` span``" {
		t.Fatalf("인라인 코드 스팬 추출 불일치: got=%q", got)
	}
	if got := mixed[mixedRanges[501][0]:mixedRanges[501][1]]; got != "```go\nfmt.Println(`hi`)\n```\n" {
		t.Fatalf("펜스 코드 블록 추출 불일치: got=%q", got)
	}

	// 3) 홀수 개 단일 백틱 끝 미완성 백틱이 있어도 정상 동작해야 함
	unclosedOnly := "prefix " + strings.Repeat("`` a ", 500) + "` unmatched"
	unclosedRanges := markdownCodeRanges(unclosedOnly)
	if len(unclosedRanges) != 250 {
		t.Fatalf("닫힌 이중 백틱 250쌍 기대, got=%d", len(unclosedRanges))
	}
}

func TestExtractInteractiveSuggestionsReusesShiftedCodeRanges(t *testing.T) {
	// 앞선 <FollowUp> 제거로 바이트 오프셋이 크게 줄어든 뒤에도
	// 후속 코드 블록 안의 <ElicitationsGroup> 및 미완성 태그는 보존되고
	// 코드 블록 바깥의 실제 <ElicitationsGroup>과 미완성 꼬리만 제거되어야 한다.
	raw := "본문 시작\n\n" +
		`<FollowUp label="첫 제안" query="첫 질의"/>` + "\n\n" +
		"예시 코드: `<ElicitationsGroup message=\"인라인\"><Elicitation label=\"X\" query=\"X\"/></ElicitationsGroup>`\n\n" +
		`<ElicitationsGroup message="실제 그룹">` + "\n" +
		`  <Elicitation label="항목1" query="질의1"/>` + "\n" +
		`</ElicitationsGroup>` + "\n\n" +
		"```xml\n<Elicitation label=\"코드속미완성\n```\n\n" +
		"<Elicitation label=\"진짜미완성꼬리"

	cleaned, fu, el, had := extractInteractiveSuggestionsWithMode(raw, true)
	if !had {
		t.Fatal("후속 태그 추출 여부가 true여야 함")
	}
	if fu == nil || fu.Label != "첫 제안" || fu.Query != "첫 질의" {
		t.Fatalf("FollowUp 추출 불일치: %+v", fu)
	}
	if el == nil || el.Message != "실제 그룹" || len(el.Items) != 1 || el.Items[0].Label != "항목1" {
		t.Fatalf("ElicitationsGroup 추출 불일치: %+v", el)
	}
	if !strings.Contains(cleaned, "`<ElicitationsGroup message=\"인라인\"><Elicitation label=\"X\" query=\"X\"/></ElicitationsGroup>`") {
		t.Fatalf("인라인 코드 속 예시 태그가 손상되었습니다: %q", cleaned)
	}
	if !strings.Contains(cleaned, "```xml\n<Elicitation label=\"코드속미완성\n```") {
		t.Fatalf("펜스 코드 블록 속 미완성 태그가 손상되었습니다: %q", cleaned)
	}
	if strings.Contains(cleaned, "진짜미완성꼬리") {
		t.Fatalf("코드 바깥 미완성 꼬리가 제거되지 않았습니다: %q", cleaned)
	}
}

func TestDecodeRemyToolCallF8NamespaceAndToolName(t *testing.T) {
	// 1) PC 원격 도구: f8(1: "client", 2: "write_to_file")
	f8Client := NewBuilder()
	f8Client.AppendString(1, "client")
	f8Client.AppendString(2, "write_to_file")

	tcClient := NewBuilder()
	tcClient.AppendString(1, "main.go 수정")
	tcClient.AppendString(5, "파일 쓰기")
	tcClient.AppendMessage(8, f8Client.Bytes())
	tcClient.AppendString(10, "call_client_1")

	// 2) 서버 도구: f8(1: "google", 2: "search")
	f8Server := NewBuilder()
	f8Server.AppendString(1, "google")
	f8Server.AppendString(2, "search")

	tcServer := NewBuilder()
	tcServer.AppendString(2, "웹 검색")
	tcServer.AppendString(5, "Google Search")
	tcServer.AppendMessage(8, f8Server.Bytes())
	tcServer.AppendString(10, "call_server_1")

	remy := NewBuilder()
	remy.AppendMessage(1, tcClient.Bytes())
	remy.AppendMessage(1, tcServer.Bytes())

	status := NewBuilder()
	status.AppendMessage(13, remy.Bytes())

	acts := decodeStatusUpdateResponseDetail(status.Bytes()).Activities
	if len(acts) != 2 {
		t.Fatalf("도구 활동 2건 기대, got=%d (%+v)", len(acts), acts)
	}
	if acts[0].ID != "call_client_1" || acts[0].Namespace != "client" || acts[0].ToolName != "write_to_file" || !acts[0].IsClientTool() {
		t.Fatalf("client 도구 f8 디코딩 불일치: %+v", acts[0])
	}
	if acts[1].ID != "call_server_1" || acts[1].Namespace != "google" || acts[1].ToolName != "search" || acts[1].IsClientTool() {
		t.Fatalf("서버 도구 f8 디코딩 불일치: %+v", acts[1])
	}

	// JSON 하위 호환 검증: 기본값이 false/빈 문자열인 필드는 omitempty로 생략되어야 한다.
	rawJSON, err := json.Marshal(RemoteToolActivity{ID: "x", Name: "view_file"})
	if err != nil {
		t.Fatalf("JSON 직렬화 실패: %v", err)
	}
	s := string(rawJSON)
	if strings.Contains(s, "policy_blocked") || strings.Contains(s, "namespace") || strings.Contains(s, "tool_name") {
		t.Fatalf("빈 필드가 omitempty로 생략되어야 함: %s", s)
	}
}

func TestGetTermsOfServiceVersionCodec(t *testing.T) {
	meta := EncodeChatRequestMetadata("ko-KR", "Asia/Seoul", "test-device-id")
	req := EncodeGetTermsOfServiceVersionRequest("ko-KR", meta)
	fields, err := ParseFields(req)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	var gotLang string
	var gotMeta []byte
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				gotLang = string(f.Bytes)
			}
		case 2:
			if f.WireType == WireBytes {
				gotMeta = f.Bytes
			}
		}
	}
	if gotLang != "ko-KR" {
		t.Fatalf("field 1 mismatch: got=%q want=%q", gotLang, "ko-KR")
	}
	if len(gotMeta) == 0 || string(gotMeta) != string(meta) {
		t.Fatalf("field 2 mismatch: got=%d bytes want=%d bytes", len(gotMeta), len(meta))
	}

	both := NewBuilder()
	both.AppendInt64(1, 100)
	both.AppendInt64(2, 200)
	v, err := DecodeGetTermsOfServiceVersionResponse(both.Bytes())
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if v != 200 {
		t.Fatalf("expected field 2 preference: got=%d want=200", v)
	}

	fallback := NewBuilder()
	fallback.AppendInt64(1, 100)
	v2, err := DecodeGetTermsOfServiceVersionResponse(fallback.Bytes())
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if v2 != 100 {
		t.Fatalf("expected field 1 fallback: got=%d want=100", v2)
	}
}

func TestEncodeAcceptTermsOfServiceRequest(t *testing.T) {
	meta := EncodeChatRequestMetadata("ko-KR", "Asia/Seoul", "test-device-id")
	for _, tc := range []struct {
		name string
		in   int32
		want int32
	}{
		{name: "explicit macOS", in: ClientTypeMacOS, want: ClientTypeMacOS},
		{name: "default when zero", in: 0, want: ClientTypeMacOS},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields, err := ParseFields(EncodeAcceptTermsOfServiceRequest("ko-KR", tc.in, 42, meta))
			if err != nil {
				t.Fatalf("parse failed: %v", err)
			}
			var gotLang string
			var gotClientType int32
			var gotTosVersionNo int64
			var gotMeta []byte
			var foundClientType bool
			var foundTosVersionNo bool
			for _, f := range fields {
				switch f.Num {
				case 2:
					if f.WireType == WireBytes {
						gotLang = string(f.Bytes)
					}
				case 5:
					if f.WireType == WireVarint {
						gotClientType = int32(f.Varint)
						foundClientType = true
					}
				case 6:
					if f.WireType == WireVarint {
						gotTosVersionNo = int64(f.Varint)
						foundTosVersionNo = true
					}
				case 7:
					if f.WireType == WireBytes {
						gotMeta = f.Bytes
					}
				}
			}
			if gotLang != "ko-KR" {
				t.Fatalf("field 2 mismatch: got=%q want=%q", gotLang, "ko-KR")
			}
			if !foundClientType || gotClientType != tc.want {
				t.Fatalf("field 5 mismatch: found=%v got=%d want=%d", foundClientType, gotClientType, tc.want)
			}
			if !foundTosVersionNo || gotTosVersionNo != 42 {
				t.Fatalf("field 6 mismatch: found=%v got=%d want=42", foundTosVersionNo, gotTosVersionNo)
			}
			if len(gotMeta) == 0 || string(gotMeta) != string(meta) {
				t.Fatalf("field 7 mismatch: got=%d bytes want=%d bytes", len(gotMeta), len(meta))
			}
		})
	}
}

func TestEncodeChatRequestMetadataIncludesFileCapabilities(t *testing.T) {
	extractCaps := func(meta []byte) map[int32]bool {
		got := map[int32]bool{}
		fields, err := ParseFields(meta)
		if err != nil {
			t.Fatalf("parse metadata failed: %v", err)
		}
		for _, f := range fields {
			if f.Num != 6 || f.WireType != WireBytes {
				continue
			}
			capFields, err := ParseFields(f.Bytes)
			if err != nil {
				t.Fatalf("parse client_capabilities failed: %v", err)
			}
			for _, cf := range capFields {
				if cf.Num == 2 && cf.WireType == WireVarint {
					got[int32(cf.Varint)] = true
				}
			}
		}
		return got
	}

	meta := EncodeChatRequestMetadata("en-US", "Asia/Manila", "test-device-id")
	caps := extractCaps(meta)
	for _, want := range []int32{68, 97} {
		if !caps[want] {
			t.Fatalf("EncodeChatRequestMetadata missing capability %d: got=%v", want, caps)
		}
	}

	turnReq := EncodeGetConversationTurnRequest(meta, HiddenResponse{
		ConversationID: "c_1",
		RequestID:      "r_1",
		ResponseID:     "rc_1",
	})
	turnMeta := firstBytesField(turnReq, 6)
	turnCaps := extractCaps(turnMeta)
	for _, want := range []int32{68, 97, capabilityOriginalMarkup} {
		if !turnCaps[want] {
			t.Fatalf("EncodeGetConversationTurnRequest missing capability %d: got=%v", want, turnCaps)
		}
	}
}

func TestDecodeGetUserStatusResponseTosRequired(t *testing.T) {
	tosReq := NewBuilder()
	tosReq.AppendInt32(1, UserStatusTosRequired)
	res, err := DecodeGetUserStatusResponse(tosReq.Bytes())
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if res.UserStatus != UserStatusTosRequired || !res.NeedsTosAcceptance() {
		t.Fatalf("expected ToS required: %+v", res)
	}

	eligible := NewBuilder()
	eligible.AppendInt32(1, UserStatusEligible)
	res2, err := DecodeGetUserStatusResponse(eligible.Bytes())
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if res2.UserStatus != UserStatusEligible || res2.NeedsTosAcceptance() {
		t.Fatalf("expected eligible: %+v", res2)
	}
}

func TestDecodeGRPCStatusDetails(t *testing.T) {
	robinStatus := NewBuilder()
	robinStatus.AppendInt32(1, 2)
	robinStatus.AppendString(2, "Review the updated Terms of Service to keep using Gemini. (1040)")
	robinStatus.AppendInt32(3, 1040)

	anyMsg := NewBuilder()
	anyMsg.AppendString(1, "type.googleapis.com/assistant.mobile.robin.RobinStatus")
	anyMsg.AppendMessage(2, robinStatus.Bytes())

	statusMsg := NewBuilder()
	statusMsg.AppendInt32(1, 9)
	statusMsg.AppendMessage(3, anyMsg.Bytes())

	detail, ok := DecodeGRPCStatusDetails(statusMsg.Bytes())
	if !ok {
		t.Fatal("expected detail to be decoded")
	}
	if detail.Category != 2 || detail.Code != 1040 || detail.Message != "Review the updated Terms of Service to keep using Gemini. (1040)" {
		t.Fatalf("unexpected detail: %+v", detail)
	}
}

func TestDecodeSubagentActivitiesAndMerge(t *testing.T) {
	toolCall1 := NewBuilder()
	toolCall1.AppendString(1, "Reading file")
	toolCall1.AppendString(2, "view_file summary")
	toolCall1.AppendString(3, "view")
	toolCall1.AppendString(5, "view_file")
	toolMeta := NewBuilder()
	toolMeta.AppendString(1, "client")
	toolMeta.AppendString(2, "view_file")
	toolCall1.AppendMessage(8, toolMeta.Bytes())
	toolCall1.AppendString(10, "tc_1")

	sub1State := NewBuilder()
	sub1State.AppendInt32(2, 1)
	sub1State.AppendString(3, "Working on research")

	sub1Inner := NewBuilder()
	sub1Inner.AppendMessage(1, toolCall1.Bytes())
	sub1Inner.AppendMessage(3, sub1State.Bytes())
	sub1Inner.AppendString(4, "Analyzing docs")

	sub1 := NewBuilder()
	sub1.AppendString(1, "Researcher")
	sub1.AppendString(2, "c_sub_1")
	sub1.AppendMessage(3, sub1Inner.Bytes())

	sub2Ids := NewBuilder()
	sub2Ids.AppendString(2, "c_sub_2")

	sub2State := NewBuilder()
	sub2State.AppendInt32(2, 2)
	sub2State.AppendString(3, "Finished")

	sub2Inner := NewBuilder()
	sub2Inner.AppendMessage(3, sub2State.Bytes())
	sub2Inner.AppendMessage(5, sub2Ids.Bytes())
	sub2Inner.AppendString(9, "Writer")
	sub2Inner.AppendString(10, "Draft ready")

	sub2 := NewBuilder()
	sub2.AppendMessage(3, sub2Inner.Bytes())

	remy := NewBuilder()
	remy.AppendMessage(11, sub1.Bytes())
	remy.AppendMessage(11, sub2.Bytes())

	status := NewBuilder()
	status.AppendMessage(13, remy.Bytes())

	ids := NewBuilder()
	ids.AppendString(1, "c_parent")
	ids.AppendString(2, "r_parent")

	cgr := NewBuilder()
	cgr.AppendMessage(2, ids.Bytes())
	cgr.AppendMessage(6, status.Bytes())

	stream := NewBuilder()
	stream.AppendMessage(1, cgr.Bytes())

	respFrame := NewBuilder()
	respFrame.AppendMessage(extClientGenerateRespStream, stream.Bytes())

	chunks, err := DecodeProcessQueryResponseFrame(respFrame.Bytes())
	if err != nil || len(chunks) != 1 {
		t.Fatalf("DecodeProcessQueryResponseFrame failed: len=%d err=%v", len(chunks), err)
	}
	if len(chunks[0].Subagents) != 2 {
		t.Fatalf("expected 2 subagents, got=%d (%+v)", len(chunks[0].Subagents), chunks[0].Subagents)
	}
	s1 := chunks[0].Subagents[0]
	if s1.ConversationID != "c_sub_1" || s1.Title != "Researcher" || s1.State != 1 || s1.StatusText != "Working on research" || s1.ThoughtSummary != "Analyzing docs" || s1.Completed {
		t.Fatalf("unexpected subagent 1: %+v", s1)
	}
	if len(s1.ToolActivities) != 1 || s1.ToolActivities[0].ID != "tc_1" || s1.ToolActivities[0].Namespace != "client" {
		t.Fatalf("unexpected subagent 1 tools: %+v", s1.ToolActivities)
	}
	s2 := chunks[0].Subagents[1]
	if s2.ConversationID != "c_sub_2" || s2.Title != "Writer" || s2.State != 2 || s2.Summary != "Draft ready" || !s2.Completed {
		t.Fatalf("unexpected subagent 2: %+v", s2)
	}

	sub1DoneInner := NewBuilder()
	sub1DoneInner.AppendString(10, "Research complete")
	sub1DoneInner.AppendInt32(14, 1)
	sub1Done := NewBuilder()
	sub1Done.AppendString(1, "Researcher")
	sub1Done.AppendString(2, "c_sub_1")
	sub1Done.AppendMessage(3, sub1DoneInner.Bytes())

	remyDone := NewBuilder()
	remyDone.AppendMessage(11, sub1Done.Bytes())
	statusDone := NewBuilder()
	statusDone.AppendMessage(13, remyDone.Bytes())

	savedResp := NewBuilder()
	savedResp.AppendMessage(5, status.Bytes())
	savedResp.AppendMessage(5, statusDone.Bytes())

	turn := NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(4, savedResp.Bytes())

	turnsResp := NewBuilder()
	turnsResp.AppendMessage(1, turn.Bytes())

	decoded, err := DecodeListConversationTurnsResponse(turnsResp.Bytes())
	if err != nil || len(decoded.Turns) != 1 {
		t.Fatalf("DecodeListConversationTurnsResponse failed: len=%d err=%v", len(decoded.Turns), err)
	}
	gotSubs := decoded.Turns[0].Subagents
	if len(gotSubs) != 2 {
		t.Fatalf("expected 2 merged subagents in turn, got=%d (%+v)", len(gotSubs), gotSubs)
	}
	if gotSubs[0].ConversationID != "c_sub_1" || !gotSubs[0].Completed || gotSubs[0].Summary != "Research complete" || gotSubs[0].ThoughtSummary != "Analyzing docs" || len(gotSubs[0].ToolActivities) != 1 {
		t.Fatalf("merged subagent 1 mismatch: %+v", gotSubs[0])
	}

	merged := MergeSubagentActivities(
		[]SubagentActivity{{ConversationID: "c_a", Title: "Alpha", StatusText: "Running", ToolActivities: []RemoteToolActivity{{ID: "t1", Name: "search"}}}},
		[]SubagentActivity{{ConversationID: "c_a", Summary: "Done", Completed: true, ToolActivities: []RemoteToolActivity{{ID: "t1", Name: "search"}, {ID: "t2", Name: "read"}}}},
	)
	if len(merged) != 1 || merged[0].Title != "Alpha" || merged[0].StatusText != "Running" || merged[0].Summary != "Done" || !merged[0].Completed || len(merged[0].ToolActivities) != 2 {
		t.Fatalf("MergeSubagentActivities mismatch: %+v", merged)
	}
}

// 실서버는 도구 식별값을 한 겹 더 감싸 보낸다: f8 { 1: { 1: namespace, 2: tool_name } }.
func TestDecodeRemyToolCallWrappedIdentity(t *testing.T) {
	remy := NewBuilder()
	for _, tool := range [][3]string{
		{"client", "write_to_file", "call_1"},
		{"google", "search", "call_2"},
	} {
		id := NewBuilder()
		id.AppendString(1, tool[0])
		id.AppendString(2, tool[1])
		wrapped := NewBuilder()
		wrapped.AppendMessage(1, id.Bytes())

		call := NewBuilder()
		call.AppendString(5, "도구")
		call.AppendMessage(8, wrapped.Bytes())
		call.AppendString(10, tool[2])
		remy.AppendMessage(1, call.Bytes())
	}
	status := NewBuilder()
	status.AppendMessage(13, remy.Bytes())

	acts := decodeStatusUpdateResponseDetail(status.Bytes()).Activities
	if len(acts) != 2 {
		t.Fatalf("도구 활동 2건 기대: %+v", acts)
	}
	if a := acts[0]; a.ID != "call_1" || a.Namespace != "client" || a.ToolName != "write_to_file" || !a.IsClientTool() {
		t.Fatalf("client 도구 디코딩 불일치: %+v", a)
	}
	if a := acts[1]; a.ID != "call_2" || a.Namespace != "google" || a.ToolName != "search" || a.IsClientTool() {
		t.Fatalf("서버 도구 디코딩 불일치: %+v", a)
	}
}

func TestCanCheckArrivalNeedsCallIDThatReachesPC(t *testing.T) {
	for _, tc := range []struct {
		act  RemoteToolActivity
		want bool
	}{
		{RemoteToolActivity{ID: "call_1", Namespace: "client", ToolName: "view_file"}, true},
		{RemoteToolActivity{ID: "", Namespace: "client", ToolName: "view_file"}, false},
		{RemoteToolActivity{ID: "call_1", Namespace: "google", ToolName: "search"}, false},
		// 서버가 PC로 보낼 때 ID를 비우는 도구
		{RemoteToolActivity{ID: "call_1", Namespace: "client", ToolName: "list_mcp"}, false},
		{RemoteToolActivity{ID: "call_1", Namespace: "client", ToolName: "execute_mcp"}, false},
	} {
		if got := tc.act.CanCheckArrival(); got != tc.want {
			t.Errorf("CanCheckArrival(%+v) = %v, want %v", tc.act, got, tc.want)
		}
	}
}

func TestDecodeActionCardAndAwaitingInputAndNestedRemyToolIdentity(t *testing.T) {
	dt := NewBuilder()
	dt.AppendString(1, "\nF\n\nhttp://googleusercontent.com/action_card_content/1699684628081590327")
	mr := NewBuilder()
	mr.AppendString(1, "rc_d097a7f5b525d282")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendString(4, "")
	mr.AppendInt32(19, CompletenessComplete)

	nestedIdentInner := NewBuilder()
	nestedIdentInner.AppendString(1, "client")
	nestedIdentInner.AppendString(2, "execute_mcp")
	nestedIdent := NewBuilder()
	nestedIdent.AppendMessage(1, nestedIdentInner.Bytes())

	nestedCall := NewBuilder()
	nestedCall.AppendString(5, "Running MCP tool")
	nestedCall.AppendMessage(8, nestedIdent.Bytes())
	nestedCall.AppendString(10, "call_nested_1")

	flatIdent := NewBuilder()
	flatIdent.AppendString(1, "client")
	flatIdent.AppendString(2, "read_file")

	flatCall := NewBuilder()
	flatCall.AppendString(5, "Reading file")
	flatCall.AppendMessage(8, flatIdent.Bytes())
	flatCall.AppendString(10, "call_flat_1")

	pauseState := NewBuilder()
	pauseState.AppendInt32(1, 2)
	pauseState.AppendString(2, "c_a5b8f0331b738949")

	remy := NewBuilder()
	remy.AppendMessage(1, nestedCall.Bytes())
	remy.AppendMessage(1, flatCall.Bytes())
	remy.AppendMessage(5, pauseState.Bytes())

	status := NewBuilder()
	status.AppendMessage(13, remy.Bytes())

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendString(4, "rc_d097a7f5b525d282")
	savedResp.AppendMessage(5, status.Bytes())
	savedResp.AppendInt32(10, 1)

	ids := NewBuilder()
	ids.AppendString(1, "c_a5b8f0331b738949")
	ids.AppendString(2, "r_134015137c0da2c9")

	turn := NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(4, savedResp.Bytes())

	resp := NewBuilder()
	resp.AppendMessage(1, turn.Bytes())

	decoded, err := DecodeListConversationTurnsResponse(resp.Bytes())
	if err != nil || len(decoded.Turns) != 1 {
		t.Fatalf("decode turns failed: turns=%d err=%v", len(decoded.Turns), err)
	}
	got := decoded.Turns[0]
	if !got.AwaitingInput {
		t.Fatalf("expected AwaitingInput=true")
	}
	if strings.Contains(got.ModelText, "action_card_content") {
		t.Fatalf("raw action_card_content URL leaked into ModelText: %q", got.ModelText)
	}
	if got.ModelText != "F" {
		t.Fatalf("unexpected ModelText: got=%q want=%q", got.ModelText, "F")
	}
	if len(got.ActionCards) != 1 || got.ActionCards[0].ID != "1699684628081590327" ||
		got.ActionCards[0].URL != "http://googleusercontent.com/action_card_content/1699684628081590327" {
		t.Fatalf("unexpected ActionCards: %+v", got.ActionCards)
	}
	if len(got.ToolActivities) != 2 {
		t.Fatalf("expected 2 tool activities, got %d: %+v", len(got.ToolActivities), got.ToolActivities)
	}
	if got.ToolActivities[0].Namespace != "client" || got.ToolActivities[0].ToolName != "execute_mcp" || !got.ToolActivities[0].IsClientTool() {
		t.Fatalf("nested #8.#1 decode mismatch: %+v", got.ToolActivities[0])
	}
	if got.ToolActivities[1].Namespace != "client" || got.ToolActivities[1].ToolName != "read_file" || !got.ToolActivities[1].IsClientTool() {
		t.Fatalf("flat #8 decode mismatch: %+v", got.ToolActivities[1])
	}

	cgr := NewBuilder()
	cgr.AppendMessage(1, mr.Bytes())
	cgr.AppendMessage(2, ids.Bytes())
	cgr.AppendMessage(6, status.Bytes())
	stream := NewBuilder()
	stream.AppendMessage(1, cgr.Bytes())
	frame := NewBuilder()
	frame.AppendMessage(extClientGenerateRespStream, stream.Bytes())

	chunks, err := DecodeProcessQueryResponseFrame(frame.Bytes())
	if err != nil || len(chunks) != 1 {
		t.Fatalf("decode stream frame failed: chunks=%d err=%v", len(chunks), err)
	}
	ch := chunks[0]
	if !ch.AwaitingInput {
		t.Fatalf("expected chunk AwaitingInput=true")
	}
	if strings.Contains(ch.Text, "action_card_content") {
		t.Fatalf("raw action_card_content URL leaked into chunk.Text: %q", ch.Text)
	}
	if len(ch.ActionCards) != 1 || ch.ActionCards[0].ID != "1699684628081590327" {
		t.Fatalf("unexpected chunk ActionCards: %+v", ch.ActionCards)
	}
}

func buildConfirmationCard154Fixture() []byte {
	allowAction := NewBuilder()
	allowAction.AppendString(4, "Allow")
	allowBtn := NewBuilder()
	allowBtn.AppendString(1, "Allow")
	allowBtn.AppendMessage(2, allowAction.Bytes())
	allowBtn.AppendString(10, "Allowed")

	cancelAction := NewBuilder()
	cancelAction.AppendString(4, "Cancel")
	cancelBtn := NewBuilder()
	cancelBtn.AppendString(1, "Cancel")
	cancelBtn.AppendMessage(2, cancelAction.Bytes())
	cancelBtn.AppendString(10, "Canceled")

	details := NewBuilder()
	details.AppendString(1, "terminal")
	details.AppendString(2, "Details")
	details.AppendString(3, `{"prompt":"Run live test"}`)

	confirm := NewBuilder()
	confirm.AppendString(2, "Run delegate_task?")
	confirm.AppendString(3, "Allow Gemini to run delegate_task on your machine?")
	confirm.AppendMessage(7, allowBtn.Bytes())
	confirm.AppendMessage(9, cancelBtn.Bytes())
	confirm.AppendInt32(10, 1)
	confirm.AppendMessage(12, details.Bytes())

	extMap := NewBuilder()
	extMap.AppendMessage(154, confirm.Bytes())

	cardContent := NewBuilder()
	cardContent.AppendString(1, "http://googleusercontent.com/action_card_content/11030807301645194019")
	cardContent.AppendMessage(2, extMap.Bytes())

	richExt := NewBuilder()
	richExt.AppendMessage(35, cardContent.Bytes())
	return richExt.Bytes()
}

func TestDecodeActionCardConfirmationExtension154(t *testing.T) {
	richExt := buildConfirmationCard154Fixture()

	dt := NewBuilder()
	dt.AppendString(1, "\n\nhttp://googleusercontent.com/action_card_content/11030807301645194019")

	mr := NewBuilder()
	mr.AppendString(1, "rc_47b664fc480af658")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendMessage(13, richExt)
	mr.AppendInt32(19, CompletenessComplete)

	pauseState := NewBuilder()
	pauseState.AppendInt32(1, 2)
	remy := NewBuilder()
	remy.AppendMessage(5, pauseState.Bytes())
	status := NewBuilder()
	status.AppendMessage(13, remy.Bytes())

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendMessage(5, status.Bytes())

	ids := NewBuilder()
	ids.AppendString(1, "c_confirm_test")
	ids.AppendString(2, "r_confirm_test")

	turn := NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(4, savedResp.Bytes())

	resp := NewBuilder()
	resp.AppendMessage(1, turn.Bytes())

	decoded, err := DecodeListConversationTurnsResponse(resp.Bytes())
	if err != nil || len(decoded.Turns) != 1 {
		t.Fatalf("decode turns failed: turns=%d err=%v", len(decoded.Turns), err)
	}
	cards := decoded.Turns[0].ActionCards
	if len(cards) != 1 {
		t.Fatalf("expected 1 action card, got %+v", cards)
	}
	c := cards[0]
	if c.ID != "11030807301645194019" ||
		c.Title != "Run delegate_task?" ||
		c.Description != "Allow Gemini to run delegate_task on your machine?" ||
		c.DetailsLabel != "Details" ||
		c.DetailsBody != `{"prompt":"Run live test"}` ||
		c.AllowLabel != "Allow" ||
		c.AllowReply != "Allow" ||
		c.CancelLabel != "Cancel" ||
		c.CancelReply != "Cancel" {
		t.Fatalf("unexpected decoded confirmation card: %+v", c)
	}

	merged := MergeActionCardMetadata(cards, []ActionCard{{
		ID:  "11030807301645194019",
		URL: "http://googleusercontent.com/action_card_content/11030807301645194019",
	}})
	if len(merged) != 1 || merged[0].Title != "Run delegate_task?" || merged[0].AllowReply != "Allow" {
		t.Fatalf("MergeActionCardMetadata lost decoded fields: %+v", merged)
	}
	if cleared := MergeActionCardMetadata(cards, nil); len(cleared) != 0 {
		t.Fatalf("MergeActionCardMetadata should not revive removed cards: %+v", cleared)
	}
}

func FuzzDecodeActionCardExtensions(f *testing.F) {
	f.Add(buildConfirmationCard154Fixture())
	f.Add([]byte{})
	f.Add([]byte{0x9a, 0x02, 0x00})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})

	f.Fuzz(func(t *testing.T, data []byte) {
		cards := decodeActionCardExtensions(data)
		for _, c := range cards {
			if c.ID == "" && c.Title == "" && c.Description == "" {
				t.Fatalf("returned empty ActionCard: %+v", c)
			}
		}
		_ = MergeActionCardMetadata(cards, cards)
	})
}

func TestExtractActionCardsPreservesCodeBlocks(t *testing.T) {
	raw := "예시:\n```\nhttp://googleusercontent.com/action_card_content/999\n```\n"
	cleaned, cards := extractActionCards(raw)
	if len(cards) != 0 {
		t.Fatalf("expected code-fenced action card URL to be ignored, got %+v", cards)
	}
	if cleaned != raw {
		t.Fatalf("expected code-fenced text unchanged: got=%q want=%q", cleaned, raw)
	}
}

func decodeTestTurn(t *testing.T, savedResp []byte) ConversationTurn {
	t.Helper()
	turn := NewBuilder()
	turn.AppendMessage(4, savedResp)
	resp := NewBuilder()
	resp.AppendMessage(1, turn.Bytes())
	decoded, err := DecodeListConversationTurnsResponse(resp.Bytes())
	if err != nil || len(decoded.Turns) != 1 {
		t.Fatalf("decode turns failed: turns=%d err=%v", len(decoded.Turns), err)
	}
	return decoded.Turns[0]
}

func buildRemyStatus(thinking string, state int32, summary string) []byte {
	remy := NewBuilder()
	if thinking != "" {
		remy.AppendString(4, thinking)
	}
	if state != 0 {
		ps := NewBuilder()
		ps.AppendInt32(1, state)
		remy.AppendMessage(5, ps.Bytes())
	}
	if summary != "" {
		remy.AppendString(10, summary)
	}
	status := NewBuilder()
	status.AppendMessage(13, remy.Bytes())
	return status.Bytes()
}

func TestDecodeCompletedTurnIgnoresSavedResponseField10ForAwaitingInput(t *testing.T) {
	mr := NewBuilder()
	mr.AppendString(1, "rc_done")
	dt := NewBuilder()
	dt.AppendString(1, "완료된 답변")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendInt32(19, CompletenessComplete)

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendInt32(10, 1)

	got := decodeTestTurn(t, savedResp.Bytes())
	if got.AwaitingInput {
		t.Fatalf("expected AwaitingInput=false for completed turn")
	}
	if got.ModelText != "완료된 답변" {
		t.Fatalf("unexpected ModelText: %q", got.ModelText)
	}
}

func TestDecodeTurnRemyStateLaterCompletionClearsAwaitingInput(t *testing.T) {
	mr := NewBuilder()
	mr.AppendString(1, "rc_resume")
	dt := NewBuilder()
	dt.AppendString(1, "이어서 완료")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendInt32(19, CompletenessComplete)

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendMessage(5, buildRemyStatus("", 2, ""))
	savedResp.AppendMessage(5, buildRemyStatus("", 1, "완료"))
	savedResp.AppendInt32(10, 1)

	got := decodeTestTurn(t, savedResp.Bytes())
	if got.AwaitingInput {
		t.Fatalf("expected AwaitingInput=false after remy state completed")
	}
}

func TestDecodeTurnRemyPauseStateOverridesSavedResponseField10(t *testing.T) {
	mr := NewBuilder()
	mr.AppendString(1, "rc_pause")
	dt := NewBuilder()
	dt.AppendString(1, "질문")
	mr.AppendMessage(2, dt.Bytes())

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendMessage(5, buildRemyStatus("", 2, ""))
	savedResp.AppendInt32(10, 1)

	got := decodeTestTurn(t, savedResp.Bytes())
	if !got.AwaitingInput {
		t.Fatalf("expected AwaitingInput=true when remy state is awaiting input")
	}
}

func TestDecodeTurnCollectsRemyThinkingAndUsesSummaryStatus(t *testing.T) {
	mr := NewBuilder()
	mr.AppendString(1, "rc_task")
	dt := NewBuilder()
	dt.AppendString(1, "최종 본문")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendInt32(19, CompletenessComplete)

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendMessage(5, buildRemyStatus("Mapping out your research steps\n\n", 4, ""))
	savedResp.AppendMessage(5, buildRemyStatus("Browsing Gemini documentation online...\n\n", 4, ""))
	savedResp.AppendMessage(5, buildRemyStatus("Mapping out your research steps\n\n", 4, ""))
	savedResp.AppendMessage(5, buildRemyStatus("Reading the documentation\n\n", 1, "작업을 마쳤습니다."))

	got := decodeTestTurn(t, savedResp.Bytes())
	wantThoughts := "Mapping out your research steps\n\nBrowsing Gemini documentation online...\n\nReading the documentation"
	if got.Thoughts != wantThoughts {
		t.Fatalf("Thoughts mismatch:\ngot  =%q\nwant =%q", got.Thoughts, wantThoughts)
	}
	if got.StatusText != "작업을 마쳤습니다." {
		t.Fatalf("StatusText mismatch: got=%q want=%q", got.StatusText, "작업을 마쳤습니다.")
	}
}

func TestDecodeClientGenerateResponseRemyStateAndThinking(t *testing.T) {
	ids := NewBuilder()
	ids.AppendString(1, "c_task")
	ids.AppendString(2, "r_task")
	cgr := NewBuilder()
	cgr.AppendMessage(2, ids.Bytes())
	cgr.AppendMessage(6, buildRemyStatus("Browsing docs\n\n", 4, "요약"))
	stream := NewBuilder()
	stream.AppendMessage(1, cgr.Bytes())
	frame := NewBuilder()
	frame.AppendMessage(extClientGenerateRespStream, stream.Bytes())

	chunks, err := DecodeProcessQueryResponseFrame(frame.Bytes())
	if err != nil || len(chunks) != 1 {
		t.Fatalf("decode stream frame failed: chunks=%d err=%v", len(chunks), err)
	}
	ch := chunks[0]
	if !ch.HasRemyState || ch.AwaitingInput {
		t.Fatalf("unexpected remy state flags: has=%v awaiting=%v", ch.HasRemyState, ch.AwaitingInput)
	}
	if ch.Thoughts != "Browsing docs" {
		t.Fatalf("unexpected remy chunk Thoughts: %q", ch.Thoughts)
	}
	if ch.StatusText != "요약" {
		t.Fatalf("unexpected remy chunk StatusText: %q", ch.StatusText)
	}

	cgrPaused := NewBuilder()
	cgrPaused.AppendMessage(6, buildRemyStatus("", 2, ""))
	streamPaused := NewBuilder()
	streamPaused.AppendMessage(1, cgrPaused.Bytes())
	framePaused := NewBuilder()
	framePaused.AppendMessage(extClientGenerateRespStream, streamPaused.Bytes())
	chunks, err = DecodeProcessQueryResponseFrame(framePaused.Bytes())
	if err != nil || len(chunks) != 1 {
		t.Fatalf("decode paused frame failed: chunks=%d err=%v", len(chunks), err)
	}
	if !chunks[0].HasRemyState || !chunks[0].AwaitingInput {
		t.Fatalf("unexpected paused remy flags: has=%v awaiting=%v", chunks[0].HasRemyState, chunks[0].AwaitingInput)
	}
}

func TestExtractActionCardsHandlesPunctuationAndParentheses(t *testing.T) {
	httpPrefix := "http://" + "googleusercontent.com/action_card_content/"
	httpsPrefix := "https://" + "googleusercontent.com/action_card_content/"

	cleaned, cards := extractActionCards("See " + httpPrefix + "12345.")
	if cleaned != "See ." {
		t.Fatalf("expected trailing period preserved, got %q", cleaned)
	}
	if len(cards) != 1 || cards[0].ID != "12345" || cards[0].URL != httpPrefix+"12345" {
		t.Fatalf("unexpected cards for trailing period: %+v", cards)
	}

	cleanedParen, cardsParen := extractActionCards("Check (" + httpsPrefix + "card.v1)")
	if cleanedParen != "Check ()" {
		t.Fatalf("expected balanced parentheses preserved, got %q", cleanedParen)
	}
	if len(cardsParen) != 1 || cardsParen[0].ID != "card.v1" {
		t.Fatalf("unexpected cards for parenthesized url: %+v", cardsParen)
	}

	cleanedLink, cardsLink := extractActionCards("Run [Approval](" + httpsPrefix + "card_2) now")
	if cleanedLink != "Run  now" {
		t.Fatalf("expected markdown link removed cleanly, got %q", cleanedLink)
	}
	if len(cardsLink) != 1 || cardsLink[0].ID != "card_2" {
		t.Fatalf("unexpected cards for markdown link: %+v", cardsLink)
	}
}

func TestExtractActionCardsPreservesBlankLinesInsideCodeBlocks(t *testing.T) {
	raw := "Intro\n\n\n\n```python\na = 1\n\n\n\nb = 2\n```\n\n\n\nhttp://googleusercontent.com/action_card_content/42\n"
	cleaned, cards := extractActionCards(raw)
	if len(cards) != 1 || cards[0].ID != "42" {
		t.Fatalf("unexpected cards: %+v", cards)
	}
	want := "Intro\n\n```python\na = 1\n\n\n\nb = 2\n```"
	if cleaned != want {
		t.Fatalf("code block blank lines altered:\ngot:  %q\nwant: %q", cleaned, want)
	}
}

func TestDecodeStoppedTurnIsNotAwaitingInput(t *testing.T) {
	mr := NewBuilder()
	mr.AppendString(1, "rc_stopped")
	mr.AppendInt32(19, CompletenessComplete)
	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendMessage(5, buildRemyStatus("Asking", 2, ""))
	if !decodeTestTurn(t, savedResp.Bytes()).AwaitingInput {
		t.Fatal("a paused turn must wait for the user")
	}
	savedResp.AppendInt32(11, 1)
	if got := decodeTestTurn(t, savedResp.Bytes()); !got.Aborted || got.AwaitingInput {
		t.Fatalf("a stopped turn must not wait for the user: aborted=%v awaiting=%v", got.Aborted, got.AwaitingInput)
	}
}

func TestHalfStreamedActionCardURLIsNeverShown(t *testing.T) {
	decode := func(text string, state int32) decodedModelResponse {
		dt := NewBuilder()
		dt.AppendString(1, text)
		mr := NewBuilder()
		mr.AppendMessage(2, dt.Bytes())
		mr.AppendInt32(19, state)
		return decodeModelResponse(mr.Bytes())
	}
	for _, card := range []string{actionCardURLPath + "1699684628081590327", "[Approve](http://" + actionCardURLPath + "17)"} {
		if !strings.HasPrefix(card, "[") {
			card = "https://" + card
		}
		full := "Intro\n\n" + card
		for n := strings.Index(full, "://") + 3; n <= len(full); n++ {
			got := decode(full[:n], CompletenessPartial)
			if n < len(full) && len(got.ActionCards) != 0 {
				t.Fatalf("a card was made from a cut URL %q: %+v", full[:n], got.ActionCards)
			}
			if got.Text != "Intro" {
				t.Fatalf("URL piece shown while streaming %q: %q", full[:n], got.Text)
			}
		}
		if got := decode(full, CompletenessComplete); got.Text != "Intro" || len(got.ActionCards) != 1 {
			t.Fatalf("finished text: %q %+v", got.Text, got.ActionCards)
		}
	}
	for _, text := range []string{
		"See https://example.com/a",
		"See https://googleusercontent.com/other/1",
		"```\nhttp://" + actionCardURLPath + "1",
		"Use `http://" + actionCardURLPath + "1`",
	} {
		if got := decode(text, CompletenessPartial); got.Text != text || len(got.ActionCards) != 0 {
			t.Fatalf("%q was changed to %q %+v", text, got.Text, got.ActionCards)
		}
	}
}

func TestStripFileTags(t *testing.T) {
	const uuid1 = "a1b2c3d4-e5f6-7890-abcd-ef1234567890"
	const uuid2 = "ABCDEF01-2345-6789-abcd-0123456789ef"
	tag1 := "[file-tag: code-generated-file-" + uuid1 + "]"
	tag2 := "[file-tag: code-generated-file-" + uuid2 + "]"

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "complete marker between paragraphs",
			in:   "Here is your CSV.\n\n" + tag1 + "\n\nLet me know if you need changes.",
			want: "Here is your CSV.\n\nLet me know if you need changes.",
		},
		{
			name: "complete marker on single line between lines",
			in:   "Created report.csv:\n" + tag1 + "\nSummary follows.",
			want: "Created report.csv:\nSummary follows.",
		},
		{
			name: "complete marker at end of message",
			in:   "Here is your file.\n\n" + tag1,
			want: "Here is your file.",
		},
		{
			name: "complete marker at start of message",
			in:   tag1 + "\n\nHere is your file.",
			want: "Here is your file.",
		},
		{
			name: "only complete marker",
			in:   tag1,
			want: "",
		},
		{
			name: "inline marker between words",
			in:   "Before " + tag1 + " After",
			want: "Before After",
		},
		{
			name: "inline marker at end of line",
			in:   "Here is the file: " + tag1,
			want: "Here is the file:",
		},
		{
			name: "inline marker at start of line",
			in:   tag1 + " Summary.",
			want: "Summary.",
		},
		{
			name: "marker immediately followed by text",
			in:   "Before " + tag1 + "After",
			want: "Before After",
		},
		{
			name: "marker tightly between words",
			in:   "Before" + tag1 + "After",
			want: "BeforeAfter",
		},
		{
			name: "multiple markers on consecutive lines",
			in:   "Files ready.\n\n" + tag1 + "\n" + tag2 + "\n\nDone.",
			want: "Files ready.\n\nDone.",
		},
		{
			name: "multiple markers inline",
			in:   "Files " + tag1 + " " + tag2 + " ready.",
			want: "Files ready.",
		},
		{
			name: "mid-stream bare prefix",
			in:   "Here is your file.\n\n[file-tag:",
			want: "Here is your file.",
		},
		{
			name: "mid-stream partial id",
			in:   "Here is your file. [file-tag: code-generated-file-abc",
			want: "Here is your file.",
		},
		{
			name: "preserved inside fenced backtick code block",
			in:   "Example:\n```text\n" + tag1 + "\n```\nEnd.",
			want: "Example:\n```text\n" + tag1 + "\n```\nEnd.",
		},
		{
			name: "preserved inside fenced tilde code block",
			in:   "Example:\n~~~\n" + tag1 + "\n~~~",
			want: "Example:\n~~~\n" + tag1 + "\n~~~",
		},
		{
			name: "preserved inside unclosed fenced code block",
			in:   "Example:\n```\n" + tag1 + "\n[file-tag: code-generated-file-abc",
			want: "Example:\n```\n" + tag1 + "\n[file-tag: code-generated-file-abc",
		},
		{
			name: "preserved inside inline code span",
			in:   "Literal `" + tag1 + "` and `[file-tag:` stay.",
			want: "Literal `" + tag1 + "` and `[file-tag:` stay.",
		},
		{
			name: "mixed code span and real marker on same line",
			in:   "Doc `" + tag1 + "` " + tag2,
			want: "Doc `" + tag1 + "`",
		},
		{
			name: "mixed incomplete code span and incomplete trailing marker",
			in:   "Doc `[file-tag: partial` and [file-tag: code-generated-file-abc",
			want: "Doc `[file-tag: partial` and",
		},
		{
			name: "blank lines inside code block preserved when stripping outside",
			in:   "Intro\n\n```py\na = 1\n\n\n\nb = 2\n```\n\n" + tag1,
			want: "Intro\n\n```py\na = 1\n\n\n\nb = 2\n```\n",
		},
		{
			name: "unrelated bracket text preserved",
			in:   "See [note], [file-tag: other], [file-tag: code-generated-file-], [file-tag: code-generated-file-xyz].",
			want: "See [note], [file-tag: other], [file-tag: code-generated-file-], [file-tag: code-generated-file-xyz].",
		},
		{
			name: "unclosed non-trailing file-tag in middle of text preserved",
			in:   "Line 1 [file-tag: draft\nLine 2 normal",
			want: "Line 1 [file-tag: draft\nLine 2 normal",
		},
		{
			name: "crlf line endings",
			in:   "Line 1\r\n" + tag1 + "\r\nLine 2",
			want: "Line 1\r\nLine 2",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripFileTags(tc.in); got != tc.want {
				t.Fatalf("stripFileTags(%q)\ngot  = %q\nwant = %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDecodeModelResponseAndStreamStripsFileTags(t *testing.T) {
	const tag = "[file-tag: code-generated-file-12345678-90ab-cdef-1234-567890abcdef]"

	buildStreamFrame := func(display, clean string, completeness int32) []byte {
		dt := NewBuilder()
		dt.AppendString(1, display)
		mr := NewBuilder()
		mr.AppendString(1, "rc_file")
		mr.AppendMessage(2, dt.Bytes())
		if clean != "" {
			mr.AppendString(4, clean)
		}
		mr.AppendInt32(19, completeness)

		ids := NewBuilder()
		ids.AppendString(1, "c_file")
		ids.AppendString(2, "r_file")

		cgr := NewBuilder()
		cgr.AppendMessage(1, mr.Bytes())
		cgr.AppendMessage(2, ids.Bytes())

		stream := NewBuilder()
		stream.AppendMessage(1, cgr.Bytes())

		frame := NewBuilder()
		frame.AppendMessage(extClientGenerateRespStream, stream.Bytes())
		return frame.Bytes()
	}

	fullDisplay := "Created report.csv.\n\n" + tag + "\n\nReady to download."
	for cut := strings.Index(fullDisplay, "[file-tag:") + len("[file-tag:"); cut <= len(fullDisplay); cut++ {
		chunks, err := DecodeProcessQueryResponseFrame(buildStreamFrame(fullDisplay[:cut], "", CompletenessPartial))
		if err != nil || len(chunks) != 1 {
			t.Fatalf("DecodeProcessQueryResponseFrame failed at cut %d: chunks=%d err=%v", cut, len(chunks), err)
		}
		if strings.Contains(chunks[0].Text, "[file-tag:") {
			t.Fatalf("raw file-tag leaked at cut %d: %q", cut, chunks[0].Text)
		}
	}

	chunks, err := DecodeProcessQueryResponseFrame(buildStreamFrame(fullDisplay, "", CompletenessComplete))
	if err != nil || len(chunks) != 1 {
		t.Fatalf("DecodeProcessQueryResponseFrame complete failed: chunks=%d err=%v", len(chunks), err)
	}
	if want := "Created report.csv.\n\nReady to download."; chunks[0].Text != want {
		t.Fatalf("complete stream text mismatch: got=%q want=%q", chunks[0].Text, want)
	}

	codeDisplay := "Format:\n```\n" + tag + "\n```\nInline `" + tag + "`."
	codeChunks, err := DecodeProcessQueryResponseFrame(buildStreamFrame(codeDisplay, "", CompletenessComplete))
	if err != nil || len(codeChunks) != 1 {
		t.Fatalf("DecodeProcessQueryResponseFrame code failed: chunks=%d err=%v", len(codeChunks), err)
	}
	if codeChunks[0].Text != codeDisplay {
		t.Fatalf("code block file-tag was altered: got=%q want=%q", codeChunks[0].Text, codeDisplay)
	}

	mrSaved := NewBuilder()
	mrSaved.AppendString(1, "rc_saved")
	dtSaved := NewBuilder()
	dtSaved.AppendString(1, "Saved.\n\n"+tag)
	mrSaved.AppendMessage(2, dtSaved.Bytes())
	mrSaved.AppendString(4, "Saved.\n\n"+tag)
	mrSaved.AppendInt32(19, CompletenessComplete)
	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mrSaved.Bytes())
	gotTurn := decodeTestTurn(t, savedResp.Bytes())
	if gotTurn.ModelText != "Saved." {
		t.Fatalf("saved turn leaked file-tag via cleanText: got=%q want=%q", gotTurn.ModelText, "Saved.")
	}

	revealedList := turnWithAnswer("rc_rev", "Intro.\n\n"+tag+"\n\n"+lmdxURL+"Ab1", "Intro.\n\n"+tag, CompletenessComplete)
	revRes, err := DecodeListConversationTurnsRevealed(revealedList, map[string]RevealedText{
		"rc_rev": {Display: "Intro.\n\n" + tag, Clean: "Intro.\n\n" + tag},
	})
	if err != nil || len(revRes.Turns) != 1 || revRes.Turns[0].ModelText != "Intro." {
		t.Fatalf("revealed turn leaked file-tag: turns=%+v err=%v", revRes.Turns, err)
	}
}

func FuzzStripFileTags(f *testing.F) {
	seeds := []string{
		"",
		"plain text",
		"[file-tag:",
		"[file-tag: code-generated-file-1234abcd-5678-ef90-1234-567890abcdef]",
		"Intro\n\n[file-tag: code-generated-file-a1b2]\n\nOutro",
		"Intro [file-tag: code-generated-file-a1b2",
		"```\n[file-tag: code-generated-file-a1b2]\n```",
		"```\n[file-tag: code-generated-file-a1b2",
		"`[file-tag: code-generated-file-a1b2]` [file-tag: code-generated-file-c3d4]",
		"[file-tag:[file-tag: code-generated-file-a1b2]",
		"A\r\n[file-tag: code-generated-file-a1b2]\r\nB",
		"x\x00[file-tag: code-generated-file-a1b2]\x00y",
		strings.Repeat("[file-tag: code-generated-file-1] ", 50),
		strings.Repeat("`", 40) + "[file-tag: code-generated-file-1]" + strings.Repeat("`", 40),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	completeTagRe := regexp.MustCompile(`\[file-tag: code-generated-file-[0-9a-fA-F-]+\]`)

	f.Fuzz(func(t *testing.T, raw string) {
		out := stripFileTags(raw)
		if len(out) > len(raw) {
			t.Fatalf("output grew: len(raw)=%d len(out)=%d raw=%q out=%q", len(raw), len(out), raw, out)
		}
		if utf8.ValidString(raw) && !utf8.ValidString(out) {
			t.Fatalf("valid UTF-8 became invalid: raw=%q out=%q", raw, out)
		}
		if !strings.Contains(raw, fileTagPrefix) && out != raw {
			t.Fatalf("input without file-tag prefix changed: raw=%q out=%q", raw, out)
		}
		cursor := 0
		for _, r := range markdownCodeRanges(raw) {
			code := raw[r[0]:r[1]]
			idx := strings.Index(out[cursor:], code)
			if idx < 0 {
				t.Fatalf("markdown code range lost: code=%q raw=%q out=%q", code, raw, out)
			}
			cursor += idx + len(code)
		}
		if !strings.ContainsAny(raw, "`~") && strings.Count(raw, "[file-tag:") <= 1 {
			if completeTagRe.MatchString(out) {
				t.Fatalf("complete file-tag remained outside code: raw=%q out=%q", raw, out)
			}
		}
	})
}
