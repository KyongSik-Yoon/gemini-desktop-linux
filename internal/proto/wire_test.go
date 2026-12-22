package proto

import (
	"bytes"
	"testing"
)

func TestStructRoundTrip(t *testing.T) {
	in := map[string]any{
		"command":   "ls -la",
		"exit_code": 0,
		"success":   true,
		"tags":      []any{"linux", "wayland"},
		"nested": map[string]any{
			"key": "val",
		},
	}
	encoded := EncodeStruct(in)
	decoded := DecodeStruct(encoded)

	if decoded["command"] != "ls -la" {
		t.Fatalf("command 불일치: %v", decoded["command"])
	}
	if decoded["exit_code"] != float64(0) {
		t.Fatalf("exit_code 불일치: %v", decoded["exit_code"])
	}
	if decoded["success"] != true {
		t.Fatalf("success 불일치: %v", decoded["success"])
	}
}

func TestExecuteRemoteToolsDecode(t *testing.T) {
	// ClientFunctionCallArgs.FunctionCall { 1: "run_command", 2: "call_123", 3: Struct{"command": "uname -a"} }
	fc := NewBuilder()
	fc.AppendString(1, "run_command")
	fc.AppendString(2, "call_123")
	fc.AppendMessage(3, EncodeStruct(map[string]any{"command": "uname -a"}))

	argsMsg := NewBuilder()
	argsMsg.AppendMessage(1, fc.Bytes())

	resp := NewBuilder()
	resp.AppendMessage(2, argsMsg.Bytes())
	resp.AppendString(5, "conv_999")

	ev, err := DecodeExecuteRemoteToolsResponse(resp.Bytes())
	if err != nil {
		t.Fatalf("디코딩 실패: %v", err)
	}
	if len(ev.FunctionCalls) != 1 {
		t.Fatalf("FunctionCalls 개수 불일치: %d", len(ev.FunctionCalls))
	}
	if ev.FunctionCalls[0].Name != "run_command" || ev.FunctionCalls[0].ID != "call_123" {
		t.Fatalf("FunctionCall 메타 불일치: %+v", ev.FunctionCalls[0])
	}
	if ev.FunctionCalls[0].Args["command"] != "uname -a" {
		t.Fatalf("FunctionCall 인자 불일치: %+v", ev.FunctionCalls[0].Args)
	}
}

func TestWakeUpPayloadDecode(t *testing.T) {
	dispatch := NewBuilder()
	dispatch.AppendString(1, "rk_abc123")
	dispatch.AppendString(2, "rt_token456")
	dispatch.AppendBool(3, true)

	wakeup := NewBuilder()
	wakeup.AppendMessage(1, dispatch.Bytes())
	wakeup.AppendString(4, "dev-uuid-1")

	ev, err := DecodeWakeUpPayload(2, "remote-tool-wakeup/1", wakeup.Bytes())
	if err != nil {
		t.Fatalf("WakeUp 디코딩 실패: %v", err)
	}
	if ev.SessionRoutingKey != "rk_abc123" || ev.RoutingToken != "rt_token456" || ev.TargetDeviceID != "dev-uuid-1" {
		t.Fatalf("WakeUp 필드 불일치: %+v", ev)
	}
}

