package proto

import "strings"

// =========================================================================
// Gemini.app 1.153.4.1690 실측 Protobuf 코덱
//   - BatchPinConversations (ROBINBatchPinConversationsRequest)
//   - ListImports / DeleteImport (ClientListImports*, ClientDeleteImport*)
//   - MessageTree BlockNode #66 (CollapsedBrowserBlock) / #67 (ResponseSegmentBreak)
// =========================================================================

// ImportEntry는 외부 AI 대화 가져오기 이력 단일 항목(ImportMetadata)이다.
type ImportEntry struct {
	ID                  string   `json:"id"`
	ImportTimestampUnix int64    `json:"import_timestamp_unix,omitempty"`
	ConversationIDs     []string `json:"conversation_ids,omitempty"`
	ConversationCount   int      `json:"conversation_count"`
	Status              int32    `json:"status,omitempty"`
	StatusLabel         string   `json:"status_label,omitempty"`
}

// ImportStatusLabel은 ImportMetadata.status 열거형 코드를 표시 문자열로 변환한다.
func ImportStatusLabel(status int32) string {
	switch status {
	case 1:
		return "in_progress"
	case 2:
		return "completed"
	case 3:
		return "failed"
	case 4:
		return "deleted"
	default:
		return "unspecified"
	}
}

// EncodeBatchPinConversationsRequest는 ROBINBatchPinConversationsRequest를 인코딩한다.
//
//	1: repeated string conversation_ids
//	2: bool pinned
//	3: RequestMetadata metadata
func EncodeBatchPinConversationsRequest(metadata []byte, conversationIDs []string, pinned bool) []byte {
	b := NewBuilder()
	for _, cid := range conversationIDs {
		cid = strings.TrimSpace(cid)
		if cid != "" {
			b.AppendString(1, cid)
		}
	}
	b.AppendBool(2, pinned)
	if len(metadata) > 0 {
		b.AppendMessage(3, metadata)
	}
	return b.Bytes()
}

// EncodeListImportsRequest는 ClientListImportsRequest를 인코딩한다.
//
//	1: RequestMetadata metadata
func EncodeListImportsRequest(metadata []byte) []byte {
	b := NewBuilder()
	if len(metadata) > 0 {
		b.AppendMessage(1, metadata)
	}
	return b.Bytes()
}

// DecodeListImportsResponse는 ClientListImportsResponse에서 ImportEntry 목록을 디코딩한다.
//
//	1: repeated ImportMetadata entries
//	2: ResponseMetadata response_metadata
func DecodeListImportsResponse(data []byte) ([]ImportEntry, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	out := make([]ImportEntry, 0)
	for _, f := range fields {
		if f.Num != 1 || f.WireType != WireBytes {
			continue
		}
		entry, derr := decodeImportMetadata(f.Bytes)
		if derr == nil && entry.ID != "" {
			out = append(out, entry)
		}
	}
	return out, nil
}

// decodeImportMetadata는 assistant.lamda.conversation.ImportMetadata를 디코딩한다.
//
//	1: string id
//	2: google.protobuf.Timestamp import_timestamp
//	3: repeated ConversationMetadata conversation_metadata (1: string id)
//	4: enum status
func decodeImportMetadata(data []byte) (ImportEntry, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return ImportEntry{}, err
	}
	var e ImportEntry
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				e.ID = strings.TrimSpace(string(f.Bytes))
			}
		case 2:
			if f.WireType == WireBytes {
				e.ImportTimestampUnix = decodeTimestampSeconds(f.Bytes)
			} else if f.WireType == WireVarint {
				// 마이크로초/초 폴백 허용
				v := int64(f.Varint)
				if v > 1_000_000_000_000 {
					v /= 1_000_000
				}
				e.ImportTimestampUnix = v
			}
		case 3:
			if f.WireType == WireBytes {
				cmf, _ := ParseFields(f.Bytes)
				for _, cm := range cmf {
					if cm.Num == 1 && cm.WireType == WireBytes {
						cid := strings.TrimSpace(string(cm.Bytes))
						if cid != "" {
							e.ConversationIDs = append(e.ConversationIDs, cid)
						}
					}
				}
			}
		case 4:
			if f.WireType == WireVarint {
				e.Status = int32(f.Varint)
			}
		}
	}
	e.ConversationCount = len(e.ConversationIDs)
	e.StatusLabel = ImportStatusLabel(e.Status)
	return e, nil
}

