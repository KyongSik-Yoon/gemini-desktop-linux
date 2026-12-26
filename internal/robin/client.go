package robin

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/mcp"
	"github.com/sam/gemini-remote-linux/internal/proto"
	"github.com/sam/gemini-remote-linux/internal/scotty"
	"github.com/sam/gemini-remote-linux/internal/tools"
)

const (
	DefaultHost       = "robinfrontend-pa.googleapis.com"
	BundleID          = "com.google.GeminiMacOS"
	AppVersion        = "1.159.5.1849"
	PathRegister      = "/assistant.mobile.robin.notify.GeminiNotifyService/RegisterDevice"
	PathUnregister    = "/assistant.mobile.robin.notify.GeminiNotifyService/UnregisterDevice"
	PathListDevices   = "/assistant.mobile.robin.notify.GeminiNotifyService/ListDevices"
	PathExecuteTools  = "/assistant.mobile.robin.notify.GeminiNotifyService/ExecuteRemoteTools"
	PathPresence      = "/assistant.mobile.robin.RobinService/ReportClientPresence"
)

// ttlCallCache는 단일 값에 대한 짧은 TTL 캐시와 동시 호출(in-flight) 병합을 제공한다.
// 세대 카운터(gen)를 통해 Invalidate() 이후 구세대 in-flight 응답이 캐시를 재오염시키는 것을 방지한다.
type ttlCallCache[T any] struct {
	mu       sync.Mutex
	gen      uint64
	val      T
	hasVal   bool
	cachedAt time.Time
	inFlight *ttlFlight[T]
}

type ttlFlight[T any] struct {
	done chan struct{}
	val  T
	err  error
}

