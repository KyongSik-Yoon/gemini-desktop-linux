package robin

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/auth"
	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/proto"
)

func TestIsAllowedGoogleImageHost(t *testing.T) {
	allowed := []string{
		"lh3.googleusercontent.com",
		"LH3.GOOGLEUSERCONTENT.COM",
		"encrypted-tbn0.gstatic.com",
	}
	for _, host := range allowed {
		if !isAllowedGoogleImageHost(host) {
			t.Fatalf("허용되어야 할 호스트가 거부됨: %s", host)
		}
	}

	blocked := []string{
		"example.com",
		"googleusercontent.com.evil.test",
		"evil-gstatic.com",
		"127.0.0.1",
		"localhost",
		"",
	}
	for _, host := range blocked {
		if isAllowedGoogleImageHost(host) {
			t.Fatalf("차단되어야 할 호스트가 허용됨: %s", host)
		}
	}
}

func TestCheckGoogleImageRedirect(t *testing.T) {
	// 허용 호스트로의 HTTPS 리다이렉트는 통과하되 Authorization 헤더를 제거해야 함
	req, err := http.NewRequest(http.MethodGet, "https://lh3.googleusercontent.com/image.png", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer dummy-token")
	if err := checkGoogleImageRedirect(req, []*http.Request{req}); err != nil {
		t.Fatalf("허용된 리다이렉트가 실패함: %v", err)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("리다이렉트 시 Authorization 헤더가 제거되지 않음: %q", got)
	}

	// 외부 호스트 리다이렉트 차단
	evilReq, _ := http.NewRequest(http.MethodGet, "https://evil.example.com/steal", nil)
	if err := checkGoogleImageRedirect(evilReq, []*http.Request{req}); err == nil {
		t.Fatalf("외부 호스트 리다이렉트가 차단되지 않음")
	}

	// 비암호화 HTTP 리다이렉트 차단
	httpReq, _ := http.NewRequest(http.MethodGet, "http://lh3.googleusercontent.com/image.png", nil)
	if err := checkGoogleImageRedirect(httpReq, []*http.Request{req}); err == nil {
		t.Fatalf("HTTP 리다이렉트가 차단되지 않음")
	}

	// 리다이렉트 횟수 초과 차단
	tooMany := make([]*http.Request, 5)
	if err := checkGoogleImageRedirect(req, tooMany); err == nil {
		t.Fatalf("리다이렉트 5회 초과가 차단되지 않음")
	}
}

func TestFetchAvatarBytesRejectsUnsafeURLs(t *testing.T) {
	cli := &Client{}
	for _, bad := range []string{
		"",
		"http://lh3.googleusercontent.com/avatar.png",
		"https://evil.example.com/avatar.png",
		"file:///etc/passwd",
	} {
		if _, _, err := cli.FetchAvatarBytes(context.Background(), bad); err == nil {
			t.Fatalf("비허용 아바타 URL이 통과됨: %q", bad)
		}
	}
}

func TestDedupAppArtifacts(t *testing.T) {
	in := []proto.AppArtifact{
		{ID: "a1", ResponseID: "rc1", Kind: "document", ConversationID: "c1", Title: "대시보드", CreatedAtUnix: 100},
		{ID: "a1", ResponseID: "rc1", Kind: "document", ConversationID: "c1", Title: "대시보드", CreatedAtUnix: 100},
		{ID: "a2", ResponseID: "rc2", Kind: "document", ConversationID: "c1", Title: "대시보드", CreatedAtUnix: 100},
		{ID: "i1", Kind: "image", ConversationID: "c2", URL: "https://lh3.googleusercontent.com/x", Title: "img"},
		{ID: "i2", Kind: "image", ConversationID: "c2", URL: "https://lh3.googleusercontent.com/x", Title: "img"},
		{ID: "d2", ResponseID: "rc3", Kind: "document", ConversationID: "c3", Title: "다른 문서", CreatedAtUnix: 200},
	}
	got := dedupAppArtifacts(in)
	if len(got) != 3 {
		t.Fatalf("아티팩트 중복 제거 실패: 예상 3개, 실제 %d개 (%+v)", len(got), got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestAuthManager(t *testing.T) *auth.Manager {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := auth.NewManager()
	if err := m.ImportToken(context.Background(), "ya29.test-token"); err != nil {
		t.Fatalf("테스트 토큰 초기화 실패: %v", err)
	}
	return m
}

func TestTTLCallCacheGenerationPreventsStalePollution(t *testing.T) {
	var cache ttlCallCache[string]
	started := make(chan struct{})
	releaseOld := make(chan struct{})
	var calls atomic.Int32

	oldDone := make(chan string, 1)
	go func() {
		v, err := cache.GetOrDo(context.Background(), time.Minute, func(ctx context.Context) (string, error) {
			calls.Add(1)
			close(started)
			<-releaseOld
			return "stale-value", nil
		})
		if err != nil {
			t.Errorf("구세대 호출 실패: %v", err)
		}
		oldDone <- v
	}()

	<-started
	// in-flight 도중 캐시 무효화
	cache.Invalidate()

	// 새 세대 요청은 구세대에 합류하지 않고 최신 값을 가져와야 한다.
	fresh, err := cache.GetOrDo(context.Background(), time.Minute, func(ctx context.Context) (string, error) {
		calls.Add(1)
		return "fresh-value", nil
	})
	if err != nil || fresh != "fresh-value" {
		t.Fatalf("새 세대 값 불일치: val=%q err=%v", fresh, err)
	}

	// 이제 구세대가 늦게 완료되어도 캐시를 덮어쓰지 않아야 한다.
	close(releaseOld)
	if gotOld := <-oldDone; gotOld != "stale-value" {
		t.Fatalf("구세대 반환값 불일치: %q", gotOld)
	}

	cached, err := cache.GetOrDo(context.Background(), time.Minute, func(ctx context.Context) (string, error) {
		calls.Add(1)
		return "unexpected-refetch", nil
	})
	if err != nil || cached != "fresh-value" {
		t.Fatalf("구세대 응답이 캐시를 오염시켰습니다: got=%q err=%v", cached, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("원격 호출은 총 2회여야 함: %d", calls.Load())
	}
}

func TestInvokeUnaryOnceFallbackPolicyAndDefaultDeadline(t *testing.T) {
	cfg := &config.Config{DeviceID: "DEV-1", Locale: "ko-KR"}
	authMgr := newTestAuthManager(t)

	// 1) 이미 취소된 컨텍스트는 HTTP 호출 없이 즉시 반환
	var calls atomic.Int32
	cli := &Client{
		cfg:     cfg,
		authMgr: authMgr,
		h2Client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				return nil, errors.New("should not be called")
			}),
		},
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := cli.invokeUnaryOnce(canceledCtx, PathListDevices, []byte{1}, "tok"); !errors.Is(err, context.Canceled) {
		t.Fatalf("취소 컨텍스트 즉시 반환 기대: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("취소 컨텍스트에서 HTTP 호출이 발생함: %d", calls.Load())
	}

	// 2) HTTP 500 오류 시 2차 /$rpc 폴백 금지 (비멱등 RPC 중복 실행 방지)
	calls.Store(0)
	cli.h2Client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(bytes.NewReader([]byte("internal error"))),
		}, nil
	})
	if _, _, err := cli.invokeUnaryOnce(context.Background(), PathDeleteConversation, []byte{1}, "tok"); err == nil {
		t.Fatal("HTTP 500 시 에러를 반환해야 함")
	}
	if calls.Load() != 1 {
		t.Fatalf("HTTP 500에서 /$rpc 폴백이 실행되면 안 됨: calls=%d", calls.Load())
	}

	// 3) HTTP 404 시 /$rpc 폴백 허용 + invokeUnary가 기본 30초 데드라인을 부여함 검증
	calls.Store(0)
	var sawDeadline bool
	cli.h2Client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if _, ok := req.Context().Deadline(); ok {
			sawDeadline = true
		}
		n := calls.Add(1)
		if n == 1 {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       io.NopCloser(bytes.NewReader([]byte("not found"))),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/x-protobuf"}},
			Body:       io.NopCloser(bytes.NewReader([]byte("fallback-ok"))),
		}, nil
	})
	got, err := cli.invokeUnary(context.Background(), PathListDevices, []byte{1})
	if err != nil || string(got) != "fallback-ok" {
		t.Fatalf("404 폴백 실패: got=%q err=%v", got, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("404 시 2회(gRPC + /$rpc) 호출 기대: %d", calls.Load())
	}
	if !sawDeadline {
		t.Fatal("데드라인 없는 ctx에 기본 30초 타임아웃이 부여되지 않았습니다")
	}
}

