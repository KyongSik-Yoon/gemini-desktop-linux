package proto

import (
	"math"
	"strings"
)

// =========================================================================
// Gemini.app 1.150.3.1601 실측 Protobuf 코덱
//   - BranchConversation (ROBINClientBranchConversationRequest/Response)
//   - ListSkills / SetSkillEnabled (ROBINClientSkill)
//   - CheckGeminiQuota (ROBINQuotaCheckGeminiQuotaRequest/Response)
// =========================================================================

// EncodeBranchConversationRequest는 ROBINClientBranchConversationRequest를 인코딩한다.
//
//	1: string conversation_id
//	2: string request_id
//	3: string response_id
//	1000: ROBINRequestMetadata metadata
func EncodeBranchConversationRequest(metadata []byte, conversationID, requestID, responseID string) []byte {
	b := NewBuilder()
	b.AppendString(1, strings.TrimSpace(conversationID))
	b.AppendString(2, strings.TrimSpace(requestID))
	b.AppendString(3, strings.TrimSpace(responseID))
	if len(metadata) > 0 {
		b.AppendMessage(1000, metadata)
	}
	return b.Bytes()
}

// DecodeBranchConversationResponse는 ROBINClientBranchConversationResponse에서 분기된 대화 요약을 디코딩한다.
//
//	1: ROBINConversation conversation
//	1000: ROBINResponseMetadata response_metadata
func DecodeBranchConversationResponse(data []byte) (*ConversationSummary, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if f.Num == 1 && f.WireType == WireBytes {
			conv, derr := decodeConversation(f.Bytes)
			if derr != nil {
				return nil, derr
			}
			return &conv, nil
		}
	}
	return &ConversationSummary{}, nil
}

// RemoteSkill은 서버(ListSkills/SetSkillEnabled)의 ROBINClientSkill 요약이다.
type RemoteSkill struct {
	SkillID         string `json:"skill_id"`
	DisplayName     string `json:"display_name"`
	Description     string `json:"description,omitempty"`
	Instructions    string `json:"instructions,omitempty"`
	Enabled         bool   `json:"enabled"`
	BlobID          string `json:"blob_id,omitempty"`
	SkillFileMD     string `json:"skill_file_md,omitempty"`
	FileDownloadURL string `json:"file_download_url,omitempty"`
	UpdatedAtUnix   int64  `json:"updated_at_unix,omitempty"`
	IsDraft         bool   `json:"is_draft,omitempty"`
	IsShared        bool   `json:"is_shared,omitempty"`
	VersionID       string `json:"version_id,omitempty"`
	AccessStatus    int32  `json:"access_status,omitempty"`
	Origin          int32  `json:"origin,omitempty"`
}

// ListSkillsResult는 ListSkills 응답 결과다.
type ListSkillsResult struct {
	Skills        []RemoteSkill `json:"skills"`
	NextPageToken string        `json:"next_page_token,omitempty"`
}

// EncodeListSkillsRequest는 ROBINClientListSkillsRequest를 인코딩한다.
//
//	1: ROBINRequestMetadata request_metadata
//	2: bool include_content
//	3: int32 page_size
//	4: string page_token
func EncodeListSkillsRequest(metadata []byte, includeContent bool, pageSize int32, pageToken string) []byte {
	b := NewBuilder()
	if len(metadata) > 0 {
		b.AppendMessage(1, metadata)
	}
	b.AppendBool(2, includeContent)
	if pageSize > 0 {
		b.AppendInt32(3, pageSize)
	}
	b.AppendString(4, strings.TrimSpace(pageToken))
	return b.Bytes()
}

// DecodeListSkillsResponse는 ROBINClientListSkillsResponse를 디코딩한다.
//
//	1: repeated ROBINClientSkill skills
//	2: ROBINResponseMetadata response_metadata
//	3: string next_page_token
func DecodeListSkillsResponse(data []byte) (*ListSkillsResult, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	res := &ListSkillsResult{Skills: []RemoteSkill{}}
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType != WireBytes {
				continue
			}
			sk, serr := decodeRemoteSkill(f.Bytes)
			if serr == nil && (sk.SkillID != "" || sk.DisplayName != "") {
				res.Skills = append(res.Skills, sk)
			}
		case 3:
			if f.WireType == WireBytes {
				res.NextPageToken = string(f.Bytes)
			}
		}
	}
	return res, nil
}