func (tc *ttlCallCache[T]) GetOrDo(ctx context.Context, ttl time.Duration, fn func(context.Context) (T, error)) (T, error) {
	tc.mu.Lock()
	if tc.hasVal && time.Since(tc.cachedAt) < ttl {
		v := tc.val
		tc.mu.Unlock()
		return v, nil
	}
	if fl := tc.inFlight; fl != nil {
		tc.mu.Unlock()
		select {
		case <-fl.done:
			return fl.val, fl.err
		case <-ctx.Done():
			var zero T
			return zero, ctx.Err()
		}
	}
	startGen := tc.gen
	fl := &ttlFlight[T]{done: make(chan struct{})}
	tc.inFlight = fl
	tc.mu.Unlock()

	go func() {
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		val, err := fn(runCtx)

		tc.mu.Lock()
		if err == nil && tc.gen == startGen {
			tc.val = val
			tc.hasVal = true
			tc.cachedAt = time.Now()
		}
		fl.val = val
		fl.err = err
		if tc.inFlight == fl {
			tc.inFlight = nil
		}
		tc.mu.Unlock()
		close(fl.done)
	}()

	select {
	case <-fl.done:
		return fl.val, fl.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

func (tc *ttlCallCache[T]) Invalidate() {
	tc.mu.Lock()
	tc.gen++
	tc.hasVal = false
	tc.cachedAt = time.Time{}
	tc.inFlight = nil
	tc.mu.Unlock()
}

// Client는 robinfrontend-pa.googleapis.com gRPC/HTTP2 클라이언트다.
type Client struct {
	cfg         *config.Config
	authMgr     *auth.Manager
	executor    *tools.Executor
	mcpReg      *mcp.Registry
	h2Client    *http.Client
	httpClient  *http.Client
	imageClient *http.Client
	uploader    *scotty.Uploader
	sessionID   string

	// 테스트 주입용 스트림 엔드포인트·인증·타이밍 오버라이드 (0/빈 값이면 프로덕션 기본값 사용)
	remoteToolEndpoint      string
	accessTokenFn           func(ctx context.Context) (string, error)
	rolloverInterval        time.Duration
	activeTurnRolloverGrace time.Duration
	gracefulCloseTimeout    time.Duration
	gracefulReconnectDelay  time.Duration
	forcedReconnectDelay    time.Duration
	shortStreamThreshold    time.Duration
	proactiveRetryBaseDelay time.Duration
	unaryRetryDelay         time.Duration

	userStatusCache  ttlCallCache[*proto.UserStatusResult]
	userProfileCache ttlCallCache[*UserProfile]
	devicesCache     ttlCallCache[[]proto.RegisteredDeviceSummary]

	revealedMu sync.Mutex
	revealed   map[string]proto.RevealedText // 답 ID별, 카드 내용을 넣은 글
}

func NewClient(cfg *config.Config, authMgr *auth.Manager, executor *tools.Executor, mcpReg *mcp.Registry) *Client {
	tr := &http2.Transport{
		TLSClientConfig: &tls.Config{
			ServerName: DefaultHost,
			NextProtos: []string{"h2"},
			MinVersion: tls.VersionTLS12,
		},
		DialTLSContext: func(ctx context.Context, network, addr string, cfg *tls.Config) (net.Conn, error) {
			d := &tls.Dialer{
				NetDialer: &net.Dialer{
					Timeout:   15 * time.Second,
					KeepAlive: 30 * time.Second,
				},
				Config: cfg,
			}
			return d.DialContext(ctx, network, addr)
		},
		ReadIdleTimeout: 30 * time.Second,
		PingTimeout:     15 * time.Second,
	}
	sharedHTTPTransport := &http.Transport{
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
	return &Client{
		cfg:      cfg,
		authMgr:  authMgr,
		executor: executor,
		mcpReg:   mcpReg,
		h2Client: &http.Client{Transport: tr},
		httpClient: &http.Client{
			Timeout:   10 * time.Second,
			Transport: sharedHTTPTransport,
		},
		imageClient: &http.Client{
			Timeout:       12 * time.Second,
			Transport:     sharedHTTPTransport,
			CheckRedirect: checkGoogleImageRedirect,
		},
		uploader:  scotty.NewUploader(),
		sessionID: newUUID(),
	}
}

func (c *Client) getHTTPClient() *http.Client {
	if c.httpClient != nil {
		return c.httpClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *Client) getImageClient() *http.Client {
	if c.imageClient != nil {
		return c.imageClient
	}
	return &http.Client{
		Timeout:       12 * time.Second,
		CheckRedirect: checkGoogleImageRedirect,
	}
}

func (c *Client) getUploader() *scotty.Uploader {
	if c.uploader != nil {
		return c.uploader
	}
	return scotty.NewUploader()
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (c *Client) locale() string {
	return c.cfg.GetLocale()
}

func (c *Client) timeZone() string {
	return c.cfg.GetTimeZone()
}

func (c *Client) appVersion() string {
	v := c.cfg.GetAppVersion()
	if strings.TrimSpace(v) == "" {
		return AppVersion
	}
	return v
}

func (c *Client) buildMetadata() []byte {
	return proto.EncodeRequestMetadata(c.locale(), c.timeZone(), c.appVersion(), c.sessionID, strings.ToUpper(c.cfg.DeviceID))
}

func isDebugWireEnabled() bool {
	return os.Getenv("GEMINI_DEBUG_WIRE") == "1"
}

// FrameGRPC는 Protobuf 바이트 앞에 5바이트 gRPC Length-Prefixed-Message 헤더를 붙인다.
func FrameGRPC(payload []byte) []byte {
	frame := make([]byte, 5+len(payload))
	frame[0] = 0 // uncompressed
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(payload)))
	copy(frame[5:], payload)
	return frame
}

const maxGRPCFrameSize = 64 * 1024 * 1024

func readLimitedDecompressed(r io.Reader) ([]byte, bool, error) {
	decomp, err := io.ReadAll(io.LimitReader(r, maxGRPCFrameSize+1))
	if err != nil {
		return nil, false, err
	}
	if len(decomp) > maxGRPCFrameSize {
		return nil, true, fmt.Errorf("압축 해제된 gRPC 프레임이 최대 크기(%d바이트)를 초과했습니다", maxGRPCFrameSize)
	}
	return decomp, false, nil
}

// ReadGRPCFrame은 io.Reader에서 단일 gRPC 프레임을 읽고 압축(flag=1) 시 자동 해제한다.
func ReadGRPCFrame(r io.Reader) ([]byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(hdr[1:5])
	if length > maxGRPCFrameSize {
		return nil, fmt.Errorf("비정상적으로 큰 gRPC 프레임 길이: %d", length)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	if hdr[0] == 1 {
		if gr, err := gzip.NewReader(bytes.NewReader(buf)); err == nil {
			defer gr.Close()
			if decomp, tooLarge, err := readLimitedDecompressed(gr); err == nil {
				return decomp, nil
			} else if tooLarge {
				return nil, err
			}
		}
		if zr, err := zlib.NewReader(bytes.NewReader(buf)); err == nil {
			defer zr.Close()
			if decomp, tooLarge, err := readLimitedDecompressed(zr); err == nil {
				return decomp, nil
			} else if tooLarge {
				return nil, err
			}
		}
		fr := flate.NewReader(bytes.NewReader(buf))
		defer fr.Close()
		if decomp, tooLarge, err := readLimitedDecompressed(fr); err == nil {
			return decomp, nil
		} else if tooLarge {
			return nil, err
		}
		if isDebugWireEnabled() {
			return nil, fmt.Errorf("압축된 gRPC 프레임 해제 실패 (len=%d, hex=%x)", len(buf), buf)
		}
		return nil, fmt.Errorf("압축된 gRPC 프레임 해제 실패 (len=%d)", len(buf))
	} else if hdr[0] != 0 {
		return nil, fmt.Errorf("알 수 없는 gRPC 프레임 플래그: %d", hdr[0])
	}
	return buf, nil
}

type grpcStatusError struct {
	prefix       string
	status       string
	message      string
	rawMsg       string
	robinCode    int32
	robinMessage string
}

func IsPermanentError(err error) bool {
	if err == nil {
		return false
	}
	var gerr *grpcStatusError
	if errors.As(err, &gerr) {
		switch gerr.status {
		case "3", "5", "7", "9", "12", "16":
			return true
		default:
			return false
		}
	}
	lower := strings.ToLower(err.Error())
	for _, marker := range []string{"not found", "status=5", "http 404", "permission denied", "status=7", "http 403", "unauthenticated", "status=16", "http 401", "invalid argument", "status=3", "http 400", "failed precondition", "status=9", "unimplemented", "status=12"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// IsNotFoundError는 서버가 그런 것이 없다고 답한 오류인지 알려 준다.
func IsNotFoundError(err error) bool {
	var gerr *grpcStatusError
	if errors.As(err, &gerr) {
		return gerr.status == "5"
	}
	return err != nil && strings.Contains(err.Error(), "status=5")
}

func (e *grpcStatusError) Error() string {
	prefix := e.prefix
	if prefix == "" {
		prefix = "gRPC 오류"
	}
	if e.robinCode != 0 {
		msg := e.robinMessage
		if msg == "" {
			msg = e.message
		}
		if msg == "" {
			return fmt.Sprintf("%s (status=%s, code=%d)", prefix, e.status, e.robinCode)
		}
		return fmt.Sprintf("%s (status=%s, code=%d, msg=%s)", prefix, e.status, e.robinCode, msg)
	}
	if e.message == "" {
		return fmt.Sprintf("%s (status=%s)", prefix, e.status)
	}
	return fmt.Sprintf("%s (status=%s, msg=%s)", prefix, e.status, e.message)
}

func (e *grpcStatusError) isTransient() bool {
	switch e.status {
	case "4", "14": // DEADLINE_EXCEEDED, UNAVAILABLE
		return true
	case "13": // INTERNAL: 백엔드 내부 의존 RPC 타임아웃/일시 장애
		lower := strings.ToLower(e.rawMsg)
		return strings.Contains(lower, "deadline_exceeded") ||
			strings.Contains(lower, "dependency rpc failed") ||
			strings.Contains(lower, "temporarily unavailable") ||
			strings.Contains(lower, "unavailable")
	default:
		return false
	}
}

func newGRPCStatusErrorWithDetails(prefix, grpcStatus, grpcMsg, statusDetailsBin string) *grpcStatusError {
	decoded := grpcMsg
	if unescaped, err := url.PathUnescape(grpcMsg); err == nil {
		decoded = unescaped
	}
	if os.Getenv("GEMINI_DEBUG_WIRE") == "1" && decoded != "" {
		fmt.Fprintf(os.Stderr, "[robin-wire] raw grpc-message (status=%s): %s\n", grpcStatus, decoded)
	}
	gerr := &grpcStatusError{
		prefix:  prefix,
		status:  grpcStatus,
		message: sanitizeGRPCMessage(decoded),
		rawMsg:  decoded,
	}
	if trimmed := strings.TrimSpace(statusDetailsBin); trimmed != "" {
		raw, err := base64.RawStdEncoding.DecodeString(trimmed)
		if err != nil {
			raw, err = base64.StdEncoding.DecodeString(trimmed)
		}
		if err == nil {
			if detail, ok := proto.DecodeGRPCStatusDetails(raw); ok {
				gerr.robinCode = detail.Code
				gerr.robinMessage = sanitizeGRPCMessage(detail.Message)
			}
		}
	}
	return gerr
}

func newGRPCStatusError(prefix, grpcStatus, grpcMsg string) *grpcStatusError {
	return newGRPCStatusErrorWithDetails(prefix, grpcStatus, grpcMsg, "")
}

func IsTermsOfServiceRequired(err error) bool {
	var gerr *grpcStatusError
	if !errors.As(err, &gerr) {
		return false
	}
	return gerr.robinCode == RobinStatusCodeTosRequired ||
		(gerr.status == "9" && strings.Contains(strings.ToLower(gerr.rawMsg), "terms of service"))
}

func isTransientGRPCError(err error) bool {
	var gerr *grpcStatusError
	return errors.As(err, &gerr) && gerr.isTransient()
}

func isIdempotentReadRPC(rpcPath string) bool {
	switch rpcPath {
	case PathListConversations,
		PathListConversationTurns,
		PathGetConversationTurn,
		PathSearchConversations,
		PathListBots,
		PathGetUserStatus,
		PathListDevices,
		PathListGeminiNotebooks,
		PathListRemySchedules,
		PathListRecommendedSchedules,
		PathListGeminiAppArtifacts,
		PathGetUsageInfo,
		PathListSkills,
		PathCheckGeminiQuota,
		PathListImports:
		return true
	default:
		return false
	}
}

// sanitizeGRPCMessage는 percent-decoding된 gRPC 오류 문자열에서 Java 스택 트레이스와
// 내부 RPC 채널 디버그 덤프를 걷어내고 사용자/로그가 읽기 쉬운 한 줄 요약으로 정리한다.
func sanitizeGRPCMessage(decoded string) string {
	s := strings.TrimSpace(strings.ReplaceAll(decoded, "\r\n", "\n"))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "\n") {
		lines := strings.Split(s, "\n")
		var headline, cause string
		for _, rawLine := range lines {
			line := strings.TrimSpace(rawLine)
			if line == "" {
				continue
			}
			if headline == "" {
				headline = trimRPCDebugDetails(simplifyJavaExceptionLine(line))
				continue
			}
			if strings.HasPrefix(line, "Caused by:") {
				c := strings.TrimSpace(strings.TrimPrefix(line, "Caused by:"))
				c = trimRPCDebugDetails(simplifyJavaExceptionLine(c))
				if c != "" {
					cause = c
				}
			}
		}
		if headline != "" {
			if cause != "" && !strings.Contains(headline, cause) {
				s = headline + ": " + cause
			} else {
				s = headline
			}
		}
	} else {
		s = trimRPCDebugDetails(simplifyJavaExceptionLine(s))
	}
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	const maxRunes = 220
	if len(runes) > maxRunes {
		s = strings.TrimSpace(string(runes[:maxRunes])) + "…"
	}
	return s
}

func simplifyJavaExceptionLine(line string) string {
	idx := strings.Index(line, ":")
	if idx <= 0 {
		return line
	}
	head := strings.TrimSpace(line[:idx])
	rest := strings.TrimSpace(line[idx+1:])
	if rest == "" {
		return line
	}
	// com.google.assistant.boq...BardStatusException: Dependency RPC failed -> Dependency RPC failed
	if !strings.ContainsAny(head, " \t") && strings.Count(head, ".") >= 2 {
		return rest
	}
	return line
}

func trimRPCDebugDetails(s string) string {
	if !strings.Contains(s, ";") {
		return s
	}
	parts := strings.Split(s, ";")
	kept := make([]string, 0, len(parts))
	for _, rawPart := range parts {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		// Google RpcNetChannel 내부 진단 필드(Channel_..., StartTimeMs=..., ReqID=..., Server=...)부터는 제외한다.
		if strings.HasPrefix(part, "Channel_") || strings.Contains(part, "=") || strings.Contains(part, "{") {
			break
		}
		kept = append(kept, part)
	}
	if len(kept) == 0 {
		return strings.TrimSpace(parts[0])
	}
	return strings.Join(kept, "; ")
}

// invokeUnary는 HTTP/2 gRPC Unary 호출을 수행하고 gRPC 미지원 응답 시 OnePlatform HTTP/Protobuf(/$rpc/...)로 폴백한다.
// 서버가 401 또는 gRPC UNAUTHENTICATED(16)를 반환하면 OAuth 토큰을 강제 갱신해 1회 재시도한다.
// 멱등 읽기 RPC에서 일시적 백엔드 오류(DEADLINE_EXCEEDED/UNAVAILABLE/의존 RPC 타임아웃)가 발생하면 짧은 백오프 후 1회 재시도한다.
func (c *Client) invokeUnary(ctx context.Context, rpcPath string, reqPayload []byte) ([]byte, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	token, err := c.authMgr.AccessToken(ctx)
	if err != nil {
		return nil, err
	}
	body, unauth, err := c.invokeUnaryOnce(ctx, rpcPath, reqPayload, token)
	if err != nil && unauth {
		if refreshed, rerr := c.authMgr.ForceRefresh(ctx); rerr == nil && refreshed != "" {
			token = refreshed
			body, _, err = c.invokeUnaryOnce(ctx, rpcPath, reqPayload, token)
		}
	}
	if err != nil && isTransientGRPCError(err) && isIdempotentReadRPC(rpcPath) {
		delay := c.unaryRetryDelay
		if delay == 0 {
			delay = 300 * time.Millisecond
		} else if delay < 0 {
			delay = 0
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return nil, err
			}
		} else if ctx.Err() != nil {
			return nil, err
		}
		if retryBody, retryUnauth, retryErr := c.invokeUnaryOnce(ctx, rpcPath, reqPayload, token); retryErr == nil {
			return retryBody, nil
		} else if retryUnauth {
			if refreshed, rerr := c.authMgr.ForceRefresh(ctx); rerr == nil && refreshed != "" {
				if retryBody2, _, retryErr2 := c.invokeUnaryOnce(ctx, rpcPath, reqPayload, refreshed); retryErr2 == nil {
					return retryBody2, nil
				} else {
					err = retryErr2
				}
			} else {
				err = retryErr
			}
		} else {
			err = retryErr
		}
	}
	return body, err
}

func shouldFallbackToOnePlatform(statusCode int, contentType string) bool {
	switch statusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnsupportedMediaType, http.StatusNotImplemented:
		return true
	case http.StatusOK:
		return !strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "application/grpc")
	default:
		return false
	}
}

func (c *Client) invokeUnaryOnce(ctx context.Context, rpcPath string, reqPayload []byte, token string) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	lang := c.locale()

	// 1차 시도: 표준 HTTP/2 gRPC 프레이밍
	grpcURL := "https://" + DefaultHost + rpcPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, grpcURL, bytes.NewReader(FrameGRPC(reqPayload)))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Ios-Bundle-Identifier", BundleID)
	req.Header.Set("Accept-Language", lang)
	req.Header.Set("User-Agent", "grpc-c++/1.62.0 grpc-objc/1.62.0")

	resp, err := c.h2Client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("gRPC 호출 실패 (%s): %w", rpcPath, err)
	}
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, true, fmt.Errorf("gRPC 인증 오류 (HTTP 401)")
	}
	if resp.StatusCode == http.StatusOK && strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "application/grpc") {
		msg, rerr := ReadGRPCFrame(resp.Body)
		// HTTP/2 트레일러를 확실히 수신하기 위해 EOF까지 잔여 바이트를 소진한다.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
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
		resp.Body.Close()
		if rerr == nil && (grpcStatus == "" || grpcStatus == "0") {
			return msg, false, nil
		}
		if grpcStatus != "" && grpcStatus != "0" {
			return nil, grpcStatus == "16", newGRPCStatusErrorWithDetails("gRPC 오류", grpcStatus, grpcMsg, grpcDetails)
		}
		return nil, false, fmt.Errorf("gRPC 응답 프레임 읽기 실패 (%s): %w", rpcPath, rerr)
	}

	rawErrBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if !shouldFallbackToOnePlatform(resp.StatusCode, ct) {
		return nil, false, fmt.Errorf("gRPC 호출 실패 (%s, HTTP %d): %s", rpcPath, resp.StatusCode, string(rawErrBody))
	}

	if err := ctx.Err(); err != nil {
		return nil, false, err
	}

	// 2차 폴백: Google OnePlatform `/$rpc/...` (application/x-protobuf)
	fallbackURL := "https://" + DefaultHost + "/$rpc" + rpcPath
	fbReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fallbackURL, bytes.NewReader(reqPayload))
	if err != nil {
		return nil, false, err
	}
	fbReq.Header.Set("Content-Type", "application/x-protobuf")
	fbReq.Header.Set("Accept", "application/x-protobuf")
	fbReq.Header.Set("Authorization", "Bearer "+token)
	fbReq.Header.Set("X-Ios-Bundle-Identifier", BundleID)
	fbReq.Header.Set("Accept-Language", lang)

	fbResp, err := c.h2Client.Do(fbReq)
	if err != nil {
		return nil, false, fmt.Errorf("gRPC 및 OnePlatform 호출 실패 (%s): %w", rpcPath, err)
	}
	defer fbResp.Body.Close()
	body, _ := io.ReadAll(fbResp.Body)
	if fbResp.StatusCode == http.StatusUnauthorized {
		return nil, true, fmt.Errorf("RPC %s 인증 실패 (HTTP 401): %s", rpcPath, string(body))
	}
	if fbResp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("RPC %s 실패 (HTTP %d): %s", rpcPath, fbResp.StatusCode, string(body))
	}
	return body, false, nil
}

