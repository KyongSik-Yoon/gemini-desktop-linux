package robin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/proto"
)

const (
	PathGetUserStatus            = "/assistant.mobile.robin.RobinService/GetUserStatus"
	PathGetTermsOfServiceVersion = "/assistant.mobile.robin.RobinService/GetTermsOfServiceVersion"
	PathAcceptTermsOfService     = "/assistant.mobile.robin.RobinService/AcceptTermsOfService"
	PathListConversations        = "/assistant.mobile.robin.RobinService/ListConversations"
	PathListConversationTurns    = "/assistant.mobile.robin.RobinService/ListConversationTurns"
	PathGetConversationTurn      = "/assistant.mobile.robin.RobinService/GetConversationTurn"
	PathListBots                 = "/assistant.mobile.robin.RobinService/ListBots"
	PathSearchConversations      = "/assistant.mobile.robin.RobinService/SearchConversationHistory"
	PathProcessQuery             = "/assistant.mobile.robin.RobinService/ProcessQuery"
	PathAbortGeneration          = "/assistant.mobile.robin.RobinService/AbortGeneration"
	PathDeleteConversation       = "/assistant.mobile.robin.RobinService/DeleteConversation"
	PathUpdateConversation       = "/assistant.mobile.robin.RobinService/UpdateConversation"

	RobinStatusCodeTosRequired int32 = 1040
)

