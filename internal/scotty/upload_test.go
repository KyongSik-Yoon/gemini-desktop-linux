package scotty

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type trackingBody struct {
	reader io.Reader
	closed atomic.Bool
	readN  atomic.Int64
}

func (b *trackingBody) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	b.readN.Add(int64(n))
	return n, err
}

func (b *trackingBody) Close() error {
	b.closed.Store(true)
	return nil
}

func TestUploaderTwoStepProtocolAndBodyDrain(t *testing.T) {
	startBody := &trackingBody{reader: strings.NewReader("ok-start-payload")}
	var step int
	var gotStartAuth, gotUploadAuth string
	var gotUploadBody []byte
	var startClosedBeforeStep2 bool

	uploader := &Uploader{
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				step++
				switch step {
				case 1:
					if req.URL.String() != UploadEndpoint {
						t.Fatalf("1단계 URL 불일치: %s", req.URL.String())
					}
					if req.Header.Get("X-Goog-Upload-Command") != "start" {
						t.Fatalf("1단계 커맨드 헤더 누락: %q", req.Header.Get("X-Goog-Upload-Command"))
					}
					gotStartAuth = req.Header.Get("Authorization")
					hdr := make(http.Header)
					hdr.Set("X-Goog-Upload-URL", "https://upload.googleapis.com/upload/session-123")
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       startBody,
					}, nil
				case 2:
					startClosedBeforeStep2 = startBody.closed.Load()
					if req.URL.String() != "https://upload.googleapis.com/upload/session-123" {
						t.Fatalf("2단계 URL 불일치: %s", req.URL.String())
					}
					if req.Header.Get("X-Goog-Upload-Command") != "upload, finalize" {
						t.Fatalf("2단계 커맨드 헤더 누락: %q", req.Header.Get("X-Goog-Upload-Command"))
					}
					gotUploadAuth = req.Header.Get("Authorization")
					gotUploadBody, _ = io.ReadAll(req.Body)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("  blob_xyz_999 \n")),
					}, nil
				default:
					t.Fatalf("예상치 못한 추가 HTTP 호출: %d", step)
					return nil, nil
				}
			}),
			CheckRedirect: checkUploadRedirect,
		},
	}

	payload := []byte("hello scotty payload")
	att, err := uploader.Upload(context.Background(), "tok-abc", "notes.txt", "", payload, FileSourceToolGenerated)
	if err != nil {
		t.Fatalf("Upload 실패: %v", err)
	}
	if !startClosedBeforeStep2 {
		t.Fatal("1단계 응답 바디가 2단계 시작 전에 닫히지 않았습니다")
	}
	if startBody.readN.Load() == 0 {
		t.Fatal("1단계 응답 바디가 커넥션 재사용을 위해 소진되지 않았습니다")
	}
	if gotStartAuth != "Bearer tok-abc" || gotUploadAuth != "Bearer tok-abc" {
		t.Fatalf("Authorization 헤더 불일치: start=%q upload=%q", gotStartAuth, gotUploadAuth)
	}
	if !bytes.Equal(gotUploadBody, payload) {
		t.Fatalf("2단계 업로드 바디 불일치: got=%q want=%q", gotUploadBody, payload)
	}
	if att.BlobID != "blob_xyz_999" || att.FileType != FileTypeText || att.FileSource != FileSourceToolGenerated || att.Name != "notes.txt" {
		t.Fatalf("반환된 BlobAttachment 불일치: %+v", att)
	}
}

func TestUploaderBlocksUntrustedUploadURL(t *testing.T) {
	badURLs := []string{
		"http://push.clients6.google.com/upload/insecure",
		"https://evil.example.com/steal",
		"https://google.com.evil.test/upload",
		"https://googleapis.com.attacker.io/upload",
		"https://127.0.0.1/upload",
		"file:///etc/passwd",
	}

	for _, badURL := range badURLs {
		var calls atomic.Int32
		uploader := &Uploader{
			httpClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					n := calls.Add(1)
					if n > 1 {
						t.Errorf("비신뢰 URL(%s)로 2단계 업로드 요청이 전송되었습니다", badURL)
					}
					hdr := make(http.Header)
					hdr.Set("X-Goog-Upload-URL", badURL)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     hdr,
						Body:       io.NopCloser(strings.NewReader("")),
					}, nil
				}),
				CheckRedirect: checkUploadRedirect,
			},
		}
		if _, err := uploader.Upload(context.Background(), "tok", "a.txt", "text/plain", []byte("x"), 1); err == nil {
			t.Fatalf("비신뢰 uploadURL이 차단되지 않았습니다: %q", badURL)
		}
		if calls.Load() != 1 {
			t.Fatalf("비신뢰 URL(%s)에서 1단계 이후 호출이 발생했습니다: calls=%d", badURL, calls.Load())
		}
	}
}