// RegisterDevice는 현재 리눅스 머신과 도구 스키마, 연결 폴더, 부트스트랩 파일, MCP 서버를 등록한다.
func (c *Client) RegisterDevice(ctx context.Context) (*proto.RegisterDeviceResult, error) {
	bootstrapMap := c.cfg.CollectBootstrapFiles()
	var protoBootstrap []proto.BootstrapFileInfo
	for filename, content := range bootstrapMap {
		protoBootstrap = append(protoBootstrap, proto.BootstrapFileInfo{
			Filename:         filename,
			LastModifiedTime: time.Now().UTC(),
			Content:          string(content),
		})
	}

	var bundledMcp []proto.BundledMcpServerInfo
	if c.mcpReg != nil {
		for _, srv := range c.mcpReg.BundledServers() {
			bundledMcp = append(bundledMcp, proto.BundledMcpServerInfo{
				ServerID: srv.ServerID,
				Enabled:  srv.Enabled,
			})
		}
	}
	if len(bundledMcp) == 0 {
		for _, sc := range c.cfg.CloneMCPServers() {
			bundledMcp = append(bundledMcp, proto.BundledMcpServerInfo{
				ServerID: sc.ServerID,
				Enabled:  sc.Enabled,
			})
		}
	}

	var toolDecls []proto.FunctionDecl
	var skillDecls []proto.SkillDeclarationInfo
	computerUse := false
	if c.executor != nil {
		guard := c.executor.ComputerUse()
		if c.cfg.GetComputerUse().Enabled {
			// 계정에 새로 열렸거나 닫혔는지 등록할 때마다 확인한다. 실패하면 마지막으로 안 값을 쓴다.
			statusCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = c.GetUserStatus(statusCtx)
			cancel()
		}
		computerUse = guard.Advertise()
		toolDecls = c.executor.Declarations()
		skillDecls = c.executor.CollectSkillDeclarations()
	}

	desktopInfo := proto.EncodeDesktopDeviceInfo(proto.DesktopDeviceParams{
		DeviceID:          strings.ToUpper(c.cfg.DeviceID),
		DeviceName:        c.cfg.DeviceName,
		ToolDeclarations:  toolDecls,
		ConnectedFolders:  c.cfg.CloneConnectedFolders(),
		BootstrapFiles:    protoBootstrap,
		BundledMcp:        bundledMcp,
		SkillDeclarations: skillDecls,
		ComputerUse:       computerUse,
	})

	reqBytes := proto.EncodeRegisterDeviceRequest(c.buildMetadata(), c.appVersion(), desktopInfo)
	respBytes, err := c.invokeUnary(ctx, PathRegister, reqBytes)
	if err != nil {
		return nil, err
	}
	c.devicesCache.Invalidate()
	return proto.DecodeRegisterDeviceResponse(respBytes)
}

