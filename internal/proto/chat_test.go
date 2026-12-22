package proto

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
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

	_, _, acts, _ := decodeStatusUpdateResponseDetail(status.Bytes())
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

	_, _, acts, _ := decodeStatusUpdateResponseDetail(status.Bytes())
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

func TestDecodeProcessQueryResponseFrameAskQuestion(t *testing.T) {
	buildFrame := func(text string) []byte {
		nestedInner := NewBuilder()
		nestedInner.AppendString(1, "ask_question")
		nestedInner.AppendString(2, "ask_question")
		nestedF8 := NewBuilder()
		nestedF8.AppendMessage(1, nestedInner.Bytes())

		tc := NewBuilder()
		tc.AppendString(1, "Clarify requirements")
		tc.AppendString(5, "ask_question")
		tc.AppendMessage(8, nestedF8.Bytes())
		tc.AppendString(10, "call_q1")

		state := NewBuilder()
		state.AppendInt32(1, 2)

		remy := NewBuilder()
		remy.AppendMessage(1, tc.Bytes())
		remy.AppendMessage(5, state.Bytes())

		status := NewBuilder()
		status.AppendMessage(13, remy.Bytes())

		dt := NewBuilder()
		dt.AppendString(1, text)

		mr := NewBuilder()
		mr.AppendString(1, "rc_q1")
		mr.AppendMessage(2, dt.Bytes())

		cgr := NewBuilder()
		cgr.AppendMessage(1, mr.Bytes())
		cgr.AppendMessage(8, status.Bytes())

		stream := NewBuilder()
		stream.AppendMessage(1, cgr.Bytes())

		frame := NewBuilder()
		frame.AppendMessage(extClientGenerateRespStream, stream.Bytes())
		return frame.Bytes()
	}

	multiText := "1. Which language should we use?\n- Go\n- Rust\n- Python\n\n2. Which features would you like?\n- JSON output — machine readable\n- Colored output - terminal friendly"
	chunks, err := DecodeProcessQueryResponseFrame(buildFrame(multiText))
	if err != nil || len(chunks) != 1 {
		t.Fatalf("multi decode failed: chunks=%d err=%v", len(chunks), err)
	}
	ch := chunks[0]
	if !ch.AwaitingInput {
		t.Fatalf("expected AwaitingInput=true: %+v", ch)
	}
	if ch.AskQuestion == nil || ch.AskQuestion.CallID != "call_q1" || ch.AskQuestion.Title != "Clarify requirements" {
		t.Fatalf("unexpected AskQuestion header: %+v", ch.AskQuestion)
	}
	if len(ch.AskQuestion.Questions) != 2 {
		t.Fatalf("expected 2 questions: %+v", ch.AskQuestion.Questions)
	}
	q1 := ch.AskQuestion.Questions[0]
	if q1.MultiSelect || !q1.AllowCustomText || len(q1.Options) != 3 || q1.Options[0].Label != "Go" || q1.Options[0].Value != "Go" {
		t.Fatalf("unexpected q1: %+v", q1)
	}
	q2 := ch.AskQuestion.Questions[1]
	if !q2.MultiSelect || !q2.AllowCustomText || len(q2.Options) != 2 {
		t.Fatalf("unexpected q2: %+v", q2)
	}
	if q2.Options[0].Label != "JSON output" || q2.Options[0].Description != "machine readable" || q2.Options[0].Value != "JSON output" {
		t.Fatalf("unexpected q2 option 0: %+v", q2.Options[0])
	}
	if q2.Options[1].Label != "Colored output" || q2.Options[1].Description != "terminal friendly" || q2.Options[1].Value != "Colored output" {
		t.Fatalf("unexpected q2 option 1: %+v", q2.Options[1])
	}

	singleText := "Which color do you prefer?\n1. Red\n2. Green\n3. Blue"
	singleChunks, err := DecodeProcessQueryResponseFrame(buildFrame(singleText))
	if err != nil || len(singleChunks) != 1 {
		t.Fatalf("single decode failed: chunks=%d err=%v", len(singleChunks), err)
	}
	sch := singleChunks[0]
	if !sch.AwaitingInput || sch.AskQuestion == nil || len(sch.AskQuestion.Questions) != 1 {
		t.Fatalf("unexpected single AskQuestion: %+v", sch)
	}
	sq := sch.AskQuestion.Questions[0]
	if sq.Prompt != "Which color do you prefer?" || sq.MultiSelect || !sq.AllowCustomText || len(sq.Options) != 3 || sq.Options[2].Label != "Blue" {
		t.Fatalf("unexpected single question item: %+v", sq)
	}
}