func TestListAllConversationsFailsWhenNormalQueryFails(t *testing.T) {
	cfg := &config.Config{DeviceID: "DEV-1", Locale: "ko-KR"}
	authMgr := newTestAuthManager(t)

	cli := &Client{
		cfg:     cfg,
		authMgr: authMgr,
	}
	normalReqBytes := proto.EncodeListConversationsRequestWithFilter(cli.buildChatMetadata(), 20, "", proto.ListConversationsFilter{IncludeProjects: true})
	normalFramed := FrameGRPC(normalReqBytes)

	cli.h2Client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(req.Body)
			if bytes.Equal(body, normalFramed) {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Header:     http.Header{"Content-Type": []string{"text/plain"}},
					Body:       io.NopCloser(bytes.NewReader([]byte("normal list failed"))),
				}, nil
			}
			// pinned/agent 쿼리는 성공(빈 응답)
			hdr := make(http.Header)
			hdr.Set("Content-Type", "application/grpc")
			hdr.Set("Grpc-Status", "0")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(bytes.NewReader(FrameGRPC(nil))),
			}, nil
		}),
	}

	if _, err := cli.ListAllConversations(context.Background(), 20); err == nil {
		t.Fatal("핵심 일반 대화 목록(normalErr) 실패 시 에러를 반환해야 합니다")
	}
}