// InvalidateDevicesCache는 기기 목록 TTL 캐시를 즉시 무효화한다.
func (c *Client) InvalidateDevicesCache() {
	c.devicesCache.Invalidate()
}

// UnregisterDevice는 기기 등록을 해제한다.
func (c *Client) UnregisterDevice(ctx context.Context) error {
	reqBytes := proto.EncodeUnregisterDeviceRequest(c.buildMetadata(), strings.ToUpper(c.cfg.DeviceID))
	_, err := c.invokeUnary(ctx, PathUnregister, reqBytes)
	if err == nil {
		c.devicesCache.Invalidate()
	}
	return err
}

// ListDevices는 현재 계정에 등록된 원격 데스크톱 기기 목록을 조회한다(60초 TTL 캐시 및 동시 호출 병합).
func (c *Client) ListDevices(ctx context.Context) ([]proto.RegisteredDeviceSummary, error) {
	devs, err := c.devicesCache.GetOrDo(ctx, 60*time.Second, func(ctx context.Context) ([]proto.RegisteredDeviceSummary, error) {
		reqBytes := proto.EncodeListDevicesRequest(c.buildMetadata())
		respBytes, err := c.invokeUnary(ctx, PathListDevices, reqBytes)
		if err != nil {
			return nil, err
		}
		return proto.DecodeListDevicesResponse(respBytes)
	})
	if err != nil {
		return nil, err
	}
	out := make([]proto.RegisteredDeviceSummary, len(devs))
	copy(out, devs)
	return out, nil
}

// ReportClientPresence는 기기의 온라인 활성 상태를 보고한다.
func (c *Client) ReportClientPresence(ctx context.Context) error {
	reqBytes := proto.EncodeReportClientPresenceRequest(c.buildMetadata(), "")
	_, err := c.invokeUnary(ctx, PathPresence, reqBytes)
	return err
}

// ToolExecEvent는 로컬 데몬이 원격 도구 호출을 수행할 때 방출하는 실시간 이벤트다.
type ToolExecEvent struct {
	SessionID     string `json:"session_id"`
	CallID        string `json:"call_id,omitempty"`
	ToolName      string `json:"tool_name"`
	ArgsBrief     string `json:"args_brief,omitempty"`
	Phase         string `json:"phase"` // session_connected, started, finished, error, session_ended
	Error         string `json:"error,omitempty"`
	DurationMs    int64  `json:"duration_ms,omitempty"`
	TimestampUnix int64  `json:"timestamp_unix"`
}

// SessionHooks는 원격 도구 세션 상태 변화를 데몬에 알리기 위한 선택적 콜백 집합이다.
type SessionHooks struct {
	OnToolCallStart func()
	OnToolCallEnd   func()
	OnIdle          func(idle bool)
	OnToolEvent     func(ToolExecEvent)
	// OnTurnEndedEarly는 도구 호출에 답하기도 전에 턴이 끝났을 때 불린다. 사용자가 답을 멈춘 때다.
	OnTurnEndedEarly func()
	// RefreshCh에 신호가 도착하면 현재 스트림이 완전 유휴 상태일 때만 정상 종료 후 재연결한다.
	RefreshCh <-chan struct{}
	// Proactive가 true이면 ProcessQuery 직후 선제 연결에서 초기 세션 미등록(NoActiveSession/NOT_FOUND) 시 짧게 재시도한다.
	Proactive bool
}

// ToolCount는 현재 등록된 데스크톱 도구 개수를 반환한다.
func (c *Client) ToolCount() int {
	if c.executor == nil {
		return 0
	}
	return len(c.executor.Declarations())
}

func summarizeToolArgs(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	if srv, ok := args["ServerName"]; ok {
		s := strings.TrimSpace(fmt.Sprintf("%v", srv))
		if tool, ok2 := args["ToolName"]; ok2 {
			t := strings.TrimSpace(fmt.Sprintf("%v", tool))
			if s != "" && t != "" {
				return s + "/" + t
			}
		}
	}
	for _, key := range []string{"intent", "TargetFile", "AbsolutePath", "FilePath", "DirectoryPath", "SearchPath", "command", "CommandLine", "path", "directory", "Query", "query", "pattern", "ToolName", "name"} {
		if v, ok := args[key]; ok {
			s := strings.TrimSpace(fmt.Sprintf("%v", v))
			if s != "" {
				runes := []rune(s)
				if len(runes) > 80 {
					s = string(runes[:80]) + "..."
				}
				return s
			}
		}
	}
	return ""
}

// ExecuteRemoteToolsSession은 WakeUpEvent 수신 시 양방향 gRPC 스트림을 열어 도구 호출을 처리하고,
// 멀티턴 대화를 위해 서버가 활성 세션을 유지하는 동안 스트림을 자동 갱신한다.
func (c *Client) ExecuteRemoteToolsSession(ctx context.Context, sessionRoutingKey, routingToken string) error {
	return c.ExecuteRemoteToolsSessionWithHooks(ctx, sessionRoutingKey, routingToken, SessionHooks{})
}

const (
	defaultRolloverInterval        = 240 * time.Second
	defaultActiveTurnRolloverGrace = 60 * time.Second
	defaultGracefulCloseTimeout    = 1500 * time.Millisecond
	defaultGracefulReconnectDelay  = 150 * time.Millisecond
	defaultForcedReconnectDelay    = 1500 * time.Millisecond
	defaultShortStreamThreshold    = 5 * time.Second
	defaultProactiveRetryBaseDelay = 150 * time.Millisecond
)