func TestExtractAskQuestionEdgeCases(t *testing.T) {
	askAct := []RemoteToolActivity{{ID: "id_1", Name: "ask_question", Explanation: "Pick options"}}
	otherAct := []RemoteToolActivity{{ID: "id_2", Name: "search", ToolName: "web_search"}}

	if got := ExtractAskQuestion(otherAct, true, "Pick one:\n- A\n- B"); got != nil {
		t.Fatalf("expected nil for non-ask_question tool: %+v", got)
	}
	if got := ExtractAskQuestion(askAct, true, "Pick one:\n- Only one"); got != nil {
		t.Fatalf("expected nil when fewer than 2 options: %+v", got)
	}
	if got := ExtractAskQuestion(askAct, true, "   "); got != nil {
		t.Fatalf("expected nil for blank text: %+v", got)
	}

	got := ExtractAskQuestion(askAct, true, "Pick all that apply (복수 선택):\n- Fast — low latency\n- Safe - strict checks")
	if got == nil || len(got.Questions) != 1 {
		t.Fatalf("expected 1 question: %+v", got)
	}
	q := got.Questions[0]
	if !q.MultiSelect || !q.AllowCustomText {
		t.Fatalf("expected multi-select and allow custom text: %+v", q)
	}
	if q.Options[0].Label != "Fast" || q.Options[0].Description != "low latency" || q.Options[0].Value != "Fast" {
		t.Fatalf("unexpected option 0: %+v", q.Options[0])
	}
	if q.Options[1].Label != "Safe" || q.Options[1].Description != "strict checks" || q.Options[1].Value != "Safe" {
		t.Fatalf("unexpected option 1: %+v", q.Options[1])
	}
}

func buildLiveRemyAskQuestionStatus(message string, stateValue int32) []byte {
	nestedInner := NewBuilder()
	nestedInner.AppendString(1, "ask_question")
	nestedInner.AppendString(2, "ask_question")
	nestedF8 := NewBuilder()
	nestedF8.AppendMessage(1, nestedInner.Bytes())

	tc := NewBuilder()
	tc.AppendString(1, "Clarify requirements")
	tc.AppendInt32(4, 1)
	tc.AppendString(5, "ask_question")
	tc.AppendMessage(8, nestedF8.Bytes())
	tc.AppendString(9, "hash_ask_live")
	tc.AppendString(10, "call_ask_live")

	state := NewBuilder()
	state.AppendInt32(1, stateValue)

	remy := NewBuilder()
	remy.AppendMessage(1, tc.Bytes())
	remy.AppendMessage(5, state.Bytes())

	status := NewBuilder()
	status.AppendString(1, message)
	status.AppendMessage(13, remy.Bytes())
	return status.Bytes()
}

