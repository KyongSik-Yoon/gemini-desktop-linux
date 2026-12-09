package proto

import "testing"

func TestEncodeBatchPinConversationsRequest(t *testing.T) {
	meta := EncodeChatRequestMetadata("ko-KR", "Asia/Seoul", "dev-1")
	raw := EncodeBatchPinConversationsRequest(meta, []string{"c_1", " c_2 ", ""}, true)

	fields, err := ParseFields(raw)
	if err != nil {
		t.Fatalf("ParseFields 실패: %v", err)
	}
	var ids []string
	var pinned bool
	var hasMeta bool
	for _, f := range fields {
		switch f.Num {
		case 1:
			ids = append(ids, string(f.Bytes))
		case 2:
			pinned = f.Varint != 0
		case 3:
			hasMeta = len(f.Bytes) > 0
		}
	}
	if len(ids) != 2 || ids[0] != "c_1" || ids[1] != "c_2" {
		t.Fatalf("conversation_ids 불일치: %v", ids)
	}
	if !pinned || !hasMeta {
		t.Fatalf("pinned=%v hasMeta=%v", pinned, hasMeta)
	}
}

func TestListAndDeleteImportsCodec(t *testing.T) {
	meta := EncodeChatRequestMetadata("ko-KR", "Asia/Seoul", "dev-1")
	listReq := EncodeListImportsRequest(meta)
	lfields, err := ParseFields(listReq)
	if err != nil || len(lfields) != 1 || lfields[0].Num != 1 {
		t.Fatalf("ListImportsRequest 인코딩 오류: err=%v fields=%v", err, lfields)
	}

	delReq := EncodeDeleteImportRequest(meta, "imp_12345")
	dfields, err := ParseFields(delReq)
	if err != nil {
		t.Fatalf("DeleteImportRequest 파싱 실패: %v", err)
	}
	var gotID string
	var gotMeta bool
	for _, f := range dfields {
		if f.Num == 1 {
			gotID = string(f.Bytes)
		} else if f.Num == 2 {
			gotMeta = len(f.Bytes) > 0
		}
	}
	if gotID != "imp_12345" || !gotMeta {
		t.Fatalf("DeleteImportRequest 필드 불일치: id=%q hasMeta=%v", gotID, gotMeta)
	}

	// ClientListImportsResponse 골든 디코딩 테스트
	ts := NewBuilder()
	ts.AppendInt64(1, 1733500000)
	cm1 := NewBuilder()
	cm1.AppendString(1, "c_imp_1")
	cm2 := NewBuilder()
	cm2.AppendString(1, "c_imp_2")
	entry := NewBuilder()
	entry.AppendString(1, "imp_001")
	entry.AppendMessage(2, ts.Bytes())
	entry.AppendMessage(3, cm1.Bytes())
	entry.AppendMessage(3, cm2.Bytes())
	entry.AppendInt32(4, 2) // completed

	resp := NewBuilder()
	resp.AppendMessage(1, entry.Bytes())

	entries, err := DecodeListImportsResponse(resp.Bytes())
	if err != nil {
		t.Fatalf("DecodeListImportsResponse 실패: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries 길이 불일치: %d", len(entries))
	}
	e := entries[0]
	if e.ID != "imp_001" || e.ImportTimestampUnix != 1733500000 || e.ConversationCount != 2 || e.Status != 2 || e.StatusLabel != "completed" {
		t.Fatalf("ImportEntry 디코딩 불일치: %+v", e)
	}
}

func TestDecodeV153ModelAndResponseFields(t *testing.T) {
	// BlockNode #66 (CollapsedBrowserBlock) + #67 (ResponseSegmentBreak)
	cb := NewBuilder()
	cb.AppendInt32(1, 2)
	cb.AppendString(2, "c_browser")
	cb.AppendString(3, "r_browser")

	sb := NewBuilder()
	sb.AppendString(1, "seg_prev")
	sb.AppendInt64(2, 1733500000000000)
	sb.AppendString(3, "seg_next")
	sb.AppendInt64(4, 1733500010000000)

	node1 := NewBuilder()
	node1.AppendMessage(66, cb.Bytes())
	node2 := NewBuilder()
	node2.AppendMessage(67, sb.Bytes())

	tree := NewBuilder()
	tree.AppendMessage(1, node1.Bytes())
	tree.AppendMessage(1, node2.Bytes())

	dt := NewBuilder()
	dt.AppendString(1, "메모리에 저장했습니다.")

	mr := NewBuilder()
	mr.AppendString(1, "rc_v153")
	mr.AppendMessage(2, dt.Bytes())
	mr.AppendMessage(5, tree.Bytes())
	mr.AppendInt32(19, CompletenessComplete)
	mr.AppendBool(29, true) // is_memory_saved

	// ClientGenerateResponse (f52 = model_display_name)
	cgr := NewBuilder()
	cgr.AppendMessage(1, mr.Bytes())
	cgr.AppendString(30, "Gemini 3")
	cgr.AppendString(52, "Gemini 3 Pro")

	chunk := decodeClientGenerateResponse(cgr.Bytes())
	if chunk.ModelDisplayName != "Gemini 3 Pro" {
		t.Fatalf("ModelDisplayName 불일치: %q", chunk.ModelDisplayName)
	}
	if !chunk.MemorySaved {
		t.Fatalf("MemorySaved가 true여야 함")
	}
	if len(chunk.CollapsedBrowsers) != 1 || chunk.CollapsedBrowsers[0].ConversationID != "c_browser" {
		t.Fatalf("CollapsedBrowsers 불일치: %+v", chunk.CollapsedBrowsers)
	}
	if len(chunk.SegmentBreaks) != 1 || chunk.SegmentBreaks[0].NextSegmentID != "seg_next" {
		t.Fatalf("SegmentBreaks 불일치: %+v", chunk.SegmentBreaks)
	}

	// SavedGenerateResponse (f30 = model_display_name)
	sgr := NewBuilder()
	sgr.AppendMessage(1, mr.Bytes())
	sgr.AppendString(17, "Gemini 3")
	sgr.AppendString(30, "Gemini 3 Pro")

	turnWire := NewBuilder()
	turnWire.AppendMessage(4, sgr.Bytes())

	turn, err := decodeConversationTurn(turnWire.Bytes())
	if err != nil {
		t.Fatalf("decodeConversationTurn 실패: %v", err)
	}
	if turn.ModelDisplayName != "Gemini 3 Pro" || !turn.MemorySaved || len(turn.SegmentBreaks) != 1 || len(turn.CollapsedBrowsers) != 1 {
		t.Fatalf("ConversationTurn v153 필드 불일치: %+v", turn)
	}
}