func isParallelSafeReadOnlyTool(name string) bool {
	switch strings.TrimPrefix(name, "client:") {
	case "read_file", "view_file", "list_directory", "list_dir", "find_by_name",
		"grep_search", "find_folders", "list_skills", "ReadSkill", "list_mcp":
		return true
	default:
		return false
	}
}

func canParallelizeToolBatch(calls []proto.RemoteFunctionCall) bool {
	if len(calls) <= 1 {
		return false
	}
	for _, fc := range calls {
		if !isParallelSafeReadOnlyTool(fc.Name) && !tools.IsLocalAgentDelegateCall(fc.Name, fc.Args) {
			return false
		}
	}
	return true
}

func (c *Client) streamRolloverInterval() time.Duration {
	if c.rolloverInterval > 0 {
		return c.rolloverInterval
	}
	return defaultRolloverInterval
}

func (c *Client) streamActiveTurnRolloverGrace() time.Duration {
	if c.activeTurnRolloverGrace > 0 {
		return c.activeTurnRolloverGrace
	}
	return defaultActiveTurnRolloverGrace
}

func (c *Client) streamGracefulCloseTimeout() time.Duration {
	if c.gracefulCloseTimeout > 0 {
		return c.gracefulCloseTimeout
	}
	return defaultGracefulCloseTimeout
}

func (c *Client) streamGracefulReconnectDelay() time.Duration {
	if c.gracefulReconnectDelay > 0 {
		return c.gracefulReconnectDelay
	}
	return defaultGracefulReconnectDelay
}

func (c *Client) streamForcedReconnectDelay() time.Duration {
	if c.forcedReconnectDelay > 0 {
		return c.forcedReconnectDelay
	}
	return defaultForcedReconnectDelay
}

func (c *Client) streamShortStreamThreshold() time.Duration {
	if c.shortStreamThreshold > 0 {
		return c.shortStreamThreshold
	}
	return defaultShortStreamThreshold
}

func (c *Client) streamProactiveRetryBaseDelay() time.Duration {
	if c.proactiveRetryBaseDelay > 0 {
		return c.proactiveRetryBaseDelay
	}
	return defaultProactiveRetryBaseDelay
}

func (c *Client) remoteToolsURL() string {
	if c.remoteToolEndpoint != "" {
		return c.remoteToolEndpoint
	}
	return "https://" + DefaultHost + PathExecuteTools
}

func (c *Client) getAccessToken(ctx context.Context) (string, error) {
	if c.accessTokenFn != nil {
		return c.accessTokenFn(ctx)
	}
	return c.authMgr.AccessToken(ctx)
}

// ExecuteRemoteToolsSessionWithHooks는 상태 추적 훅과 함께 양방향 gRPC 원격 도구 세션을 실행한다.
func (c *Client) ExecuteRemoteToolsSessionWithHooks(ctx context.Context, sessionRoutingKey, routingToken string, hooks SessionHooks) error {
	const (
		maxErrorRetries            = 3
		maxProactiveConnectRetries = 5
		maxIdleRenewals            = 15 // 유휴 스트림 최대 갱신 횟수 (약 60분, 이후에는 ClientSync 힌트나 WakeUp으로 재진입)
	)
	errorAttempt := 0
	proactiveAttempt := 0
	idleRenewals := 0
	everHadHealthy := false
	everHadToolCalls := false
	currentToken := routingToken
	var carried []proto.RemoteFunctionCall // 닫는 중인 스트림에 도착해 다음 스트림에서 처리할 호출

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		res := c.runSingleRemoteToolStream(ctx, sessionRoutingKey, currentToken, hooks, carried...)
		carried = res.unanswered
		if ctx.Err() != nil {
			return nil
		}
		if res.hadHealthyActivity {
			everHadHealthy = true
		}
		if res.hadToolCalls {
			everHadToolCalls = true
			idleRenewals = 0
		}

		switch res.outcome {
		case streamNoActiveSession:
			if hooks.Proactive && !everHadHealthy && !everHadToolCalls && proactiveAttempt < maxProactiveConnectRetries {
				shift := proactiveAttempt
				if shift > 3 {
					shift = 3
				}
				waitDelay := c.streamProactiveRetryBaseDelay() << shift
				proactiveAttempt++
				fmt.Printf("[robin] 선제 로컬 세션 아직 미등록 -> %v 후 재연결 시도 (%d/%d, routing_key=%s)\n",
					waitDelay, proactiveAttempt, maxProactiveConnectRetries, sessionRoutingKey)
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(waitDelay):
				}
				continue
			}
			fmt.Printf("[robin] 서버 활성 세션 종료 확인 -> 세션 루프 종료 (routing_key=%s)\n", sessionRoutingKey)
			return nil
		case streamRenewAcrossTurns:
			errorAttempt = 0
			proactiveAttempt = 0
			if !res.hadToolCalls && !res.fromHintRefresh {
				idleRenewals++
				if idleRenewals > maxIdleRenewals {
					fmt.Printf("[robin] 장시간 유휴 세션 대기 종료 -> 다음 신호 대기 (routing_key=%s)\n", sessionRoutingKey)
					return nil
				}
			}
			if hooks.OnIdle != nil {
				hooks.OnIdle(true)
			}
			// 서버가 정상 EOF로 닫지 못했거나 초단기 스트림이 연달아 종료된 경우 충분한 재연결 간격을 확보해
			// 서버 측 이전 스트림 정리(unregister)와 새 스트림 등록 경합을 방지한다.
			waitDelay := c.streamGracefulReconnectDelay()
			if !res.gracefulEOF || res.duration < c.streamShortStreamThreshold() {
				if forced := c.streamForcedReconnectDelay(); forced > waitDelay {
					waitDelay = forced
				}
			}
			fmt.Printf("[robin] 멀티턴 세션 유지를 위해 스트림 재연결 대기 (routing_key=%s, idle=%d/%d, graceful_eof=%v, wait=%v)\n",
				sessionRoutingKey, idleRenewals, maxIdleRenewals, res.gracefulEOF, waitDelay)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(waitDelay):
			}
			continue
		default:
			if res.grpcStatus == "5" { // NOT_FOUND: 서버 세션 만료 또는 선제 연결 직후 미등록
				if hooks.Proactive && !everHadHealthy && !everHadToolCalls && proactiveAttempt < maxProactiveConnectRetries {
					shift := proactiveAttempt
					if shift > 3 {
						shift = 3
					}
					waitDelay := c.streamProactiveRetryBaseDelay() << shift
					proactiveAttempt++
					fmt.Printf("[robin] 선제 로컬 세션 NOT_FOUND -> %v 후 재연결 시도 (%d/%d, routing_key=%s)\n",
						waitDelay, proactiveAttempt, maxProactiveConnectRetries, sessionRoutingKey)
					select {
					case <-ctx.Done():
						return nil
					case <-time.After(waitDelay):
					}
					continue
				}
				fmt.Printf("[robin] 서버 세션 만료(NOT_FOUND) -> 세션 루프 종료 (routing_key=%s)\n", sessionRoutingKey)
				return nil
			}
			if res.grpcStatus == "8" && currentToken != "" { // RESOURCE_EXHAUSTED: routing_token 폐기 후 재시도
				fmt.Printf("[robin] RESOURCE_EXHAUSTED 수신 -> routing_token 제외 후 재연결 (routing_key=%s)\n", sessionRoutingKey)
				currentToken = ""
			}
			errorAttempt++
			if errorAttempt > maxErrorRetries {
				return fmt.Errorf("최대 재연결 횟수(%d) 초과 (마지막 오류: %w)", maxErrorRetries, res.err)
			}
			backoff := time.Duration(800*(1<<(errorAttempt-1))) * time.Millisecond
			fmt.Printf("[robin] 스트림 오류(%v), %v 후 재연결 시도 (%d/%d)\n", res.err, backoff, errorAttempt, maxErrorRetries)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
		}
	}
}