func TestDecodeLiveAskQuestionProcessQueryWireShapeAndMarkdown(t *testing.T) {
	markdown := "**1. Which language should we use?**\n" +
		"- **Go** — fast and simple\n" +
		"- **Rust** - memory safe\n" +
		"- Python: rapid prototyping\n\n" +
		"### 2. Which features should we include? (select one or more)\n" +
		"* **JSON output**: machine readable\n" +
		"• YAML output — human friendly\n" +
		"a) Pretty colors: terminal friendly\n" +
		"B. No colors — plain"

	dt := NewBuilder()
	dt.AppendString(1, markdown)
	mr := NewBuilder()
	mr.AppendString(1, "rc_live_1")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendInt32(19, CompletenessComplete)

	ids := NewBuilder()
	ids.AppendString(1, "c_live_1")
	ids.AppendString(2, "r_live_1")

	status := buildLiveRemyAskQuestionStatus("", 2)

	cgr := NewBuilder()
	cgr.AppendMessage(1, mr.Bytes())
	cgr.AppendMessage(2, ids.Bytes())
	cgr.AppendMessage(8, status)
	cgr.AppendBool(9, true)

	stream := NewBuilder()
	stream.AppendMessage(1, cgr.Bytes())

	frame := NewBuilder()
	frame.AppendMessage(extClientGenerateRespStream, stream.Bytes())

	chunks, err := DecodeProcessQueryResponseFrame(frame.Bytes())
	if err != nil || len(chunks) != 1 {
		t.Fatalf("live process query decode failed: chunks=%d err=%v", len(chunks), err)
	}
	ch := chunks[0]
	if ch.ConversationID != "c_live_1" || ch.RequestID != "r_live_1" || ch.ResponseID != "rc_live_1" {
		t.Fatalf("live identifiers mismatch: %+v", ch)
	}
	if !ch.AwaitingInput || len(ch.ToolActivities) != 1 {
		t.Fatalf("live awaiting/tool mismatch: %+v", ch)
	}
	act := ch.ToolActivities[0]
	if act.ID != "call_ask_live" || act.Name != "ask_question" || act.Namespace != "ask_question" ||
		act.ToolName != "ask_question" || act.Explanation != "Clarify requirements" {
		t.Fatalf("live tool activity mismatch: %+v", act)
	}
	aq := ch.AskQuestion
	if aq == nil || aq.CallID != "call_ask_live" || aq.Title != "Clarify requirements" || len(aq.Questions) != 2 {
		t.Fatalf("live ask question header mismatch: %+v", aq)
	}
	q1 := aq.Questions[0]
	if q1.Prompt != "Which language should we use?" || q1.MultiSelect || len(q1.Options) != 3 {
		t.Fatalf("live q1 mismatch: %+v", q1)
	}
	if q1.Options[0].Label != "Go" || q1.Options[0].Description != "fast and simple" ||
		q1.Options[1].Label != "Rust" || q1.Options[1].Description != "memory safe" ||
		q1.Options[2].Label != "Python" || q1.Options[2].Description != "rapid prototyping" {
		t.Fatalf("live q1 options mismatch: %+v", q1.Options)
	}
	q2 := aq.Questions[1]
	if q2.Prompt != "Which features should we include? (select one or more)" || !q2.MultiSelect || len(q2.Options) != 4 {
		t.Fatalf("live q2 mismatch: %+v", q2)
	}
	if q2.Options[0].Label != "JSON output" || q2.Options[0].Description != "machine readable" ||
		q2.Options[1].Label != "YAML output" || q2.Options[1].Description != "human friendly" ||
		q2.Options[2].Label != "Pretty colors" || q2.Options[2].Description != "terminal friendly" ||
		q2.Options[3].Label != "No colors" || q2.Options[3].Description != "plain" {
		t.Fatalf("live q2 options mismatch: %+v", q2.Options)
	}
}