func TestCheckUploadRedirectPolicy(t *testing.T) {
	prevReq, _ := http.NewRequest(http.MethodPost, "https://push.clients6.google.com/upload/", nil)

	// 타 허용 Google 호스트로 리다이렉트 시 Authorization 헤더 제거
	crossGoogleReq, _ := http.NewRequest(http.MethodPost, "https://upload.googleapis.com/session", nil)
	crossGoogleReq.Header.Set("Authorization", "Bearer secret-tok")
	if err := checkUploadRedirect(crossGoogleReq, []*http.Request{prevReq}); err != nil {
		t.Fatalf("허용 Google 호스트 리다이렉트가 실패함: %v", err)
	}
	if got := crossGoogleReq.Header.Get("Authorization"); got != "" {
		t.Fatalf("타 호스트 리다이렉트 시 Authorization 헤더가 제거되지 않음: %q", got)
	}

	// 비신뢰 외부 호스트 리다이렉트 차단 및 Authorization 제거
	evilReq, _ := http.NewRequest(http.MethodPost, "https://evil.example.com/capture", nil)
	evilReq.Header.Set("Authorization", "Bearer secret-tok")
	if err := checkUploadRedirect(evilReq, []*http.Request{prevReq}); err == nil {
		t.Fatal("외부 호스트 리다이렉트가 차단되지 않음")
	}
	if got := evilReq.Header.Get("Authorization"); got != "" {
		t.Fatalf("차단된 리다이렉트에서 Authorization 헤더가 제거되지 않음: %q", got)
	}

	// HTTP 비암호화 리다이렉트 차단
	httpReq, _ := http.NewRequest(http.MethodPost, "http://upload.googleapis.com/session", nil)
	if err := checkUploadRedirect(httpReq, []*http.Request{prevReq}); err == nil {
		t.Fatal("HTTP 리다이렉트가 차단되지 않음")
	}

	// 리다이렉트 횟수 초과 차단
	if err := checkUploadRedirect(crossGoogleReq, make([]*http.Request, 5)); err == nil {
		t.Fatal("5회 이상 리다이렉트가 차단되지 않음")
	}
}

func TestDetectMimeTypeAndClassifyFileType(t *testing.T) {
	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if got := DetectMimeType("unknownfile", pngHeader); got != "image/png" {
		t.Fatalf("PNG 스니핑 실패: got=%q", got)
	}
	if got := DetectMimeType("data.json", nil); got != "application/json" {
		t.Fatalf("JSON 확장자 MIME 감지 실패: got=%q", got)
	}
	if got := DetectMimeType("noext", nil); got != "application/octet-stream" {
		t.Fatalf("빈 데이터 기본 MIME 불일치: got=%q", got)
	}

	cases := []struct {
		mime string
		name string
		want int32
	}{
		{"image/png", "a.png", FileTypeImage},
		{"video/mp4", "a.mp4", FileTypeVideo},
		{"audio/mpeg", "a.mp3", FileTypeAudio},
		{"application/pdf", "doc.pdf", FileTypePDF},
		{"application/json", "a.json", FileTypeJSON},
		{"application/zip", "a.zip", FileTypeZip},
		{"application/octet-stream", "sheet.xlsx", FileTypeExcel},
		{"application/octet-stream", "doc.docx", FileTypeWord},
		{"application/octet-stream", "deck.pptx", FileTypePowerPoint},
		{"application/octet-stream", "note.odt", FileTypeODT},
		{"application/octet-stream", "report.hwpx", FileTypeHWP},
		{"text/plain", "readme.txt", FileTypeText},
		{"application/octet-stream", "bin.dat", FileTypeUnspecified},
	}
	for _, tc := range cases {
		if got := ClassifyFileType(tc.mime, tc.name); got != tc.want {
			t.Fatalf("ClassifyFileType(%q, %q) = %d, want %d", tc.mime, tc.name, got, tc.want)
		}
	}
}