func TestDecodeMultiWatchResponseBatch(t *testing.T) {
	part1 := NewBuilder()
	part1.AppendString(1, "remote-tool-wakeup")
	part2 := NewBuilder()
	part2.AppendString(1, "evt-1")

	objPath := NewBuilder()
	objPath.AppendMessage(1, part1.Bytes())
	objPath.AppendMessage(1, part2.Bytes())

	objChange := NewBuilder()
	objChange.AppendInt64(1, 42)
	objChange.AppendBytes(2, []byte("payload-bytes"))
	objChange.AppendMessage(6, objPath.Bytes())

	changeBatch := NewBuilder()
	changeBatch.AppendMessage(1, objChange.Bytes())

	watchResp := NewBuilder()
	watchResp.AppendMessage(2, changeBatch.Bytes())

	multiResp := NewBuilder()
	multiResp.AppendInt64Always(1, 2)
	multiResp.AppendMessage(2, watchResp.Bytes())

	batch := NewBuilder()
	batch.AppendMessage(1, multiResp.Bytes())

	changes, needsReconnect, err := DecodeMultiWatchResponseBatch(batch.Bytes())
	if err != nil || needsReconnect {
		t.Fatalf("DecodeMultiWatchResponseBatch 실패: %v (reconnect=%v)", err, needsReconnect)
	}
	if len(changes) != 1 {
		t.Fatalf("ObjectChange 개수 불일치: %d", len(changes))
	}
	if changes[0].StreamID != 2 || changes[0].ObjectPath != "remote-tool-wakeup/evt-1" || string(changes[0].Payload) != "payload-bytes" {
		t.Fatalf("ObjectChange 필드 불일치: %+v", changes[0])
	}
}

func TestDecodeMultiWatchResponseBatchWithActivity(t *testing.T) {
	// Case 1: Checkpoint (WatchResponse field 3)만 포함된 배치 -> hasWatchActivity=true, needsReconnect=false
	cpWatchResp := NewBuilder()
	cpWatchResp.AppendBytes(3, []byte{0x08, 0x01})
	cpMultiResp := NewBuilder()
	cpMultiResp.AppendInt64Always(1, 1)
	cpMultiResp.AppendMessage(2, cpWatchResp.Bytes())
	cpBatch := NewBuilder()
	cpBatch.AppendMessage(1, cpMultiResp.Bytes())

	changes, hasActivity, needsReconnect, err := DecodeMultiWatchResponseBatchWithActivity(cpBatch.Bytes())
	if err != nil {
		t.Fatalf("Checkpoint 디코딩 실패: %v", err)
	}
	if !hasActivity || needsReconnect || len(changes) != 0 {
		t.Fatalf("Checkpoint 판정 불일치: activity=%v, reconnect=%v, len=%d", hasActivity, needsReconnect, len(changes))
	}

	// Case 2: WatchError (WatchResponse field 4, stream=2)만 포함된 배치 -> hasWatchActivity=false, needsReconnect=true
	errStatus := NewBuilder()
	errStatus.AppendInt32Always(1, 13)
	errStatus.AppendString(2, "internal error")
	errWatchResp := NewBuilder()
	errWatchResp.AppendMessage(4, errStatus.Bytes())
	errMultiResp := NewBuilder()
	errMultiResp.AppendInt64Always(1, 2)
	errMultiResp.AppendMessage(2, errWatchResp.Bytes())
	errBatch := NewBuilder()
	errBatch.AppendMessage(1, errMultiResp.Bytes())

	changes, hasActivity, needsReconnect, err = DecodeMultiWatchResponseBatchWithActivity(errBatch.Bytes())
	if err != nil {
		t.Fatalf("WatchError 디코딩 실패: %v", err)
	}
	if hasActivity || !needsReconnect || len(changes) != 0 {
		t.Fatalf("WatchError 판정 불일치: activity=%v, reconnect=%v, len=%d", hasActivity, needsReconnect, len(changes))
	}
}

func TestParseFieldsOverflowProtection(t *testing.T) {
	// tag=0x0a (field 1, WireBytes), varint=0xffffffffffffffff (math.MaxUint64)
	malformed := []byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}
	if _, err := ParseFields(malformed); err == nil {
		t.Fatalf("오버플로 WireBytes 입력에서 에러가 반환되어야 함")
	}
}