func TestDecodeLiveAskQuestionListConversationTurnsShape(t *testing.T) {
	emptyDt := NewBuilder()
	emptyDt.AppendString(1, "")
	mr := NewBuilder()
	mr.AppendString(1, "rc_live_1")
	mr.AppendMessage(2, emptyDt.Bytes())
	mr.AppendString(4, "")
	mr.AppendString(7, "")

	savedReqQuery := NewBuilder()
	savedReqQuery.AppendString(1, "Build a CLI")
	savedReq := NewBuilder()
	savedReq.AppendMessage(1, savedReqQuery.Bytes())

	status := buildLiveRemyAskQuestionStatus("", 2)

	savedResp := NewBuilder()
	savedResp.AppendMessage(1, mr.Bytes())
	savedResp.AppendString(4, "rc_live_1")
	savedResp.AppendMessage(5, status)

	ids := NewBuilder()
	ids.AppendString(1, "c_live_1")
	ids.AppendString(2, "r_live_1")

	turn := NewBuilder()
	turn.AppendMessage(1, ids.Bytes())
	turn.AppendMessage(3, savedReq.Bytes())
	turn.AppendMessage(4, savedResp.Bytes())

	resp := NewBuilder()
	resp.AppendMessage(1, turn.Bytes())

	decoded, err := DecodeListConversationTurnsResponse(resp.Bytes())
	if err != nil || len(decoded.Turns) != 1 {
		t.Fatalf("live turns decode failed: turns=%d err=%v", len(decoded.Turns), err)
	}
	got := decoded.Turns[0]
	if got.ConversationID != "c_live_1" || got.RequestID != "r_live_1" || got.ResponseID != "rc_live_1" {
		t.Fatalf("live turn identifiers mismatch: %+v", got)
	}
	if got.UserText != "Build a CLI" || got.ModelText != "" || got.AskQuestion != nil {
		t.Fatalf("live turn content mismatch: %+v", got)
	}
	if !got.AwaitingInput || len(got.ToolActivities) != 1 {
		t.Fatalf("live turn awaiting/tool mismatch: %+v", got)
	}
	act := got.ToolActivities[0]
	if act.ID != "call_ask_live" || act.Name != "ask_question" || act.Namespace != "ask_question" || act.ToolName != "ask_question" {
		t.Fatalf("live turn tool activity mismatch: %+v", act)
	}
}

func TestExtractAskQuestionMarkdownHeadingsOptionsAndCues(t *testing.T) {
	activities := []RemoteToolActivity{{ID: "call_fmt", Name: "ask_question", Explanation: "Pick answers"}}
	text := "1. **Which OS should we target?**\n" +
		"- **Linux** — desktop\n" +
		"* **macOS**: laptop\n" +
		"• Windows: gaming\n\n" +
		"### Pick one or more targets\n" +
		"a) Desktop\n" +
		"B. Server\n\n" +
		"**Note. Done?**\n" +
		"- Use Python. Note: keep it short\n" +
		"- Plain option"

	got := ExtractAskQuestion(activities, true, text)
	if got == nil || len(got.Questions) != 1 {
		t.Fatalf("unexpected parsed questions: %+v", got)
	}
	q := got.Questions[0]
	if q.Prompt != "Which OS should we target?" || q.MultiSelect || len(q.Options) != 3 {
		t.Fatalf("unexpected markdown question: %+v", q)
	}
	if q.Options[0].Label != "Linux" || q.Options[0].Description != "desktop" ||
		q.Options[1].Label != "macOS" || q.Options[1].Description != "laptop" ||
		q.Options[2].Label != "Windows" || q.Options[2].Description != "gaming" {
		t.Fatalf("unexpected markdown options: %+v", q.Options)
	}

	multi := ExtractAskQuestion(activities, true, "### Choose all that apply\n- Option A\n- Option B")
	if multi == nil || len(multi.Questions) != 1 || !multi.Questions[0].MultiSelect {
		t.Fatalf("expected all-that-apply multi-select: %+v", multi)
	}

	punct := parseAskQuestionOption("Use Python. Note: keep it short")
	if punct.Label != "Use Python. Note: keep it short" || punct.Description != "" {
		t.Fatalf("sentence punctuation should block colon split: %+v", punct)
	}
	boldDash := parseAskQuestionOption("**Python** — fast")
	if boldDash.Label != "Python" || boldDash.Description != "fast" || boldDash.Value != "Python" {
		t.Fatalf("bold dash option mismatch: %+v", boldDash)
	}
	boldColon := parseAskQuestionOption("**Python**: fast")
	if boldColon.Label != "Python" || boldColon.Description != "fast" || boldColon.Value != "Python" {
		t.Fatalf("bold colon option mismatch: %+v", boldColon)
	}
	plainColon := parseAskQuestionOption("Python: fast")
	if plainColon.Label != "Python" || plainColon.Description != "fast" || plainColon.Value != "Python" {
		t.Fatalf("plain colon option mismatch: %+v", plainColon)
	}
}