func TestStreamQueryCanceledContextBlocksEmptyAttachments(t *testing.T) {
	cfg := &config.Config{DeviceID: "DEV-1", Locale: "ko-KR"}
	authMgr := newTestAuthManager(t)

	tmpFile := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(tmpFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	var processQueryCalled atomic.Bool
	cli := &Client{
		cfg:     cfg,
		authMgr: authMgr,
		h2Client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				processQueryCalled.Store(true)
				return nil, errors.New("should not reach ProcessQuery")
			}),
		},
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := cli.StreamQuery(canceledCtx, proto.ChatQueryParams{
		Text:      "첨부 테스트",
		FilePaths: []string{tmpFile},
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("취소된 컨텍스트에서 context.Canceled 기대, 실제=%v", err)
	}
	if processQueryCalled.Load() {
		t.Fatal("취소된 컨텍스트에서 빈 첨부로 ProcessQuery가 호출되었습니다")
	}
}

func TestSanitizeGRPCMessageRemovesStackTraceAndChannelDump(t *testing.T) {
	raw := "com.google.assistant.boq.bard.application.utils.BardStatusException: Dependency RPC failed%0A%09at com.google.assistant.boq.bard.application.utils.rpcerrorpropagation.BasExceptionHandler.handlerRpcException(BasExceptionHandler.kt:196)%0A%09at java.base/java.lang.Thread.run(Unknown Source)%0ACaused by: com.google.net.rpc3.client.RpcClientException: DEADLINE_EXCEEDED;footprints/Footprints.StSearch;Deadline (9.9997069s) expired in RpcNetChannel; Channel_58296{reachable=true, Server=[2002:a17::1]:9801}%0A%09at com.google.net.rpc3.kotlin.stub.CoroutineRpcStub.unaryFunctionConverter(CoroutineRpcStub.kt:74)"
	gerr := newGRPCStatusError("gRPC 오류", "13", raw)
	got := gerr.Error()
	if !strings.Contains(got, "Dependency RPC failed: DEADLINE_EXCEEDED; footprints/Footprints.StSearch; Deadline (9.9997069s) expired in RpcNetChannel") {
		t.Fatalf("핵심 원인 요약 누락: %s", got)
	}
	for _, forbidden := range []string{"%0A", "BasExceptionHandler", "Channel_58296", "2002:a17"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("불필요한 내부 스택/디버그 정보(%s)가 남았습니다: %s", forbidden, got)
		}
	}
	if !gerr.isTransient() {
		t.Fatal("status=13 + DEADLINE_EXCEEDED 오류는 일시적 오류로 판정돼야 합니다")
	}
}