func TestWakeUpRefreshDeviceStatusAndUIState(t *testing.T) {
	// ClientAction { 27: RefreshDeviceStatus { 1: "DEV-1", 3: true } }
	refresh := NewBuilder()
	refresh.AppendString(1, "DEV-1")
	refresh.AppendBool(3, true)
	action := NewBuilder()
	action.AppendMessage(27, refresh.Bytes())
	sig := NewBuilder()
	sig.AppendMessage(1, action.Bytes())

	ev, err := DecodeWakeUpPayload(1, "bard-client-sync", sig.Bytes())
	if err != nil {
		t.Fatalf("RefreshDeviceStatus 디코딩 실패: %v", err)
	}
	if !ev.RefreshDeviceStatus || ev.RefreshDeviceID != "DEV-1" || !ev.RefreshRemoteEnabled {
		t.Fatalf("RefreshDeviceStatus 필드 불일치: %+v", ev)
	}

	// FunctionResponseInput UIState(field 5) 인코딩 검증
	encoded := EncodeRemoteToolResultRequest(nil, []FunctionResponseInput{{
		Name:     "ui_control",
		ID:       "call-1",
		Response: map[string]any{"ok": true},
		UIState:  `{"focused":"editor"}`,
	}})
	top, err := ParseFields(encoded)
	if err != nil || len(top) == 0 {
		t.Fatalf("EncodeRemoteToolResultRequest 파싱 실패: %v", err)
	}
	resFields, _ := ParseFields(top[0].Bytes)
	frFields, _ := ParseFields(resFields[0].Bytes)
	var gotUIState string
	for _, f := range frFields {
		if f.Num == 5 && f.WireType == WireBytes {
			gotUIState = string(f.Bytes)
		}
	}
	if gotUIState != `{"focused":"editor"}` {
		t.Fatalf("UIState(field 5) 불일치: %q", gotUIState)
	}
}

func TestDecodeUsageInfoNaNProtected(t *testing.T) {
	// UsageInfo { 3: UsageBucket { 1: 1, 2: { 2: fixed32(NaN) } } }
	detail := NewBuilder()
	detail.AppendFixed32(2, 0x7fc00000) // quiet NaN
	bucket := NewBuilder()
	bucket.AppendInt32(1, 1)
	bucket.AppendMessage(2, detail.Bytes())
	root := NewBuilder()
	root.AppendMessage(3, bucket.Bytes())

	info, err := DecodeGetUsageInfoResponse(root.Bytes())
	if err != nil || len(info.Buckets) != 1 {
		t.Fatalf("DecodeGetUsageInfoResponse 실패: %v", err)
	}
	if info.Buckets[0].UsedRatio != 0 {
		t.Fatalf("NaN UsedRatio는 0으로 정규화되어야 함: %v", info.Buckets[0].UsedRatio)
	}
}

func TestAppendInt32NegativeSignExtension(t *testing.T) {
	b := NewBuilder()
	b.AppendInt32(1, -1)
	b.AppendInt32Always(2, -42)
	b.AppendInt32Always(3, 0)

	fields, err := ParseFields(b.Bytes())
	if err != nil {
		t.Fatalf("ParseFields 실패: %v", err)
	}
	if len(fields) != 3 {
		t.Fatalf("필드 3개 기대, 실제=%d", len(fields))
	}
	if fields[0].Varint != ^uint64(0) || int32(fields[0].Varint) != -1 {
		t.Fatalf("음수 int32(-1)는 64비트 부호 확장(0xffffffffffffffff)되어야 함: got=0x%x (%d)", fields[0].Varint, int32(fields[0].Varint))
	}
	neg42 := int64(-42)
	wantNeg42 := uint64(neg42)
	if fields[1].Varint != wantNeg42 || int32(fields[1].Varint) != -42 {
		t.Fatalf("음수 int32(-42) 부호 확장 불일치: got=0x%x want=0x%x", fields[1].Varint, wantNeg42)
	}
	if fields[2].Varint != 0 {
		t.Fatalf("0 값 불일치: %d", fields[2].Varint)
	}
}