// EncodeDeleteImportRequest는 ClientDeleteImportRequest를 인코딩한다.
//
//	1: string import_id
//	2: RequestMetadata metadata
func EncodeDeleteImportRequest(metadata []byte, importID string) []byte {
	b := NewBuilder()
	b.AppendString(1, strings.TrimSpace(importID))
	if len(metadata) > 0 {
		b.AppendMessage(2, metadata)
	}
	return b.Bytes()
}

// decodeMessageTreeExtras는 ModelResponse.MessageTree(f5) 내 BlockNode(f1)에서
// Gemini 1.153 신규 블록(#66 collapsed_browser_block, #67 response_segment_break)을 추출한다.
func decodeMessageTreeExtras(data []byte) ([]ResponseSegmentBreak, []CollapsedBrowserBlock) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, nil
	}
	var segBreaks []ResponseSegmentBreak
	var browsers []CollapsedBrowserBlock
	for _, f := range fields {
		if f.Num != 1 || f.WireType != WireBytes {
			continue
		}
		nfs, nerr := ParseFields(f.Bytes)
		if nerr != nil {
			continue
		}
		for _, nf := range nfs {
			if nf.WireType != WireBytes {
				continue
			}
			switch nf.Num {
			case 66: // collapsed_browser_block
				if cb, ok := decodeCollapsedBrowserBlock(nf.Bytes); ok {
					browsers = append(browsers, cb)
				}
			case 67: // response_segment_break
				if sb, ok := decodeResponseSegmentBreak(nf.Bytes); ok {
					segBreaks = append(segBreaks, sb)
				}
			}
		}
	}
	return segBreaks, browsers
}

func decodeCollapsedBrowserBlock(data []byte) (CollapsedBrowserBlock, bool) {
	fields, err := ParseFields(data)
	if err != nil {
		return CollapsedBrowserBlock{}, false
	}
	var cb CollapsedBrowserBlock
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireVarint {
				cb.State = int32(f.Varint)
			}
		case 2:
			if f.WireType == WireBytes {
				cb.ConversationID = strings.TrimSpace(string(f.Bytes))
			}
		case 3:
			if f.WireType == WireBytes {
				cb.RequestID = strings.TrimSpace(string(f.Bytes))
			}
		}
	}
	if cb.State == 0 && cb.ConversationID == "" && cb.RequestID == "" {
		return CollapsedBrowserBlock{}, false
	}
	return cb, true
}

func decodeResponseSegmentBreak(data []byte) (ResponseSegmentBreak, bool) {
	fields, err := ParseFields(data)
	if err != nil {
		return ResponseSegmentBreak{}, false
	}
	var sb ResponseSegmentBreak
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				sb.PreviousSegmentID = strings.TrimSpace(string(f.Bytes))
			}
		case 2:
			if f.WireType == WireVarint {
				sb.PreviousCreatedTimestampMicros = int64(f.Varint)
			}
		case 3:
			if f.WireType == WireBytes {
				sb.NextSegmentID = strings.TrimSpace(string(f.Bytes))
			}
		case 4:
			if f.WireType == WireVarint {
				sb.NextCreatedTimestampMicros = int64(f.Varint)
			}
		}
	}
	if sb.PreviousSegmentID == "" && sb.NextSegmentID == "" && sb.PreviousCreatedTimestampMicros == 0 && sb.NextCreatedTimestampMicros == 0 {
		return ResponseSegmentBreak{}, false
	}
	return sb, true
}