func TestInvokeUnaryRetriesTransientReadRPCOnce(t *testing.T) {
	cfg := &config.Config{DeviceID: "DEV-1", Locale: "ko-KR"}
	authMgr := newTestAuthManager(t)

	// 1) 멱등 읽기 RPC는 일시적 status=13(DEADLINE_EXCEEDED) 발생 시 1회 재시도해 복구한다.
	var readCalls atomic.Int32
	readCli := &Client{
		cfg:             cfg,
		authMgr:         authMgr,
		unaryRetryDelay: -1,
		h2Client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if readCalls.Add(1) == 1 {
					hdr := make(http.Header)
					hdr.Set("Content-Type", "application/grpc")
					hdr.Set("Grpc-Status", "13")
					hdr.Set("Grpc-Message", "Dependency RPC failed%0ACaused by: com.google.net.rpc3.client.RpcClientException: DEADLINE_EXCEEDED;footprints/Footprints.StSearch")
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       io.NopCloser(bytes.NewReader(nil)),
					}, nil
				}
				hdr := make(http.Header)
				hdr.Set("Content-Type", "application/grpc")
				hdr.Set("Grpc-Status", "0")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     hdr,
					Body:       io.NopCloser(bytes.NewReader(FrameGRPC([]byte("ok")))),
				}, nil
			}),
		},
	}
	got, err := readCli.invokeUnary(context.Background(), PathListConversations, []byte{1})
	if err != nil {
		t.Fatalf("읽기 RPC 1회 재시도 복구 실패: %v", err)
	}
	if string(got) != "ok" || readCalls.Load() != 2 {
		t.Fatalf("재시도 결과 불일치: got=%q calls=%d", string(got), readCalls.Load())
	}

	// 2) 비멱등 쓰기 RPC는 일시적 오류가 나도 중복 재시도하지 않는다.
	var writeCalls atomic.Int32
	writeCli := &Client{
		cfg:             cfg,
		authMgr:         authMgr,
		unaryRetryDelay: -1,
		h2Client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				writeCalls.Add(1)
				hdr := make(http.Header)
				hdr.Set("Content-Type", "application/grpc")
				hdr.Set("Grpc-Status", "14")
				hdr.Set("Grpc-Message", "UNAVAILABLE")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     hdr,
					Body:       io.NopCloser(bytes.NewReader(nil)),
				}, nil
			}),
		},
	}
	if _, err := writeCli.invokeUnary(context.Background(), PathDeleteConversation, []byte{1}); err == nil {
		t.Fatal("쓰기 RPC 오류 시 에러를 반환해야 합니다")
	}
	if writeCalls.Load() != 1 {
		t.Fatalf("쓰기 RPC는 재시도하지 않아야 합니다: calls=%d", writeCalls.Load())
	}
}

func TestNewGRPCStatusErrorWithDetailsTosRequired(t *testing.T) {
	robinStatus := proto.NewBuilder()
	robinStatus.AppendInt32(1, 2)
	robinStatus.AppendString(2, "Review the updated Terms of Service to keep using Gemini. (1040)")
	robinStatus.AppendInt32(3, 1040)

	anyMsg := proto.NewBuilder()
	anyMsg.AppendString(1, "type.googleapis.com/assistant.mobile.robin.RobinStatus")
	anyMsg.AppendMessage(2, robinStatus.Bytes())

	statusMsg := proto.NewBuilder()
	statusMsg.AppendInt32(1, 9)
	statusMsg.AppendMessage(3, anyMsg.Bytes())

	encoded := base64.RawStdEncoding.EncodeToString(statusMsg.Bytes())
	err := newGRPCStatusErrorWithDetails("gRPC 오류", "9", "", encoded)
	if !IsTermsOfServiceRequired(err) {
		t.Fatalf("expected IsTermsOfServiceRequired true: %v", err)
	}
	if !strings.Contains(err.Error(), "code=1040") {
		t.Fatalf("expected code=1040 in error: %s", err.Error())
	}
}