// EncodeSetSkillEnabledRequest는 ROBINClientSetSkillEnabledRequest를 인코딩한다.
//
//	1: string skill_id
//	2: bool enabled
//	3: ROBINRequestMetadata request_metadata
func EncodeSetSkillEnabledRequest(metadata []byte, skillID string, enabled bool) []byte {
	b := NewBuilder()
	b.AppendString(1, strings.TrimSpace(skillID))
	b.AppendBool(2, enabled)
	if len(metadata) > 0 {
		b.AppendMessage(3, metadata)
	}
	return b.Bytes()
}

// DecodeSetSkillEnabledResponse는 ROBINClientSetSkillEnabledResponse를 디코딩한다.
//
//	1: ROBINClientSkill skill
//	2: ROBINResponseMetadata response_metadata
func DecodeSetSkillEnabledResponse(data []byte) (*RemoteSkill, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if f.Num == 1 && f.WireType == WireBytes {
			sk, err := decodeRemoteSkill(f.Bytes)
			if err != nil {
				return nil, err
			}
			return &sk, nil
		}
	}
	return &RemoteSkill{}, nil
}

func decodeRemoteSkill(data []byte) (RemoteSkill, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return RemoteSkill{}, err
	}
	var sk RemoteSkill
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType == WireBytes {
				sk.SkillID = string(f.Bytes)
			}
		case 2:
			if f.WireType == WireBytes {
				sk.DisplayName = string(f.Bytes)
			}
		case 3:
			if f.WireType == WireBytes {
				sk.Description = string(f.Bytes)
			}
		case 4:
			if f.WireType == WireBytes {
				sk.Instructions = string(f.Bytes)
			}
		case 5:
			if f.WireType == WireVarint {
				sk.Enabled = f.Varint != 0
			}
		case 6:
			if f.WireType == WireBytes {
				sk.BlobID = string(f.Bytes)
			}
		case 8:
			if f.WireType == WireBytes {
				sk.SkillFileMD = string(f.Bytes)
			}
		case 9:
			if f.WireType == WireBytes {
				sk.FileDownloadURL = string(f.Bytes)
			}
		case 10:
			if f.WireType == WireBytes {
				sk.UpdatedAtUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 11:
			if f.WireType == WireVarint {
				sk.IsDraft = f.Varint != 0
			}
		case 13:
			if f.WireType == WireVarint {
				sk.IsShared = f.Varint != 0
			}
		case 14:
			if f.WireType == WireBytes {
				sk.VersionID = string(f.Bytes)
			}
		case 15:
			if f.WireType == WireVarint {
				sk.AccessStatus = int32(f.Varint)
			}
		case 16:
			if f.WireType == WireVarint {
				sk.Origin = int32(f.Varint)
			}
		}
	}
	return sk, nil
}

// QuotaContext는 ROBINQuotaContext(mode/action/user_tier)다.
type QuotaContext struct {
	Mode     int32 `json:"mode,omitempty"`
	Action   int32 `json:"action,omitempty"`
	UserTier int32 `json:"user_tier,omitempty"`
}

// GeminiQuotaItem은 CheckGeminiQuotaResponse.quota_info의 단일 항목이다.
type GeminiQuotaItem struct {
	Context          QuotaContext `json:"context"`
	Unit             int32        `json:"unit,omitempty"`
	Percentage       int32        `json:"percentage"`
	NextRefillAtUnix int64        `json:"next_refill_at_unix,omitempty"`
	AvailableQuota   float32      `json:"available_quota,omitempty"`
	MaxQuota         float32      `json:"max_quota,omitempty"`
	BannerText       string       `json:"banner_text,omitempty"`
	SubtitleText     string       `json:"subtitle_text,omitempty"`
}

// GeminiQuotaResult는 CheckGeminiQuotaResponse 디코딩 결과다.
type GeminiQuotaResult struct {
	Quotas                  []GeminiQuotaItem `json:"quotas"`
	BestBardModeForNextTurn string            `json:"best_bard_mode_for_next_turn,omitempty"`
}