type streamOutcome int

const (
	streamError streamOutcome = iota
	streamRenewAcrossTurns
	streamNoActiveSession
)

type streamResult struct {
	outcome            streamOutcome
	hadHealthyActivity bool
	hadToolCalls       bool
	grpcStatus         string
	gracefulEOF        bool
	fromHintRefresh    bool
	duration           time.Duration
	err                error
	unanswered         []proto.RemoteFunctionCall // 받았지만 실행하지 않은 호출
}

// onlyLocalAgentCalls는 이 프레임이 로컬 도우미를 부르는 호출로만 되어 있는지 알려 준다.
func onlyLocalAgentCalls(calls []proto.RemoteFunctionCall) bool {
	for _, fc := range calls {
		if !tools.IsLocalAgentDelegateCall(fc.Name, fc.Args) {
			return false
		}
	}
	return len(calls) > 0
}

// runSingleRemoteToolStream은 스트림 하나를 열어 끝날 때까지 도구 호출을 처리한다.
// carried는 앞 스트림이 닫히는 동안 도착한 호출이다. 서버는 같은 호출을 다시 보내지 않고 답이 없으면 빈 답으로
// 턴을 끝내므로, 연결되자마자 이 스트림에서 실행하고 답한다.
func (c *Client) runSingleRemoteToolStream(ctx context.Context, sessionRoutingKey, routingToken string, hooks SessionHooks, carried ...proto.RemoteFunctionCall) streamResult {
	streamStartedAt := time.Now()
	hadHealthyActivity := false
	makeRes := func(outcome streamOutcome, hadToolCalls bool, grpcStatus string, gracefulEOF, fromHintRefresh bool, err error) streamResult {
		return streamResult{
			outcome:            outcome,
			hadHealthyActivity: hadHealthyActivity,
			hadToolCalls:       hadToolCalls,
			grpcStatus:         grpcStatus,
			gracefulEOF:        gracefulEOF,
			fromHintRefresh:    fromHintRefresh,
			duration:           time.Since(streamStartedAt),
			err:                err,
			unanswered:         carried,
		}
	}

	token, err := c.getAccessToken(ctx)
	if err != nil {
		return makeRes(streamError, false, "", false, false, err)
	}

	pr, pw := io.Pipe()
	var writeMu sync.Mutex
	var closeWriteOnce sync.Once
	closeReqWrite := func() {
		closeWriteOnce.Do(func() {
			_ = pw.Close()
		})
	}
	sendFrame := func(payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err := pw.Write(FrameGRPC(payload))
		return err
	}

	grpcURL := c.remoteToolsURL()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, grpcURL, pr)
	if err != nil {
		closeReqWrite()
		return makeRes(streamError, false, "", false, false, err)
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Ios-Bundle-Identifier", BundleID)
	req.Header.Set("Accept-Language", c.locale())
	req.Header.Set("User-Agent", "grpc-c++/1.62.0 grpc-objc/1.62.0")

	// 첫 메시지(RemoteToolConnectRequest)를 비동기로 즉시 전송
	errCh := make(chan error, 1)
	go func() {
		connMsg := proto.EncodeRemoteToolConnectRequest(
			c.buildMetadata(),
			sessionRoutingKey,
			strings.ToUpper(c.cfg.DeviceID),
			routingToken,
		)
		if werr := sendFrame(connMsg); werr != nil {
			errCh <- fmt.Errorf("RemoteToolConnectRequest 전송 실패: %w", werr)
		}
	}()

	resp, err := c.h2Client.Do(req)
	if err != nil {
		closeReqWrite()
		return makeRes(streamError, false, "", false, false, fmt.Errorf("ExecuteRemoteTools 스트림 연결 실패: %w", err))
	}
	var closeBodyOnce sync.Once
	closeRespBody := func() {
		closeBodyOnce.Do(func() {
			_ = resp.Body.Close()
		})
	}
	// LIFO 순서로 요청 스트림 half-close(closeReqWrite)가 응답 스트림 종료(closeRespBody)보다 먼저 실행된다.
	defer closeRespBody()
	defer closeReqWrite()

	if resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if c.authMgr != nil {
			_, _ = c.authMgr.ForceRefresh(ctx)
		}
		return makeRes(streamError, false, "16", false, false, fmt.Errorf("ExecuteRemoteTools HTTP 401 (토큰 갱신 후 재시도)"))
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return makeRes(streamError, false, "", false, false, fmt.Errorf("ExecuteRemoteTools HTTP %d: %s", resp.StatusCode, string(body)))
	}

	hadToolCalls := false

	// macOS Gemini.app 동일 사양: 240초(4분) 선제적 스트림 롤오버 워치독
	// 단, 도구 실행 중이거나 도구 호출 이후 SessionComplete 대기 중인 활성 턴에서는 즉시 끊지 않고 지연한다.
	var stateMu sync.Mutex
	openCalls := 0  // 아직 답을 다 보내지 못한 도구 호출 프레임 수
	unanswered := 0 // 그중 답을 보내기 시작하지도 않은 수
	turnActive := false
	closingForRenew := false
	closedByHintRefresh := false
	rolloverDeferred := false
	var graceTimer *time.Timer
	var drainTimer *time.Timer

	stopTimers := func() {
		stateMu.Lock()
		if graceTimer != nil {
			graceTimer.Stop()
			graceTimer = nil
		}
		if drainTimer != nil {
			drainTimer.Stop()
			drainTimer = nil
		}
		stateMu.Unlock()
	}
	defer stopTimers()

	startDeferredGraceLocked := func() {
		if graceTimer != nil || closingForRenew {
			return
		}
		grace := c.streamActiveTurnRolloverGrace()
		graceTimer = time.AfterFunc(grace, func() {
			stateMu.Lock()
			if closingForRenew || openCalls > 0 || !rolloverDeferred {
				stateMu.Unlock()
				return
			}
			closingForRenew = true
			graceTimer = nil
			drainTimer = time.AfterFunc(c.streamGracefulCloseTimeout(), closeRespBody)
			stateMu.Unlock()
			fmt.Printf("[robin] 지연된 롤오버 유예 시간(%v) 초과 -> 스트림 정상 종료 후 갱신 (routing_key=%s)\n", grace, sessionRoutingKey)
			closeReqWrite()
		})
	}

	rolloverInterval := c.streamRolloverInterval()
	rolloverTimer := time.AfterFunc(rolloverInterval, func() {
		stateMu.Lock()
		if closingForRenew {
			stateMu.Unlock()
			return
		}
		if openCalls > 0 {
			rolloverDeferred = true
			stateMu.Unlock()
			fmt.Printf("[robin] 240초 롤오버 지연 -> 도구 실행 완료 대기 (routing_key=%s)\n", sessionRoutingKey)
			return
		}
		if turnActive {
			rolloverDeferred = true
			startDeferredGraceLocked()
			stateMu.Unlock()
			fmt.Printf("[robin] 240초 롤오버 지연 -> 진행 중인 턴 완료(SessionComplete) 대기 (routing_key=%s)\n", sessionRoutingKey)
			return
		}
		closingForRenew = true
		drainTimer = time.AfterFunc(c.streamGracefulCloseTimeout(), closeRespBody)
		stateMu.Unlock()
		fmt.Printf("[robin] 240초 선제적 스트림 롤오버 워치독 작동 -> 스트림 정상 종료 후 갱신 (routing_key=%s)\n", sessionRoutingKey)
		closeReqWrite()
	})
	defer rolloverTimer.Stop()

	streamDone := make(chan struct{})
	defer close(streamDone)
	if hooks.RefreshCh != nil {
		go func() {
			for {
				select {
				case <-streamDone:
					return
				case <-ctx.Done():
					return
				case <-hooks.RefreshCh:
					stateMu.Lock()
					if closingForRenew || openCalls > 0 || turnActive {
						stateMu.Unlock()
						continue
					}
					closingForRenew = true
					closedByHintRefresh = true
					if graceTimer != nil {
						graceTimer.Stop()
						graceTimer = nil
					}
					drainTimer = time.AfterFunc(c.streamGracefulCloseTimeout(), closeRespBody)
					stateMu.Unlock()
					rolloverTimer.Stop()
					fmt.Printf("[robin] 유휴 스트림 복구 신호 수신 -> 스트림 정상 종료 후 갱신 (routing_key=%s)\n", sessionRoutingKey)
					closeReqWrite()
					return
				}
			}
		}()
	}

	// 휴대폰이나 웹에서 멈추면 턴이 끝났다는 신호만 온다. 도구가 도는 중에도 읽을 수 있도록 호출은 모두 따로 실행한다.
	// 프레임끼리는 온 순서대로 하나씩 실행하되, 도우미 호출은 다음 프레임을 막지 않아 함께 돌 수 있다.
	// 도우미 호출에는 id가 없어 서버가 순서로 짝을 맞추므로, 답은 언제나 호출이 온 순서대로 보낸다.
	callCtx, cancelCalls := context.WithCancel(ctx) // 턴이 끝나면 끊긴다
	defer cancelCalls()
	replyCtx, stopReplies := context.WithCancel(callCtx) // 이 스트림으로 답할 수 없게 되면 끊긴다
	defer stopReplies()
	var replies sync.WaitGroup
	// finishCalls는 더 답하지 않기로 하고, 이미 도는 호출이 끝나기를 기다린다.
	finishCalls := func() {
		stopReplies()
		closeReqWrite() // 보내다 막힌 답을 놓아 준다
		replies.Wait()
	}
	defer finishCalls()
	var replyErr error               // 답을 보내지 못한 까닭. stateMu로 지킨다.
	lastRun := make(chan struct{})   // 바로 앞 프레임의 실행이 끝나면 닫힌다. 도우미 호출은 세지 않는다.
	lastReply := make(chan struct{}) // 바로 앞 프레임의 답이 나가면 닫힌다
	close(lastRun)
	close(lastReply)
	sendReply := func(prev <-chan struct{}, sent chan<- struct{}, results []proto.FunctionResponseInput) {
		defer close(sent)
		<-prev
		stateMu.Lock()
		unanswered--
		stateMu.Unlock()
		var err error
		// 턴이 끝났거나 스트림이 끊겼으면 답을 받을 곳이 없다. 턴이 끝나면 결과도 덜 찼으므로 callCtx를 따로 본다.
		if callCtx.Err() == nil && replyCtx.Err() == nil {
			err = sendFrame(proto.EncodeRemoteToolResultRequest(c.buildMetadata(), results))
			switch {
			case err == nil:
				fmt.Printf("[robin] 도구 실행 결과 %d건 응답 완료\n", len(results))
			case replyCtx.Err() == nil: // 우리가 닫아서 난 오류가 아니다. 읽기를 깨워 스트림을 다시 열게 한다.
				stateMu.Lock()
				replyErr = err
				stateMu.Unlock()
				stopReplies()
				closeRespBody()
			}
		}
		stateMu.Lock()
		defer stateMu.Unlock()
		openCalls--
		if openCalls > 0 {
			return
		}
		// 240초 롤오버가 지연되어 있더라도 턴 완료(SessionComplete)가 도착할 때까지 즉시 끊지 않고
		// 안전 유예 타이머만 가동해 1회 갱신으로 수렴시킨다.
		if err == nil && rolloverDeferred && turnActive {
			startDeferredGraceLocked()
		}
		if hooks.OnToolCallEnd != nil {
			hooks.OnToolCallEnd()
		}
	}

	for {
		select {
		case werr := <-errCh:
			return makeRes(streamError, hadToolCalls, "", false, false, werr)
		default:
		}

		frameBytes, err := ReadGRPCFrame(resp.Body)
		if err != nil {
			// 끊긴 스트림은 돌고 있는 호출이 모두 끝난 뒤에 다시 연다. 잠깐 끊긴 것은 사용자가 멈춘 것이 아니므로
			// 도는 명령은 끝까지 둔다. 줄 서 있던 호출은 답할 곳이 없어 시작하지 않는다. 도우미의 일은 호출과
			// 따로 돌고 결과를 나중에 찾아갈 수 있어 기다리지 않는다.
			finishCalls()
		}
		stateMu.Lock()
		renewClosing := closingForRenew
		byHint := closedByHintRefresh
		sendErr := replyErr
		stateMu.Unlock()
		if renewClosing {
			if err == io.EOF {
				return makeRes(streamRenewAcrossTurns, hadToolCalls, "0", true, byHint, nil)
			}
			if err != nil {
				return makeRes(streamRenewAcrossTurns, hadToolCalls, "0", false, byHint, nil)
			}
			// 이미 half-close를 보내 이 스트림으로는 답할 수 없다. 서버 EOF까지 읽으면서 호출은 다음 스트림으로 넘긴다.
			if ev, err := proto.DecodeExecuteRemoteToolsResponse(frameBytes); err == nil && len(ev.FunctionCalls) > 0 {
				fmt.Printf("[robin] 스트림을 닫는 중에 도구 호출 %d건 수신 -> 다음 스트림에서 처리 (routing_key=%s)\n", len(ev.FunctionCalls), sessionRoutingKey)
				carried = append(carried, ev.FunctionCalls...)
			}
			continue
		}
		if err != nil && sendErr != nil {
			return makeRes(streamError, hadToolCalls, "", false, false, fmt.Errorf("도구 실행 결과 전송 실패: %w", sendErr))
		}
		if err == io.EOF {
			grpcStatus := resp.Trailer.Get("Grpc-Status")
			if grpcStatus == "" {
				grpcStatus = resp.Header.Get("Grpc-Status")
			}
			grpcMsg := resp.Trailer.Get("Grpc-Message")
			if grpcMsg == "" {
				grpcMsg = resp.Header.Get("Grpc-Message")
			}
			if grpcStatus != "" && grpcStatus != "0" {
				if hadHealthyActivity && (grpcStatus == "1" || grpcStatus == "4" || grpcStatus == "13" || grpcStatus == "14") {
					// 정상 연결 이후 스트림 유휴 타임아웃/갱신 종료 시 새 스트림으로 갱신
					return makeRes(streamRenewAcrossTurns, hadToolCalls, grpcStatus, true, false, nil)
				}
				return makeRes(streamError, hadToolCalls, grpcStatus, true, false, fmt.Errorf("ExecuteRemoteTools 스트림 종료 (status=%s, msg=%s)", grpcStatus, grpcMsg))
			}
			if hadHealthyActivity {
				return makeRes(streamRenewAcrossTurns, hadToolCalls, "0", true, false, nil)
			}
			return makeRes(streamNoActiveSession, hadToolCalls, "0", true, false, nil)
		}
		if err != nil {
			return makeRes(streamError, hadToolCalls, "", false, false, fmt.Errorf("ExecuteRemoteTools 프레임 수신 오류: %w", err))
		}

		if isDebugWireEnabled() {
			fmt.Printf("[robin] ExecuteRemoteTools 프레임 수신 (len=%d, hex=%x)\n", len(frameBytes), frameBytes)
		}

		ev, err := proto.DecodeExecuteRemoteToolsResponse(frameBytes)
		if err != nil {
			fmt.Printf("[robin] 응답 디코딩 경고: %v\n", err)
			continue
		}

		if ev.ConnectAck {
			fmt.Printf("[robin] 원격 세션 연결 응답 (connected=%v, session_id=%s, local=%v)\n", ev.Connected, ev.SessionID, ev.IsLocalExecution)
			if !ev.Connected {
				return makeRes(streamNoActiveSession, hadToolCalls, "0", true, false, nil)
			}
			hadHealthyActivity = true
			ev.FunctionCalls = append(carried, ev.FunctionCalls...)
			carried = nil
			if hooks.OnToolEvent != nil {
				sid := ev.SessionID
				if sid == "" {
					sid = sessionRoutingKey
				}
				hooks.OnToolEvent(ToolExecEvent{
					SessionID:     sid,
					ToolName:      "remote_session",
					Phase:         "session_connected",
					TimestampUnix: time.Now().Unix(),
				})
			}
		}

		if len(ev.FunctionCalls) > 0 {
			stateMu.Lock()
			if closingForRenew {
				stateMu.Unlock()
				carried = append(carried, ev.FunctionCalls...)
				continue
			}
			openCalls++
			unanswered++
			turnActive = true
			if graceTimer != nil {
				graceTimer.Stop()
				graceTimer = nil
			}
			// 따로 도는 호출이 끝나며 부르는 OnToolCallEnd와 앞뒤가 바뀌지 않도록 잠근 채로 알린다.
			if hooks.OnIdle != nil {
				hooks.OnIdle(false)
			}
			if hooks.OnToolCallStart != nil {
				hooks.OnToolCallStart()
			}
			stateMu.Unlock()

			hadHealthyActivity = true
			hadToolCalls = true

			execOne := func(runCtx context.Context, i int, fc proto.RemoteFunctionCall) proto.FunctionResponseInput {
				startedAt := time.Now()
				argsBrief := summarizeToolArgs(fc.Args)
				if isDebugWireEnabled() {
					fmt.Printf("[robin] 도구 실행 요청: %s (id=%s, args=%v)\n", fc.Name, fc.ID, fc.Args)
				} else if argsBrief != "" {
					fmt.Printf("[robin] 도구 실행 요청: %s (id=%s, brief=%s)\n", fc.Name, fc.ID, argsBrief)
				} else {
					fmt.Printf("[robin] 도구 실행 요청: %s (id=%s)\n", fc.Name, fc.ID)
				}
				if hooks.OnToolEvent != nil {
					hooks.OnToolEvent(ToolExecEvent{
						SessionID:     sessionRoutingKey,
						CallID:        fc.ID,
						ToolName:      tools.DisplayToolName(fc.Name, fc.Args),
						ArgsBrief:     argsBrief,
						Phase:         "started",
						TimestampUnix: startedAt.Unix(),
					})
				}
				skipPost := i < len(ev.FunctionCalls)-1
				callResp := c.executor.ExecuteCall(runCtx, tools.CallRequest{
					ID:        fc.ID,
					Name:      fc.Name,
					Args:      fc.Args,
					SessionID: sessionRoutingKey,
				}, skipPost)
				var errMsg string
				if errVal, ok := callResp.Response["error"]; ok {
					errMsg = fmt.Sprintf("%v", errVal)
					fmt.Printf("[robin] 도구 실행 오류 (%s): %v\n", fc.Name, errVal)
				}
				if hooks.OnToolEvent != nil {
					phase := "finished"
					if errMsg != "" {
						phase = "error"
					}
					hooks.OnToolEvent(ToolExecEvent{
						SessionID:     sessionRoutingKey,
						CallID:        fc.ID,
						ToolName:      tools.DisplayToolName(fc.Name, fc.Args),
						ArgsBrief:     argsBrief,
						Phase:         phase,
						Error:         errMsg,
						DurationMs:    time.Since(startedAt).Milliseconds(),
						TimestampUnix: time.Now().Unix(),
					})
				}
				var atts []proto.AttachmentInput
				for _, a := range callResp.Attachments {
					attName := a.Name
					if attName == "" {
						attName = fc.Name
					}
					atts = append(atts, proto.AttachmentInput{
						BlobID:     a.BlobID,
						FileType:   a.FileType,
						MimeType:   a.MimeType,
						FileSource: a.FileSource,
						Name:       attName,
					})
				}
				return proto.FunctionResponseInput{
					Name:        callResp.Name,
					ID:          callResp.ID,
					Response:    callResp.Response,
					Attachments: atts,
					UIState:     callResp.UIState,
				}
			}

			// 턴이 끝나면 남은 호출은 시작하지 않는다. ctx를 보지 않는 도구(파일 쓰기 등)도 있어 여기서 막는다.
			execAll := func(runCtx context.Context) []proto.FunctionResponseInput {
				results := make([]proto.FunctionResponseInput, len(ev.FunctionCalls))
				if !canParallelizeToolBatch(ev.FunctionCalls) {
					for i, fc := range ev.FunctionCalls {
						if runCtx.Err() != nil {
							break
						}
						results[i] = execOne(runCtx, i, fc)
					}
					return results
				}
				sem := make(chan struct{}, 4)
				var batchWG sync.WaitGroup
				for i, fc := range ev.FunctionCalls {
					batchWG.Add(1)
					go func(idx int, call proto.RemoteFunctionCall) {
						defer batchWG.Done()
						sem <- struct{}{}
						defer func() { <-sem }()
						if runCtx.Err() == nil {
							results[idx] = execOne(runCtx, idx, call)
						}
					}(i, fc)
				}
				batchWG.Wait()
				return results
			}

			prevRun, prev, sent := lastRun, lastReply, make(chan struct{})
			lastReply = sent
			if onlyLocalAgentCalls(ev.FunctionCalls) {
				replies.Go(func() {
					<-prevRun
					sendReply(prev, sent, execAll(replyCtx))
				})
			} else {
				ran := make(chan struct{})
				lastRun = ran
				replies.Go(func() {
					<-prevRun
					var results []proto.FunctionResponseInput
					if replyCtx.Err() == nil {
						results = execAll(callCtx)
					}
					select {
					case <-prev: // 답까지 보낸 뒤에 다음 호출을 시작한다
						sendReply(prev, sent, results)
						close(ran)
					default: // 앞선 도우미가 아직 답하지 않았다. 다음 호출은 시작하고 답만 줄을 세운다.
						close(ran)
						sendReply(prev, sent, results)
					}
				})
			}
		}

		if ev.SessionComplete {
			stateMu.Lock()
			endedEarly := unanswered > 0
			stateMu.Unlock()
			if endedEarly {
				fmt.Printf("[robin] 도구 호출에 답하기 전에 턴이 끝남 -> 남은 호출 취소 (routing_key=%s)\n", sessionRoutingKey)
				if hooks.OnTurnEndedEarly != nil {
					hooks.OnTurnEndedEarly()
				}
				cancelCalls()
			}
			finishCalls()
			stateMu.Lock()
			turnActive = false
			rolloverDeferred = false
			if graceTimer != nil {
				graceTimer.Stop()
				graceTimer = nil
			}
			closingForRenew = true
			if drainTimer == nil {
				drainTimer = time.AfterFunc(c.streamGracefulCloseTimeout(), closeRespBody)
			}
			stateMu.Unlock()
			rolloverTimer.Stop()

			sid := ev.ConversationID
			if sid == "" {
				sid = sessionRoutingKey
			}
			fmt.Printf("[robin] 턴 도구 실행 완료 수신 (conversation_id=%s) -> 스트림 정상 종료 후 갱신\n", sid)
			if hooks.OnToolEvent != nil {
				hooks.OnToolEvent(ToolExecEvent{
					SessionID:     sid,
					ToolName:      "remote_session",
					Phase:         "turn_completed",
					TimestampUnix: time.Now().Unix(),
				})
			}
		}
	}
}