// UserProfile은 로그인된 Google 계정의 프로필 및 Gemini 구독 티어 정보다.
type UserProfile struct {
	Name       string `json:"name"`
	GivenName  string `json:"given_name,omitempty"`
	Email      string `json:"email"`
	Picture    string `json:"picture,omitempty"`
	Tier       string `json:"tier,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	DeviceID   string `json:"device_id,omitempty"`
}

func (c *Client) buildChatMetadata() []byte {
	return proto.EncodeChatRequestMetadata(c.locale(), c.timeZone(), strings.ToUpper(c.cfg.DeviceID))
}

func (c *Client) AcceptTermsOfService(ctx context.Context) error {
	meta := c.buildChatMetadata()
	lang := c.locale()
	versionResp, err := c.invokeUnary(ctx, PathGetTermsOfServiceVersion, proto.EncodeGetTermsOfServiceVersionRequest(lang, meta))
	if err != nil {
		return err
	}
	tosVersionNo, err := proto.DecodeGetTermsOfServiceVersionResponse(versionResp)
	if err != nil {
		return err
	}
	if tosVersionNo <= 0 {
		return fmt.Errorf("GetTermsOfServiceVersion 응답에 약관 버전이 없습니다")
	}
	_, err = c.invokeUnary(ctx, PathAcceptTermsOfService, proto.EncodeAcceptTermsOfServiceRequest(lang, proto.ClientTypeMacOS, tosVersionNo, meta))
	if err != nil {
		return err
	}
	c.userStatusCache.Invalidate()
	return nil
}

// GetUserStatus는 현재 계정의 사용 가능한 Gemini 모델 목록과 피커 구성을 조회한다(5분 TTL 캐시 및 동시 호출 병합).
func (c *Client) GetUserStatus(ctx context.Context) (*proto.UserStatusResult, error) {
	return c.userStatusCache.GetOrDo(ctx, 5*time.Minute, func(ctx context.Context) (*proto.UserStatusResult, error) {
		reqBytes := proto.EncodeGetUserStatusRequest(c.buildChatMetadata())
		respBytes, err := c.invokeUnary(ctx, PathGetUserStatus, reqBytes)
		if err != nil {
			return nil, err
		}
		res, err := proto.DecodeGetUserStatusResponse(respBytes)
		if err == nil && c.executor != nil {
			if open, known := res.ComputerUseGate(); open {
				c.executor.ComputerUse().SetEligibility(computeruse.EligibilityYes)
			} else if known {
				c.setClosedComputerUse()
			}
		}
		return res, err
	})
}

// setClosedComputerUse는 컴퓨터 사용이 닫힌 이유를 구분해 기억한다.
// Google은 언어별로 기능을 열므로(2026-12 기준 영어만), 다른 언어를 쓰면 영어에서는 열렸는지 뒤에서 한 번 더 확인한다.
// 사용자가 언어를 바꾸기 전에는 영어인 척 켜지 않는다.
func (c *Client) setClosedComputerUse() {
	guard := c.executor.ComputerUse()
	if strings.HasPrefix(strings.ToLower(c.locale()), "en") {
		guard.SetEligibility(computeruse.EligibilityNo)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		meta := proto.EncodeChatRequestMetadata("en-US", c.timeZone(), strings.ToUpper(c.cfg.DeviceID))
		reason := computeruse.EligibilityNo
		if resp, err := c.invokeUnary(ctx, PathGetUserStatus, proto.EncodeGetUserStatusRequest(meta)); err == nil {
			if res, err := proto.DecodeGetUserStatusResponse(resp); err == nil {
				if open, _ := res.ComputerUseGate(); open {
					reason = computeruse.EligibilityLanguage
				}
			}
		}
		guard.SetEligibility(reason)
	}()
}

// GetUserProfile은 OAuth userinfo와 GetUserStatus를 결합해 프로필 이름·이메일·아바타 URL·구독 티어를 반환한다(60초 TTL 캐시 및 동시 호출 병합).
func (c *Client) GetUserProfile(ctx context.Context) (*UserProfile, error) {
	return c.userProfileCache.GetOrDo(ctx, 60*time.Second, func(ctx context.Context) (*UserProfile, error) {
		token, err := c.authMgr.AccessToken(ctx)
		if err != nil {
			return nil, err
		}

		prof := &UserProfile{
			DeviceName: c.cfg.DeviceName,
			DeviceID:   c.cfg.DeviceID,
		}

		var wg sync.WaitGroup
		var mu sync.Mutex
		var firstErr error

		wg.Add(2)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.googleapis.com/oauth2/v3/userinfo", nil)
			if err != nil {
				mu.Lock()
				firstErr = err
				mu.Unlock()
				return
			}
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := c.getHTTPClient().Do(req)
			if err != nil {
				mu.Lock()
				firstErr = err
				mu.Unlock()
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				mu.Lock()
				firstErr = fmt.Errorf("userinfo HTTP %d", resp.StatusCode)
				mu.Unlock()
				return
			}
			var ui struct {
				Name      string `json:"name"`
				GivenName string `json:"given_name"`
				Email     string `json:"email"`
				Picture   string `json:"picture"`
			}
			if json.Unmarshal(body, &ui) == nil {
				mu.Lock()
				prof.Name = ui.Name
				prof.GivenName = ui.GivenName
				prof.Email = ui.Email
				prof.Picture = ui.Picture
				mu.Unlock()
			}
		}()

		go func() {
			defer wg.Done()
			if st, err := c.GetUserStatus(ctx); err == nil && st != nil {
				mu.Lock()
				prof.Tier = st.Tier
				mu.Unlock()
			}
		}()

		wg.Wait()
		if prof.Name == "" && prof.Email == "" && firstErr != nil {
			return nil, firstErr
		}
		return prof, nil
	})
}

// FetchAvatarBytes는 허용된 Google 이미지 호스트에서 프로필 사진 바이트와 Content-Type을 안전하게 다운로드한다.
func (c *Client) FetchAvatarBytes(ctx context.Context, pictureURL string) ([]byte, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(pictureURL))
	if err != nil || parsed.Scheme != "https" {
		return nil, "", fmt.Errorf("허용되지 않는 아바타 URL입니다")
	}
	if !isAllowedGoogleImageHost(parsed.Hostname()) {
		return nil, "", fmt.Errorf("허용되지 않는 아바타 호스트입니다: %s", parsed.Hostname())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.getImageClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("아바타 다운로드 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, "", err
	}
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "image/jpeg"
	}
	return data, ct, nil
}

// ListConversations는 현재 계정의 대화방 목록을 조회한다.
func (c *Client) ListConversations(ctx context.Context, pageSize int32, pageToken string) (*proto.ListConversationsResult, error) {
	reqBytes := proto.EncodeListConversationsRequest(c.buildChatMetadata(), pageSize, pageToken)
	respBytes, err := c.invokeUnary(ctx, PathListConversations, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeListConversationsResponse(respBytes)
}

// ListConversationsWithFilter는 지정한 필터로 대화방 목록을 조회한다.
func (c *Client) ListConversationsWithFilter(ctx context.Context, pageSize int32, pageToken string, filter proto.ListConversationsFilter) (*proto.ListConversationsResult, error) {
	reqBytes := proto.EncodeListConversationsRequestWithFilter(c.buildChatMetadata(), pageSize, pageToken, filter)
	respBytes, err := c.invokeUnary(ctx, PathListConversations, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeListConversationsResponse(respBytes)
}

// ListAllConversations는 고정 대화·일반 대화·에이전트(태스크) 대화를 병렬로 조회해 원본 앱과 동일한 순서로 병합한다.
func (c *Client) ListAllConversations(ctx context.Context, pageSize int32) (*proto.ListConversationsResult, error) {
	if pageSize <= 0 {
		pageSize = 50
	}

	var (
		wg        sync.WaitGroup
		pinnedRes *proto.ListConversationsResult
		normalRes *proto.ListConversationsResult
		agentRes  *proto.ListConversationsResult
		normalErr error
	)

	wg.Add(3)
	go func() {
		defer wg.Done()
		pinnedRes, _ = c.ListConversationsWithFilter(ctx, 30, "", proto.ListConversationsFilter{Pinned: true})
	}()
	go func() {
		defer wg.Done()
		normalRes, normalErr = c.ListConversationsWithFilter(ctx, pageSize, "", proto.ListConversationsFilter{IncludeProjects: true})
	}()
	go func() {
		defer wg.Done()
		agentRes, _ = c.ListConversationsWithFilter(ctx, pageSize, "", proto.ListConversationsFilter{IsAgentChat: true})
	}()
	wg.Wait()

	if normalErr != nil {
		return nil, normalErr
	}

	byID := make(map[string]proto.ConversationSummary)
	merge := func(res *proto.ListConversationsResult, forcePinned, forceAgent bool) {
		if res == nil {
			return
		}
		for _, item := range res.Conversations {
			if item.ConversationID == "" || item.Hidden {
				continue
			}
			if forcePinned {
				item.Pinned = true
			}
			if forceAgent {
				item.IsAgentChat = true
			}
			if existing, ok := byID[item.ConversationID]; ok {
				if item.Title != "" && existing.Title == "" {
					existing.Title = item.Title
				}
				existing.Pinned = existing.Pinned || item.Pinned
				existing.IsAgentChat = existing.IsAgentChat || item.IsAgentChat
				existing.HasUnread = existing.HasUnread || item.HasUnread
				existing.InProgress = existing.InProgress || item.InProgress
				if item.TimestampUnix > existing.TimestampUnix {
					existing.TimestampUnix = item.TimestampUnix
				}
				if item.BotID != "" && existing.BotID == "" {
					existing.BotID = item.BotID
				}
				if item.ProjectID != "" && existing.ProjectID == "" {
					existing.ProjectID = item.ProjectID
				}
				byID[item.ConversationID] = existing
			} else {
				byID[item.ConversationID] = item
			}
		}
	}

	merge(pinnedRes, true, false)
	merge(normalRes, false, false)
	merge(agentRes, false, true)

	merged := make([]proto.ConversationSummary, 0, len(byID))
	for _, v := range byID {
		merged = append(merged, v)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Pinned != merged[j].Pinned {
			return merged[i].Pinned
		}
		return merged[i].TimestampUnix > merged[j].TimestampUnix
	})

	nextToken := ""
	if normalRes != nil {
		nextToken = normalRes.NextPageToken
	}
	return &proto.ListConversationsResult{
		Conversations: merged,
		NextPageToken: nextToken,
	}, nil
}

// ListBots는 현재 계정의 Gem(커스텀/프리셋 봇) 목록을 조회한다.
func (c *Client) ListBots(ctx context.Context) ([]proto.BotSummary, error) {
	reqBytes := proto.EncodeListBotsRequest(c.buildChatMetadata())
	respBytes, err := c.invokeUnary(ctx, PathListBots, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeListBotsResponse(respBytes)
}

// SearchConversations는 서버 측 대화 이력 전문 검색을 수행한다.
func (c *Client) SearchConversations(ctx context.Context, query string, pageSize int32) ([]proto.SearchConversationHit, error) {
	reqBytes := proto.EncodeSearchConversationsRequest(c.buildChatMetadata(), query, pageSize)
	respBytes, err := c.invokeUnary(ctx, PathSearchConversations, reqBytes)
	if err != nil {
		return nil, err
	}
	return proto.DecodeSearchConversationsResponse(respBytes)
}

// ListConversationTurns는 특정 대화방의 질문-응답 턴 이력을 조회한다.
func (c *Client) ListConversationTurns(ctx context.Context, conversationID string, pageSize int32, pageToken string) (*proto.ListConversationTurnsResult, error) {
	reqBytes := proto.EncodeListConversationTurnsRequest(c.buildChatMetadata(), conversationID, pageSize, pageToken)
	respBytes, err := c.invokeUnary(ctx, PathListConversationTurns, reqBytes)
	if err != nil {
		return nil, err
	}
	res, err := proto.DecodeListConversationTurnsResponse(respBytes)
	if err != nil || len(res.Hidden) == 0 {
		return res, err
	}
	revealed := c.revealHidden(ctx, res.Hidden)
	if len(revealed) == 0 {
		return res, nil
	}
	return proto.DecodeListConversationTurnsRevealed(respBytes, revealed)
}

const (
	revealTimeout    = 5 * time.Second
	maxRevealedCache = 256
)

// revealHidden은 카드 내용이 가려져 온 답만 하나씩 다시 읽는다. 다 된 답은 바뀌지 않으므로 한 번 읽은 것은 기억한다.
// 다시 읽지 못한 답은 결과에서 빠지고, 가려진 채로 보인다.
func (c *Client) revealHidden(ctx context.Context, hidden []proto.HiddenResponse) map[string]proto.RevealedText {
	revealed := make(map[string]proto.RevealedText, len(hidden))
	var missing []proto.HiddenResponse
	c.revealedMu.Lock()
	for _, h := range hidden {
		if text, ok := c.revealed[h.ResponseID]; ok {
			revealed[h.ResponseID] = text
		} else {
			missing = append(missing, h)
		}
	}
	c.revealedMu.Unlock()
	if len(missing) == 0 {
		return revealed
	}

	ctx, cancel := context.WithTimeout(ctx, revealTimeout)
	defer cancel()
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, h := range missing {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			data, err := c.invokeUnary(ctx, PathGetConversationTurn, proto.EncodeGetConversationTurnRequest(c.buildChatMetadata(), h))
			if err != nil {
				log.Printf("[robin] 답의 카드 내용을 다시 읽지 못함: %v", err)
				return
			}
			text, ok := proto.RevealTurn(data, h)
			if !ok {
				log.Printf("[robin] 답의 카드 내용이 본문과 맞지 않아 넣지 않음")
				return
			}
			c.revealedMu.Lock()
			defer c.revealedMu.Unlock()
			if c.revealed == nil || len(c.revealed) >= maxRevealedCache {
				c.revealed = make(map[string]proto.RevealedText)
			}
			c.revealed[h.ResponseID] = text
			revealed[h.ResponseID] = text
		}()
	}
	wg.Wait()
	return revealed
}

// DeleteConversation은 지정한 대화방을 삭제한다.
func (c *Client) DeleteConversation(ctx context.Context, conversationID string) error {
	reqBytes := proto.EncodeDeleteConversationRequest(c.buildChatMetadata(), conversationID)
	_, err := c.invokeUnary(ctx, PathDeleteConversation, reqBytes)
	return err
}

// RenameConversation은 대화방 제목을 변경한다.
func (c *Client) RenameConversation(ctx context.Context, conversationID, title string) error {
	reqBytes := proto.EncodeUpdateConversationTitleRequest(c.buildChatMetadata(), conversationID, title)
	_, err := c.invokeUnary(ctx, PathUpdateConversation, reqBytes)
	return err
}

// PinConversation은 대화방 상단 고정 여부를 변경한다.
func (c *Client) PinConversation(ctx context.Context, conversationID string, pinned bool) error {
	reqBytes := proto.EncodeUpdateConversationPinnedRequest(c.buildChatMetadata(), conversationID, pinned)
	_, err := c.invokeUnary(ctx, PathUpdateConversation, reqBytes)
	return err
}

// AbortGeneration은 진행 중인 응답 생성을 중단한다.
func (c *Client) AbortGeneration(ctx context.Context, conversationID, requestID string) error {
	reqBytes := proto.EncodeAbortGenerationRequest(c.buildChatMetadata(), conversationID, requestID)
	_, err := c.invokeUnary(ctx, PathAbortGeneration, reqBytes)
	return err
}

// IsStreamEOFError는 취소·타임아웃이 아닌 네트워크/HTTP2 조기 EOF·스트림 단절 오류인지 판별한다.
func IsStreamEOFError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "eof") ||
		strings.Contains(low, "stream error:") ||
		strings.Contains(low, "stream terminated") ||
		strings.Contains(low, "internal_error") ||
		strings.Contains(low, "response body closed") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "broken pipe")
}

// StreamQuery는 ProcessQuery gRPC 스트림으로 질문을 전송하고 실시간 청크를 콜백으로 전달한다.
func (c *Client) StreamQuery(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
	if strings.TrimSpace(params.Text) == "" && len(params.FilePaths) == 0 && len(params.Attachments) == 0 {
		return nil, fmt.Errorf("질문 내용이 비어 있습니다")
	}
	if params.Locale == "" {
		params.Locale = c.locale()
	}

	token, err := c.authMgr.AccessToken(ctx)
	if err != nil {
		return nil, err
	}

	if len(params.FilePaths) > 0 {
		uploader := c.getUploader()
		const maxAttachSize = 20 << 20 // 20MB
		validPaths := make([]string, 0, len(params.FilePaths))
		for _, fp := range params.FilePaths {
			fp = strings.TrimSpace(fp)
			if fp == "" {
				continue
			}
			info, statErr := os.Stat(fp)
			if statErr != nil {
				return nil, fmt.Errorf("첨부 파일 확인 실패 (%s): %w", fp, statErr)
			}
			if info.IsDir() {
				return nil, fmt.Errorf("디렉터리는 첨부할 수 없습니다: %s", fp)
			}
			if info.Size() > maxAttachSize {
				return nil, fmt.Errorf("첨부 파일이 20MB를 초과합니다: %s", filepath.Base(fp))
			}
			validPaths = append(validPaths, fp)
		}
		if len(validPaths) > 0 {
			uploaded := make([]proto.ChatAttachment, len(validPaths))
			upCtx, cancelUp := context.WithCancel(ctx)
			defer cancelUp()

			sem := make(chan struct{}, 4)
			var wg sync.WaitGroup
			var errMu sync.Mutex
			var firstUpErr error

			for idx, fp := range validPaths {
				wg.Add(1)
				go func(i int, path string) {
					defer wg.Done()
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-upCtx.Done():
						return
					}
					data, readErr := os.ReadFile(path)
					if readErr != nil {
						errMu.Lock()
						if firstUpErr == nil {
							firstUpErr = fmt.Errorf("첨부 파일 읽기 실패 (%s): %w", path, readErr)
							cancelUp()
						}
						errMu.Unlock()
						return
					}
					blob, upErr := uploader.Upload(upCtx, token, filepath.Base(path), "", data, 1)
					if upErr != nil {
						errMu.Lock()
						if firstUpErr == nil {
							firstUpErr = fmt.Errorf("첨부 파일 업로드 실패 (%s): %w", filepath.Base(path), upErr)
							cancelUp()
						}
						errMu.Unlock()
						return
					}
					uploaded[i] = proto.ChatAttachment{
						BlobID:     blob.BlobID,
						FileType:   blob.FileType,
						MimeType:   blob.MimeType,
						FileSource: blob.FileSource,
						Name:       blob.Name,
					}
				}(idx, fp)
			}
			wg.Wait()
			if firstUpErr != nil {
				return nil, firstUpErr
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			params.Attachments = append(params.Attachments, uploaded...)
		}
	}

	if params.AgentTask && strings.TrimSpace(params.TargetDeviceID) != "" {
		if (!params.TargetIsLocalSession && params.TargetDeliveryToken == "" && len(params.TargetDesktopInfoRaw) == 0) ||
			(params.TargetIsLocalSession && len(params.TargetDesktopInfoRaw) == 0) {
			if devs, derr := c.ListDevices(ctx); derr == nil {
				wantID := strings.TrimSpace(params.TargetDeviceID)
				for _, dev := range devs {
					if strings.EqualFold(dev.DeviceID, wantID) {
						if params.TargetDeviceName == "" {
							params.TargetDeviceName = dev.DeviceName
						}
						if !params.TargetIsLocalSession {
							params.TargetDeliveryToken = dev.DeliveryToken
						}
						params.TargetDesktopInfoRaw = dev.RawDesktopInfo
						break
					}
				}
			}
		}
		if params.TargetDeviceName == "" && strings.EqualFold(strings.TrimSpace(params.TargetDeviceID), c.cfg.DeviceID) {
			params.TargetDeviceName = c.cfg.DeviceName
		}
	}

	f1, f2, f3 := proto.EncodeProcessQueryFrames(c.buildChatMetadata(), params)
	var rawBody bytes.Buffer
	rawBody.Write(FrameGRPC(f1))
	rawBody.Write(FrameGRPC(f2))
	rawBody.Write(FrameGRPC(f3))
	reqPayload := rawBody.Bytes()

	grpcURL := "https://" + DefaultHost + PathProcessQuery
	doStream := func(tok string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, grpcURL, bytes.NewReader(reqPayload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/grpc")
		req.Header.Set("TE", "trailers")
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("X-Ios-Bundle-Identifier", BundleID)
		req.Header.Set("Accept-Language", c.locale())
		req.Header.Set("User-Agent", "grpc-c++/1.62.0 grpc-objc/1.62.0")
		return c.h2Client.Do(req)
	}

	final := &proto.ChatStreamChunk{
		Type:           "done",
		ConversationID: params.ConversationID,
	}
	var prevText string
	var thoughts thoughtTimeline
	var askCall *proto.RemoteToolActivity // ask_question 호출. 질문은 이 뒤에 붙는 글에만 있다
	var askedAfter string                 // 부르기 전까지 온 글
	defer func() {
		if final.AwaitingInput {
			final.AskQuestion = proto.ParseAskQuestion(askCall, final.Text, askedAfter)
		}
	}()

	runOnce := func() (receivedAny bool, runErr error) {
		resp, err := doStream(token)
		if err != nil {
			return false, fmt.Errorf("ProcessQuery 스트림 연결 실패: %w", err)
		}
		if resp.StatusCode == http.StatusUnauthorized {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if refreshed, rerr := c.authMgr.ForceRefresh(ctx); rerr == nil && refreshed != "" {
				token = refreshed
				resp, err = doStream(refreshed)
				if err != nil {
					return false, fmt.Errorf("ProcessQuery 재연결 실패: %w", err)
				}
			} else {
				return false, fmt.Errorf("ProcessQuery 인증 실패 (HTTP 401)")
			}
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(resp.Body)
			return false, fmt.Errorf("ProcessQuery HTTP %d: %s", resp.StatusCode, string(raw))
		}

		for {
			frameBytes, err := ReadGRPCFrame(resp.Body)
			if err == io.EOF {
				grpcStatus := resp.Trailer.Get("Grpc-Status")
				if grpcStatus == "" {
					grpcStatus = resp.Header.Get("Grpc-Status")
				}
				grpcMsg := resp.Trailer.Get("Grpc-Message")
				if grpcMsg == "" {
					grpcMsg = resp.Header.Get("Grpc-Message")
				}
				grpcDetails := resp.Trailer.Get("Grpc-Status-Details-Bin")
				if grpcDetails == "" {
					grpcDetails = resp.Header.Get("Grpc-Status-Details-Bin")
				}
				if grpcStatus != "" && grpcStatus != "0" {
					return receivedAny, newGRPCStatusErrorWithDetails("ProcessQuery gRPC 오류", grpcStatus, grpcMsg, grpcDetails)
				}
				if !receivedAny && grpcStatus == "" {
					return false, fmt.Errorf("ProcessQuery 응답 프레임 없이 스트림 조기 종료: %w", io.ErrUnexpectedEOF)
				}
				final.TreeCompleted = true
				return receivedAny, nil
			}
			if err != nil {
				return receivedAny, fmt.Errorf("ProcessQuery 프레임 수신 오류: %w", err)
			}
			receivedAny = true

			chunks, derr := proto.DecodeProcessQueryResponseFrame(frameBytes)
			if derr != nil {
				continue
			}
			for _, ch := range chunks {
				if ch.ConversationID != "" {
					final.ConversationID = ch.ConversationID
				} else if final.ConversationID != "" {
					ch.ConversationID = final.ConversationID
				}
				if ch.RequestID != "" {
					final.RequestID = ch.RequestID
				} else if final.RequestID != "" {
					ch.RequestID = final.RequestID
				}
				if ch.ResponseID != "" {
					final.ResponseID = ch.ResponseID
				} else if final.ResponseID != "" {
					ch.ResponseID = final.ResponseID
				}
				if ch.Title != "" {
					final.Title = ch.Title
				}
				if ch.ModelAttribution != "" {
					final.ModelAttribution = ch.ModelAttribution
				}
				if ch.ModelDisplayName != "" {
					final.ModelDisplayName = ch.ModelDisplayName
				}
				if ch.MemorySaved {
					final.MemorySaved = true
				}
				if len(ch.SegmentBreaks) > 0 {
					final.SegmentBreaks = ch.SegmentBreaks
				}
				if len(ch.CollapsedBrowsers) > 0 {
					final.CollapsedBrowsers = ch.CollapsedBrowsers
				}
				if ch.BardModeID != "" {
					final.BardModeID = ch.BardModeID
				}
				if ch.TargetDeviceName != "" {
					final.TargetDeviceName = ch.TargetDeviceName
				}
				if ch.StatusText != "" {
					final.StatusText = ch.StatusText
				}
				if len(ch.ToolActivities) > 0 {
					final.ToolActivities = mergeToolActivities(final.ToolActivities, ch.ToolActivities)
					if askCall == nil {
						if askCall = proto.FindAskQuestionCall(ch.ToolActivities); askCall != nil {
							askedAfter = final.Text
						}
					}
				}
				if len(ch.Subagents) > 0 {
					final.Subagents = proto.MergeSubagentActivities(final.Subagents, ch.Subagents)
				}
				if len(ch.Artifacts) > 0 {
					final.Artifacts = mergeTurnArtifacts(final.Artifacts, ch.Artifacts)
				}
				if ch.Text != "" || len(ch.ActionCards) > 0 {
					// 글은 늘 처음부터 다시 오므로 거기서 찾은 카드도 전부다. 덜 온 글에서 잘못 찾은 카드를 남기지 않는다.
					final.ActionCards = proto.MergeActionCardMetadata(final.ActionCards, ch.ActionCards)
				}
				if ch.FollowUp != nil {
					final.FollowUp = ch.FollowUp
				}
				if ch.Elicitations != nil {
					final.Elicitations = ch.Elicitations
				}
				if ch.CompletenessState != 0 {
					final.CompletenessState = ch.CompletenessState
				}
				if ch.HasRemyState {
					final.AwaitingInput = ch.AwaitingInput
				}

				if ch.Type == "data" {
					if ch.Text != "" {
						if strings.HasPrefix(ch.Text, prevText) {
							ch.Delta = ch.Text[len(prevText):]
						} else if ch.Text != prevText {
							ch.Delta = ch.Text
						}
						prevText = ch.Text
						final.Text = ch.Text
					}
					if ch.Thoughts != "" {
						ch.Thoughts, ch.ThoughtsDelta = thoughts.add(ch)
						final.Thoughts = ch.Thoughts
					}
					if ch.TreeCompleted {
						final.TreeCompleted = true
					}
				}

				if onChunk != nil && (ch.Type == "data" || ch.Type == "identifiers" || ch.Type == "end_of_data") {
					if cbErr := onChunk(ch); cbErr != nil {
						return receivedAny, cbErr
					}
				}
			}
		}
	}

	// 첫 gRPC 프레임 수신 전에 HTTP/2 유휴 커넥션 끊김 등으로 조기 EOF가 발생한 경우에만
	// 중복 턴 생성 위험이 없으므로 1회 안전 재시도한다.
	for attempt := 0; attempt < 2; attempt++ {
		receivedAny, runErr := runOnce()
		if runErr == nil {
			return final, nil
		}
		if attempt == 0 && !receivedAny && ctx.Err() == nil && IsStreamEOFError(runErr) {
			fmt.Printf("[robin] ProcessQuery 첫 프레임 수신 전 스트림 조기 종료 (%v) -> 1회 재시도\n", runErr)
			select {
			case <-time.After(250 * time.Millisecond):
				continue
			case <-ctx.Done():
				return final, ctx.Err()
			}
		}
		return final, runErr
	}
	return final, nil
}

func mergeToolActivities(dst, incoming []proto.RemoteToolActivity) []proto.RemoteToolActivity {
	for _, item := range incoming {
		updated := false
		for i := range dst {
			if (item.ID != "" && dst[i].ID == item.ID) || (item.ID == "" && dst[i].Name == item.Name && dst[i].Action == item.Action) {
				if item.Namespace == "" {
					item.Namespace = dst[i].Namespace
				}
				if item.ToolName == "" {
					item.ToolName = dst[i].ToolName
				}
				if dst[i].PolicyBlocked {
					item.PolicyBlocked = true
				}
				dst[i] = item
				updated = true
				break
			}
		}
		if !updated {
			dst = append(dst, item)
		}
	}
	return dst
}

// thoughtTimeline은 스트림에서 두 갈래로 오는 생각을 한 글로 모은다. 모델의 생각은 매번 처음부터 다시 오므로
// 바꿔 끼우고, 태스크의 생각은 한 단계씩 오므로 뒤에 붙인다. 내용으로 어느 쪽인지 짐작하지 않는다.
type thoughtTimeline struct {
	model string
	steps []string
	all   string
}

// add는 이벤트의 생각을 더하고 전체 글과 늘어난 부분을 돌려준다. 앞부분이 바뀌었으면 늘어난 부분은 비어 있다.
func (t *thoughtTimeline) add(ch proto.ChatStreamChunk) (all, delta string) {
	if len(ch.ThoughtSteps) > 0 {
		t.steps = proto.AppendNewSteps(t.steps, ch.ThoughtSteps)
	} else {
		t.model = ch.Thoughts
	}
	all = strings.Join(t.steps, "\n\n")
	if t.model != "" && all != "" {
		all = t.model + "\n\n" + all
	} else if t.model != "" {
		all = t.model
	}
	if strings.HasPrefix(all, t.all) {
		delta = all[len(t.all):]
	}
	t.all = all
	return all, delta
}

func mergeTurnArtifacts(dst, incoming []proto.TurnArtifact) []proto.TurnArtifact {
	for _, item := range incoming {
		updated := false
		for i := range dst {
			if (item.ID != "" && dst[i].ID == item.ID) || (item.ID == "" && item.Title != "" && dst[i].Title == item.Title) {
				if item.Content == "" {
					item.Content = dst[i].Content
				}
				dst[i] = item
				updated = true
				break
			}
		}
		if !updated {
			dst = append(dst, item)
		}
	}
	return dst
}