func TestAcceptTermsOfServiceHappyPath(t *testing.T) {
	cfg := &config.Config{DeviceID: "DEV-1", Locale: "ko-KR"}
	authMgr := newTestAuthManager(t)

	var userStatusCalls atomic.Int32
	var acceptCalls atomic.Int32
	var acceptBody []byte

	cli := &Client{
		cfg:     cfg,
		authMgr: authMgr,
		h2Client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				hdr := make(http.Header)
				hdr.Set("Content-Type", "application/grpc")
				hdr.Set("Grpc-Status", "0")

				switch req.URL.Path {
				case PathGetUserStatus:
					userStatusCalls.Add(1)
					resp := proto.NewBuilder()
					resp.AppendInt32(1, proto.UserStatusTosRequired)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       io.NopCloser(bytes.NewReader(FrameGRPC(resp.Bytes()))),
					}, nil
				case PathGetTermsOfServiceVersion:
					resp := proto.NewBuilder()
					resp.AppendInt64(2, 42)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       io.NopCloser(bytes.NewReader(FrameGRPC(resp.Bytes()))),
					}, nil
				case PathAcceptTermsOfService:
					acceptCalls.Add(1)
					payload, err := ReadGRPCFrame(req.Body)
					if err != nil {
						t.Errorf("failed to read AcceptTermsOfService frame: %v", err)
					}
					acceptBody = payload
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       io.NopCloser(bytes.NewReader(FrameGRPC(nil))),
					}, nil
				default:
					t.Errorf("unexpected path: %s", req.URL.Path)
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{"Content-Type": []string{"text/plain"}},
						Body:       io.NopCloser(bytes.NewReader(nil)),
					}, nil
				}
			}),
		},
	}

	if _, err := cli.GetUserStatus(context.Background()); err != nil {
		t.Fatalf("initial GetUserStatus failed: %v", err)
	}
	if err := cli.AcceptTermsOfService(context.Background()); err != nil {
		t.Fatalf("AcceptTermsOfService failed: %v", err)
	}
	if _, err := cli.GetUserStatus(context.Background()); err != nil {
		t.Fatalf("second GetUserStatus failed: %v", err)
	}

	if acceptCalls.Load() != 1 {
		t.Fatalf("expected 1 AcceptTermsOfService call, got %d", acceptCalls.Load())
	}
	if userStatusCalls.Load() != 2 {
		t.Fatalf("expected userStatusCache invalidation (2 GetUserStatus calls), got %d", userStatusCalls.Load())
	}

	fields, err := proto.ParseFields(acceptBody)
	if err != nil {
		t.Fatalf("ParseFields failed: %v", err)
	}
	var gotClientType int32
	var gotVersionNo int64
	for _, f := range fields {
		if f.WireType != proto.WireVarint {
			continue
		}
		switch f.Num {
		case 5:
			gotClientType = int32(f.Varint)
		case 6:
			gotVersionNo = int64(f.Varint)
		}
	}
	if gotClientType != proto.ClientTypeMacOS {
		t.Fatalf("clientType mismatch: got=%d want=%d", gotClientType, proto.ClientTypeMacOS)
	}
	if gotVersionNo != 42 {
		t.Fatalf("tosVersionNo mismatch: got=%d want=42", gotVersionNo)
	}
}

func TestAcceptTermsOfServiceMissingVersion(t *testing.T) {
	cfg := &config.Config{DeviceID: "DEV-1", Locale: "ko-KR"}
	authMgr := newTestAuthManager(t)

	var acceptCalls atomic.Int32
	cli := &Client{
		cfg:     cfg,
		authMgr: authMgr,
		h2Client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				hdr := make(http.Header)
				hdr.Set("Content-Type", "application/grpc")
				hdr.Set("Grpc-Status", "0")

				switch req.URL.Path {
				case PathGetTermsOfServiceVersion:
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       io.NopCloser(bytes.NewReader(FrameGRPC(nil))),
					}, nil
				case PathAcceptTermsOfService:
					acceptCalls.Add(1)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       io.NopCloser(bytes.NewReader(FrameGRPC(nil))),
					}, nil
				default:
					t.Errorf("unexpected path: %s", req.URL.Path)
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{"Content-Type": []string{"text/plain"}},
						Body:       io.NopCloser(bytes.NewReader(nil)),
					}, nil
				}
			}),
		},
	}

	if err := cli.AcceptTermsOfService(context.Background()); err == nil {
		t.Fatal("expected error when terms version is missing")
	}
	if acceptCalls.Load() != 0 {
		t.Fatalf("expected 0 AcceptTermsOfService calls, got %d", acceptCalls.Load())
	}
}
