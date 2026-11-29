package proto

import (
	"math"
	"testing"
)

func TestEncodeDesktopDeviceInfoWithSkillDeclarationsAndMcpTools(t *testing.T) {
	encoded := EncodeDesktopDeviceInfo(DesktopDeviceParams{
		DeviceID:   "TEST-DEVICE-ID",
		DeviceName: "linux-workstation",
		BundledMcp: []BundledMcpServerInfo{
			{
				ServerID:        "git",
				Enabled:         true,
				ManifestVersion: 2,
				Tools: []BundledMcpToolInfo{
					{Name: "git_status", SchemaHash: 12345},
				},
			},
		},
		SkillDeclarations: []SkillDeclarationInfo{
			{
				SkillNamespace: "user",
				Name:           "deploy-test",
				Description:    "배포 테스트 자동화",
				Content:        "# Deploy Test\nsteps...",
			},
		},
	})

	fields, err := ParseFields(encoded)
	if err != nil {
		t.Fatalf("ParseFields 실패: %v", err)
	}
	var gotMCP, gotSkill bool
	for _, f := range fields {
		switch f.Num {
		case 10:
			sub, err := ParseFields(f.Bytes)
			if err != nil {
				t.Fatalf("bundled_mcp_servers 파싱 실패: %v", err)
			}
			var serverID string
			var manifestVer uint64
			var toolName string
			var schemaHash uint64
			for _, sf := range sub {
				switch sf.Num {
				case 1:
					serverID = string(sf.Bytes)
				case 2:
					manifestVer = sf.Varint
				case 3:
					tf, _ := ParseFields(sf.Bytes)
					for _, tsub := range tf {
						if tsub.Num == 1 {
							toolName = string(tsub.Bytes)
						} else if tsub.Num == 2 {
							schemaHash = tsub.Varint
						}
					}
				}
			}
			if serverID != "git" || manifestVer != 2 || toolName != "git_status" || schemaHash != 12345 {
				t.Fatalf("bundled_mcp_servers 불일치: id=%q ver=%d tool=%q hash=%d", serverID, manifestVer, toolName, schemaHash)
			}
			gotMCP = true
		case 11:
			sub, err := ParseFields(f.Bytes)
			if err != nil {
				t.Fatalf("skill_declarations 파싱 실패: %v", err)
			}
			var ns, name, desc, content string
			for _, sf := range sub {
				switch sf.Num {
				case 1:
					ns = string(sf.Bytes)
				case 2:
					name = string(sf.Bytes)
				case 3:
					desc = string(sf.Bytes)
				case 4:
					content = string(sf.Bytes)
				}
			}
			if ns != "user" || name != "deploy-test" || desc != "배포 테스트 자동화" || content != "# Deploy Test\nsteps..." {
				t.Fatalf("skill_declarations 불일치: ns=%q name=%q desc=%q content=%q", ns, name, desc, content)
			}
			gotSkill = true
		}
	}
	if !gotMCP || !gotSkill {
		t.Fatalf("필드 10/11 누락: gotMCP=%v gotSkill=%v", gotMCP, gotSkill)
	}
}

func TestBranchConversationCodec(t *testing.T) {
	meta := EncodeChatRequestMetadata("ko-KR", "Asia/Seoul", "DEV-1")
	req := EncodeBranchConversationRequest(meta, "c_orig", "r_turn1", "rc_resp1")
	fields, err := ParseFields(req)
	if err != nil {
		t.Fatalf("요청 파싱 실패: %v", err)
	}
	got := map[uint32]string{}
	hasMeta := false
	for _, f := range fields {
		if f.Num == 1000 && f.WireType == WireBytes && len(f.Bytes) > 0 {
			hasMeta = true
		} else if f.WireType == WireBytes {
			got[f.Num] = string(f.Bytes)
		}
	}
	if got[1] != "c_orig" || got[2] != "r_turn1" || got[3] != "rc_resp1" || !hasMeta {
		t.Fatalf("BranchConversation 요청 인코딩 불일치: got=%v hasMeta=%v", got, hasMeta)
	}

	conv := NewBuilder()
	conv.AppendString(1, "c_branched")
	conv.AppendString(2, "분기된 대화")
	conv.AppendBool(3, true)
	resp := NewBuilder()
	resp.AppendMessage(1, conv.Bytes())

	summary, err := DecodeBranchConversationResponse(resp.Bytes())
	if err != nil {
		t.Fatalf("응답 디코딩 실패: %v", err)
	}
	if summary.ConversationID != "c_branched" || summary.Title != "분기된 대화" || !summary.Pinned {
		t.Fatalf("분기 대화 요약 불일치: %+v", summary)
	}
}