// EncodeCheckGeminiQuotaRequest는 ROBINQuotaCheckGeminiQuotaRequest를 인코딩한다.
//
//	2: repeated ROBINQuotaContext context
//	3: int64 check_time_in_millis
//	1000: ROBINRequestMetadata metadata
func EncodeCheckGeminiQuotaRequest(metadata []byte, contexts []QuotaContext, checkTimeMillis int64) []byte {
	b := NewBuilder()
	for _, qc := range contexts {
		cb := NewBuilder()
		if qc.Mode != 0 {
			cb.AppendInt32(1, qc.Mode)
		}
		if qc.Action != 0 {
			cb.AppendInt32(2, qc.Action)
		}
		if qc.UserTier != 0 {
			cb.AppendInt32(3, qc.UserTier)
		}
		b.AppendMessage(2, cb.Bytes())
	}
	if checkTimeMillis > 0 {
		b.AppendInt64(3, checkTimeMillis)
	}
	if len(metadata) > 0 {
		b.AppendMessage(1000, metadata)
	}
	return b.Bytes()
}

// DecodeCheckGeminiQuotaResponse는 ROBINQuotaCheckGeminiQuotaResponse를 디코딩한다.
//
//	1: repeated ROBINQuotaQuotaInfo quota_info
//	2: ROBINResponseMetadata response_metadata
//	3: string best_bard_mode_for_next_turn
func DecodeCheckGeminiQuotaResponse(data []byte) (*GeminiQuotaResult, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	res := &GeminiQuotaResult{Quotas: []GeminiQuotaItem{}}
	for _, f := range fields {
		switch f.Num {
		case 1:
			if f.WireType != WireBytes {
				continue
			}
			item, ierr := decodeGeminiQuotaInfo(f.Bytes)
			if ierr == nil {
				res.Quotas = append(res.Quotas, item)
			}
		case 3:
			if f.WireType == WireBytes {
				res.BestBardModeForNextTurn = strings.TrimSpace(string(f.Bytes))
			}
		}
	}
	return res, nil
}

func decodeGeminiQuotaInfo(data []byte) (GeminiQuotaItem, error) {
	fields, err := ParseFields(data)
	if err != nil {
		return GeminiQuotaItem{}, err
	}
	var item GeminiQuotaItem
	for _, f := range fields {
		switch f.Num {
		case 1: // ROBINQuotaContext
			if f.WireType == WireBytes {
				if sub, serr := ParseFields(f.Bytes); serr == nil {
					for _, sf := range sub {
						if sf.WireType != WireVarint {
							continue
						}
						switch sf.Num {
						case 1:
							item.Context.Mode = int32(sf.Varint)
						case 2:
							item.Context.Action = int32(sf.Varint)
						case 3:
							item.Context.UserTier = int32(sf.Varint)
						}
					}
				}
			}
		case 2:
			if f.WireType == WireVarint {
				item.Unit = int32(f.Varint)
			}
		case 4:
			if f.WireType == WireVarint {
				item.Percentage = int32(f.Varint)
			}
		case 5:
			if f.WireType == WireBytes {
				item.NextRefillAtUnix = decodeTimestampSeconds(f.Bytes)
			}
		case 7:
			if f.WireType == WireFixed32 {
				v := math.Float32frombits(f.Fixed32)
				if !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) {
					item.AvailableQuota = v
				}
			}
		case 8:
			if f.WireType == WireFixed32 {
				v := math.Float32frombits(f.Fixed32)
				if !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) {
					item.MaxQuota = v
				}
			}
		case 1000: // ROBINQuotaQuotaLimitBanner
			if f.WireType == WireBytes {
				if bf, berr := ParseFields(f.Bytes); berr == nil {
					for _, bsub := range bf {
						if bsub.WireType != WireBytes {
							continue
						}
						switch bsub.Num {
						case 2: // ROBINQuotaQuotaLimitSnackbar { 1: text }
							if sf, serr := ParseFields(bsub.Bytes); serr == nil {
								for _, s := range sf {
									if s.Num == 1 && s.WireType == WireBytes && item.BannerText == "" {
										item.BannerText = strings.TrimSpace(string(s.Bytes))
									}
								}
							}
						case 3: // ROBINQuotaModeSelectionDisclaimer { 1: modeSubtitleText, 2: snackbarText }
							if df, derr := ParseFields(bsub.Bytes); derr == nil {
								for _, d := range df {
									if d.WireType != WireBytes {
										continue
									}
									if d.Num == 1 && item.SubtitleText == "" {
										item.SubtitleText = strings.TrimSpace(string(d.Bytes))
									} else if d.Num == 2 && item.BannerText == "" {
										item.BannerText = strings.TrimSpace(string(d.Bytes))
									}
								}
							}
						}
					}
				}
			}
		}
	}
	return item, nil
}