func TestParseFieldsFieldNumRangeAndMaxCount(t *testing.T) {
	// 필드 번호 0 (tag=0x00, value=0x01)
	if _, err := ParseFields([]byte{0x00, 0x01}); err == nil {
		t.Fatalf("필드 번호 0에서 에러가 반환되어야 함")
	}

	// 필드 번호 상한(536870911) 초과: 536870912
	over := NewBuilder()
	over.AppendVarint((uint64(maxProtoFieldNum+1) << 3) | WireVarint)
	over.AppendVarint(1)
	if _, err := ParseFields(over.Bytes()); err == nil {
		t.Fatalf("필드 번호 범위 초과에서 에러가 반환되어야 함")
	}

	// 단일 메시지 최대 필드 수 상한 초과
	many := make([]byte, 0, (maxFieldsPerMsg+1)*2)
	for i := 0; i <= maxFieldsPerMsg; i++ {
		many = append(many, 0x08, 0x01) // field 1, varint 1
	}
	if _, err := ParseFields(many); err == nil {
		t.Fatalf("최대 필드 수(%d) 초과 시 에러가 반환되어야 함", maxFieldsPerMsg)
	}
}

func TestDecodeStructAndValueDepthLimit(t *testing.T) {
	// 깊이 80단계 중첩 Struct 생성
	cur := EncodeStruct(map[string]any{"leaf": "ok"})
	for i := 0; i < 80; i++ {
		val := NewBuilder()
		val.AppendMessage(5, cur) // Value.struct_value
		entry := NewBuilder()
		entry.AppendStringAlways(1, "next")
		entry.AppendMessage(2, val.Bytes())
		st := NewBuilder()
		st.AppendMessage(1, entry.Bytes())
		cur = st.Bytes()
	}

	decoded := DecodeStruct(cur)
	depth := 0
	node := decoded
	for {
		next, ok := node["next"].(map[string]any)
		if !ok || len(next) == 0 {
			break
		}
		depth++
		node = next
	}
	if depth > maxStructDepth {
		t.Fatalf("재귀 깊이 제한(%d)을 초과함: depth=%d", maxStructDepth, depth)
	}
	if _, hasLeaf := node["leaf"]; hasLeaf {
		t.Fatalf("깊이 제한을 초과한 리프가 디코딩되면 안 됨")
	}

	// 깊이 80단계 중첩 ListValue 생성
	curListVal := EncodeValue("leaf")
	for i := 0; i < 80; i++ {
		list := NewBuilder()
		list.AppendMessage(1, curListVal)
		val := NewBuilder()
		val.AppendMessage(6, list.Bytes())
		curListVal = val.Bytes()
	}

	gotVal := DecodeValue(curListVal)
	listDepth := 0
	curAny := gotVal
	for {
		items, ok := curAny.([]any)
		if !ok || len(items) == 0 {
			break
		}
		listDepth++
		curAny = items[0]
	}
	if listDepth > maxStructDepth {
		t.Fatalf("ListValue 재귀 깊이 제한(%d)을 초과함: depth=%d", maxStructDepth, listDepth)
	}
}

// 서버는 모르는 칸을 버리고 성공으로 답한다. 칸 번호가 틀려도 오류가 나지 않고
// 기기만 목록에 남으므로, 요청 모양을 바이트로 고정해 둔다.
func TestEncodeUnregisterDeviceRequest(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	want := append([]byte{
		0x0a, 0x02, 0x20, 0x15, // 1: request_metadata
		0x10, 0x09, // 2: target_surface = GEMINI_MACOS (9)
		0x1a, 0x26, 0x12, 0x24, // 3: device_id { 2: 기기 UUID (36바이트) }
	}, id...)

	got := EncodeUnregisterDeviceRequest([]byte{0x20, 0x15}, id)
	if !bytes.Equal(got, want) {
		t.Fatalf("UnregisterDevice 요청 불일치:\n got %x\nwant %x", got, want)
	}
}