func TestListSkillsAndSetSkillEnabledCodec(t *testing.T) {
	meta := EncodeChatRequestMetadata("ko-KR", "Asia/Seoul", "DEV-1")
	req := EncodeListSkillsRequest(meta, true, 25, "tok_2")
	fields, err := ParseFields(req)
	if err != nil {
		t.Fatalf("ListSkills 요청 파싱 실패: %v", err)
	}
	var gotMeta, gotInc bool
	var gotPage uint64
	var gotTok string
	for _, f := range fields {
		switch f.Num {
		case 1:
			gotMeta = len(f.Bytes) > 0
		case 2:
			gotInc = f.Varint == 1
		case 3:
			gotPage = f.Varint
		case 4:
			gotTok = string(f.Bytes)
		}
	}
	if !gotMeta || !gotInc || gotPage != 25 || gotTok != "tok_2" {
		t.Fatalf("ListSkills 요청 불일치: meta=%v inc=%v page=%d tok=%q", gotMeta, gotInc, gotPage, gotTok)
	}

	ts := NewBuilder()
	ts.AppendInt64(1, 1795000000)
	sk := NewBuilder()
	sk.AppendString(1, "skill_01")
	sk.AppendString(2, "코드 리뷰어")
	sk.AppendString(3, "PR 리뷰 자동화")
	sk.AppendString(4, "diff를 검토하세요")
	sk.AppendBool(5, true)
	sk.AppendString(6, "blob_abc")
	sk.AppendString(8, "# SKILL.md")
	sk.AppendMessage(10, ts.Bytes())
	sk.AppendBool(13, true)
	sk.AppendString(14, "v2")
	sk.AppendInt32(15, 1)
	sk.AppendInt32(16, 2)

	resp := NewBuilder()
	resp.AppendMessage(1, sk.Bytes())
	resp.AppendString(3, "next_cursor")

	listRes, err := DecodeListSkillsResponse(resp.Bytes())
	if err != nil {
		t.Fatalf("ListSkills 응답 디코딩 실패: %v", err)
	}
	if listRes.NextPageToken != "next_cursor" || len(listRes.Skills) != 1 {
		t.Fatalf("ListSkills 응답 불일치: %+v", listRes)
	}
	s0 := listRes.Skills[0]
	if s0.SkillID != "skill_01" || s0.DisplayName != "코드 리뷰어" || !s0.Enabled || !s0.IsShared || s0.UpdatedAtUnix != 1795000000 {
		t.Fatalf("스킬 필드 불일치: %+v", s0)
	}

	setReq := EncodeSetSkillEnabledRequest(meta, "skill_01", false)
	setFields, err := ParseFields(setReq)
	if err != nil {
		t.Fatalf("SetSkillEnabled 요청 파싱 실패: %v", err)
	}
	var gotID string
	var gotSetMeta bool
	for _, f := range setFields {
		if f.Num == 1 {
			gotID = string(f.Bytes)
		} else if f.Num == 3 && len(f.Bytes) > 0 {
			gotSetMeta = true
		}
	}
	if gotID != "skill_01" || !gotSetMeta {
		t.Fatalf("SetSkillEnabled 요청 불일치: id=%q meta=%v", gotID, gotSetMeta)
	}

	setResp := NewBuilder()
	setResp.AppendMessage(1, sk.Bytes())
	updated, err := DecodeSetSkillEnabledResponse(setResp.Bytes())
	if err != nil || updated.SkillID != "skill_01" {
		t.Fatalf("SetSkillEnabled 응답 디코딩 실패: %+v, err=%v", updated, err)
	}
}

func TestCheckGeminiQuotaCodec(t *testing.T) {
	meta := EncodeChatRequestMetadata("ko-KR", "Asia/Seoul", "DEV-1")
	req := EncodeCheckGeminiQuotaRequest(meta, []QuotaContext{{Mode: 2, Action: 1, UserTier: 3}}, 1795000000000)
	reqFields, err := ParseFields(req)
	if err != nil {
		t.Fatalf("CheckGeminiQuota 요청 파싱 실패: %v", err)
	}
	var gotCtx, gotMeta bool
	var gotTime uint64
	for _, f := range reqFields {
		switch f.Num {
		case 2:
			gotCtx = len(f.Bytes) > 0
		case 3:
			gotTime = f.Varint
		case 1000:
			gotMeta = len(f.Bytes) > 0
		}
	}
	if !gotCtx || !gotMeta || gotTime != 1795000000000 {
		t.Fatalf("CheckGeminiQuota 요청 불일치: ctx=%v time=%d meta=%v", gotCtx, gotTime, gotMeta)
	}

	qctx := NewBuilder()
	qctx.AppendInt32(1, 2)
	qctx.AppendInt32(2, 1)
	ts := NewBuilder()
	ts.AppendInt64(1, 1795010000)
	snack := NewBuilder()
	snack.AppendString(1, "한도 안내 배너")
	disc := NewBuilder()
	disc.AppendString(1, "잔여 80%")
	banner := NewBuilder()
	banner.AppendMessage(2, snack.Bytes())
	banner.AppendMessage(3, disc.Bytes())

	qi := NewBuilder()
	qi.AppendMessage(1, qctx.Bytes())
	qi.AppendInt32(2, 1)
	qi.AppendInt32(4, 80)
	qi.AppendMessage(5, ts.Bytes())
	// fixed32 float fields 7 & 8
	qi.buf = appendFixed32Field(qi.buf, 7, math.Float32bits(40.5))
	qi.buf = appendFixed32Field(qi.buf, 8, math.Float32bits(50.0))
	qi.AppendMessage(1000, banner.Bytes())

	resp := NewBuilder()
	resp.AppendMessage(1, qi.Bytes())
	resp.AppendString(3, "gemini_4_neon")

	res, err := DecodeCheckGeminiQuotaResponse(resp.Bytes())
	if err != nil {
		t.Fatalf("CheckGeminiQuota 응답 디코딩 실패: %v", err)
	}
	if res.BestBardModeForNextTurn != "gemini_4_neon" || len(res.Quotas) != 1 {
		t.Fatalf("CheckGeminiQuota 응답 불일치: %+v", res)
	}
	q0 := res.Quotas[0]
	if q0.Percentage != 80 || q0.AvailableQuota != 40.5 || q0.MaxQuota != 50.0 ||
		q0.NextRefillAtUnix != 1795010000 || q0.BannerText != "한도 안내 배너" || q0.SubtitleText != "잔여 80%" {
		t.Fatalf("Quota 항목 디코딩 불일치: %+v", q0)
	}
}

func appendFixed32Field(b []byte, fieldNum uint32, v uint32) []byte {
	tag := (fieldNum << 3) | WireFixed32
	b = append(b, byte(tag))
	return append(b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}
