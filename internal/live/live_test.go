package live

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/cua"
)

const testKey = "AQ.test-key-0123456789abcdef"

// peer는 가짜 서버가 붙잡은 연결이다.
type peer struct {
	t   *testing.T
	rw  *bufio.ReadWriter
	raw io.Closer
}

func (p *peer) frame(head byte, body []byte) {
	p.rw.WriteByte(head)
	switch n := len(body); {
	case n < 126:
		p.rw.WriteByte(byte(n))
	case n <= 0xFFFF:
		p.rw.WriteByte(126)
		_ = binary.Write(p.rw, binary.BigEndian, uint16(n))
	default:
		p.rw.WriteByte(127)
		_ = binary.Write(p.rw, binary.BigEndian, uint64(n))
	}
	p.rw.Write(body)
	p.rw.Flush()
}

func (p *peer) send(s string) { p.frame(0x80|opBinary, []byte(s)) }

func (p *peer) closeWith(code uint16, reason string) {
	p.frame(0x80|opClose, append(binary.BigEndian.AppendUint16(nil, code), reason...))
}

// recv는 클라이언트 메시지 하나를 읽는다. 끊기면 nil이다.
func (p *peer) recv() map[string]any {
	var head [2]byte
	if _, err := io.ReadFull(p.rw, head[:]); err != nil {
		return nil
	}
	size := uint64(head[1] & 0x7F)
	if size == 126 {
		var v uint16
		_ = binary.Read(p.rw, binary.BigEndian, &v)
		size = uint64(v)
	} else if size == 127 {
		_ = binary.Read(p.rw, binary.BigEndian, &size)
	}
	if head[1]&0x80 == 0 {
		p.t.Error("클라이언트 프레임은 가려져 있어야 함")
	}
	var mask [4]byte
	_, _ = io.ReadFull(p.rw, mask[:])
	body := make([]byte, size)
	_, _ = io.ReadFull(p.rw, body)
	for i := range body {
		body[i] ^= mask[i&3]
	}
	if head[0]&0x0F != opText {
		return map[string]any{"op": float64(head[0] & 0x0F), "body": string(body)}
	}
	var v map[string]any
	_ = json.Unmarshal(body, &v)
	return v
}

func startServer(t *testing.T, script func(p *peer)) string {
	url, _ := liveServer(t, func(p *peer, _ int32) {
		if setup := p.recv(); setup["setup"] == nil {
			t.Errorf("첫 메시지는 setup 이어야 함: %v", setup)
		}
		p.send(`{"setupComplete":{}}`)
		expectAsk(t, p)
		script(p)
	})
	return url
}

func expectAsk(t *testing.T, p *peer) {
	if in, _ := p.recv()["realtimeInput"].(map[string]any); in["text"] != "계산해 줘" {
		t.Errorf("부탁이 그대로 가야 함: %v", in)
	}
}

// liveServer는 웹소켓 연결을 받아 handle 에 넘긴다. n은 몇 번째 연결인지다.
func liveServer(t *testing.T, handle func(p *peer, n int32)) (string, *atomic.Int32) {
	var conns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != testKey || strings.Contains(r.URL.String(), testKey) {
			t.Error("키는 헤더로만 보내야 함")
		}
		sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n")
		rw.Flush()
		handle(&peer{t: t, rw: rw, raw: conn}, conns.Add(1))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &conns // http 주소로도 업그레이드할 수 있다
}

type fakeRunner struct {
	err   error
	block bool
	delay time.Duration
	seen  []*cua.Shot
	names []string

	nameless bool           // 앞 창이 단추 이름을 안 알려 준다
	missed   map[string]any // 이름을 못 찾은 첫 묶음의 결과
}

func (f *fakeRunner) FastStep(ctx context.Context, _, name string, _ map[string]any, seen *cua.Shot) (map[string]any, *cua.Shot, error) {
	f.names, f.seen = append(f.names, name), append(f.seen, seen)
	time.Sleep(f.delay)
	if f.block {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	if f.err != nil {
		return nil, nil, f.err
	}
	out := map[string]any{"success": true}
	if f.missed != nil {
		out, f.missed = f.missed, nil
	}
	return out, &cua.Shot{Image: []byte(strings.Repeat("사진", 20000)), Mime: "image/jpeg"}, nil
}

func (f *fakeRunner) FrontNames(context.Context, string) []string {
	if f.nameless {
		return nil
	}
	return []string{"Main Menu", "Add"}
}

func testStore(t *testing.T) *Store {
	s := openStore(t.TempDir(), "", func() time.Time { return time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC) })
	s.key = testKey
	return s
}

const openCall = `{"toolCall":{"functionCalls":[{"id":"1","name":"open_app","args":{"name":"Calculator"}}]}}`

func TestRunActsAndReadsThePicture(t *testing.T) {
	url := startServer(t, func(p *peer) {
		p.send(`{"serverContent":{"outputTranscription":{"text":"볼게요. "}}}`)
		// 중간 말이 끝났다는 신호다. 여기서 멈추면 안 된다.
		p.send(`{"serverContent":{"turnComplete":true,"interactionStatus":"IN_PROGRESS"},"usageMetadata":{"promptTokenCount":100,"responseTokenCount":30,"thoughtsTokenCount":10,"promptTokensDetails":[{"modality":"TEXT","tokenCount":100}],"responseTokensDetails":[{"modality":"AUDIO","tokenCount":20}]}}`)
		p.frame(0x80|opPing, []byte("hi"))
		if pong := p.recv(); pong["op"] != float64(opPong) || pong["body"] != "hi" {
			t.Errorf("핑에 답해야 함: %v", pong)
		}
		p.send(openCall)
		reply := p.recv()["toolResponse"].(map[string]any)["functionResponses"].([]any)[0].(map[string]any)
		img := reply["parts"].([]any)[0].(map[string]any)["inlineData"].(map[string]any)
		if raw, err := base64.StdEncoding.DecodeString(img["data"].(string)); reply["id"] != "1" || err != nil || !strings.HasPrefix(string(raw), "사진") {
			t.Errorf("사진은 도구 답 안에 있어야 함: %v", err)
		}
		if _, has := reply["response"].(map[string]any)["clickable_names"]; has {
			t.Error("보통 빠른 모드는 이름 목록을 보내지 않는다")
		}
		// 나뉘어 온 메시지도 하나로 합친다
		last := `{"serverContent":{"outputTranscription":{"text":"음... 잠시만요...46이에요."}}}`
		p.frame(opText, []byte(last[:20]))
		p.frame(0x80|opContinue, []byte(last[20:]))
		p.send(`{"serverContent":{"turnComplete":true,"interactionStatus":"IDLE"},"usageMetadata":{"promptTokenCount":1000,"responseTokenCount":5,"promptTokensDetails":[{"modality":"IMAGE","tokenCount":900}]}}`)
		p.recv()
	})
	s, runner := testStore(t), &fakeRunner{}
	var texts, tools []string
	got, err := s.run(t.Context(), url, runner, "fast-1", "계산해 줘", Mode{}, Hooks{
		Text: func(all string) error { texts = append(texts, all); return nil },
		Tool: func(name string, done bool, _ error) { tools = append(tools, name) },
	})
	if err != nil || got != "46이에요." || len(texts) != 2 || len(tools) != 2 {
		t.Fatalf("got=%q err=%v texts=%v tools=%v", got, err, texts, tools)
	}
	want := Usage{TextIn: 200, ImageIn: 900, TextOut: 25, AudioOut: 20}
	if s.usage.Tokens != want || s.Info().Runs != 1 {
		t.Fatalf("사용량이 다름: %+v", s.usage)
	}
	if usd := (200*0.75 + 900*1.0 + 25*4.5 + 20*12.0) / 1e6; math.Abs(s.Info().USD-usd) > 1e-12 {
		t.Fatalf("금액이 다름: %v", s.Info().USD)
	}
}

func TestRunEndsWithTheWrittenAnswer(t *testing.T) {
	finish := func(id, answer string) string {
		return `{"id":"` + id + `","name":"finish","args":{"answer":"` + answer + `"}}`
	}
	refused := func(p *peer) {
		reply := p.recv()["toolResponse"].(map[string]any)["functionResponses"].([]any)[0].(map[string]any)
		if msg, _ := reply["response"].(map[string]any)["error"].(string); !strings.HasPrefix(msg, "NOT_FINISHED") {
			t.Errorf("마지막 사진을 보기 전의 답은 거절해야 함: %v", reply)
		}
	}
	settleTime = 50 * time.Millisecond
	t.Cleanup(func() { settleTime = 6 * time.Second })
	hold := make(chan struct{})
	url := startServer(t, func(p *peer) {
		// 동작과 함께 온 답, 동작하는 동안 온 답, 빈 답은 사진을 보고 한 말이 아니다.
		p.send(`{"toolCall":{"functionCalls":[{"id":"1","name":"open_app","args":{"name":"Calculator"}},` + finish("2", "45") + `]}}`)
		p.send(`{"toolCall":{"functionCalls":[` + finish("3", "44") + `]}}`)
		p.recv()
		refused(p)
		refused(p)
		p.send(`{"toolCall":{"functionCalls":[` + finish("4", " ") + `]}}`)
		refused(p)
		p.send(`{"serverContent":{"outputTranscription":{"text":"사십육이에요"}}}`)
		// PC가 바쁘면 이 답이 사진을 다 보냈다고 적기 전에 닿아 거절될 수 있다. 진짜 모델처럼 다시 답한다.
		for {
			p.send(`{"toolCall":{"functionCalls":[` + finish("5", "답은 46입니다.") + `]}}`)
			reply := p.recv()["toolResponse"]
			if reply == nil {
				t.Error("사용량이 안 오면 답을 받았다고 알려야 함")
				break
			}
			if raw, _ := json.Marshal(reply); !strings.Contains(string(raw), "NOT_FINISHED") {
				break
			}
		}
		<-hold // 답은 사용량을 기다리지 않고 나가야 한다
		p.send(`{"serverContent":{"turnComplete":true,"interactionStatus":"IDLE"},"usageMetadata":{"promptTokenCount":70,"responseTokenCount":5}}`)
		p.recv()
	})
	s, runner := testStore(t), &fakeRunner{delay: 100 * time.Millisecond}
	var last string
	used := make(chan struct{})
	got, err := s.run(t.Context(), url, runner, "s", "계산해 줘", Mode{}, Hooks{
		Text: func(all string) error { last = all; return nil },
		Used: func() { close(used) },
	})
	if err != nil || got != "답은 46입니다." || last != got || strings.Join(runner.names, ",") != "open_app" {
		t.Fatalf("got=%q last=%q err=%v names=%v", got, last, err, runner.names)
	}
	close(hold)
	select {
	case <-used:
	case <-time.After(3 * time.Second):
		t.Fatal("사용량을 적었다고 알려야 함")
	}
	if want := (Usage{TextIn: 70, TextOut: 5}); s.usage.Tokens != want || s.Info().Runs != 1 {
		t.Fatalf("답 뒤에 온 사용량도 세야 함: %+v", s.usage)
	}
}

// 계산기를 열라고 했는데 머리로만 계산해 답하는 일이 실제로 있었다.
func TestRunAsksOnceToUseTheComputer(t *testing.T) {
	const idle = `{"serverContent":{"outputTranscription":{"text":"4입니다."},"turnComplete":true,"interactionStatus":"IDLE"}}`
	const finish = `{"toolCall":{"functionCalls":[{"id":"1","name":"finish","args":{"answer":"4"}}]}}`
	told := func(v any) bool { s, _ := v.(string); return strings.HasPrefix(s, "NOT_STARTED") }
	for name, script := range map[string]func(p *peer){
		"말로만 답함": func(p *peer) {
			p.send(idle)
			if in, _ := p.recv()["realtimeInput"].(map[string]any); !told(in["text"]) {
				t.Errorf("화면을 쓰라고 해야 함: %v", in)
			}
		},
		"바로 끝냄": func(p *peer) {
			p.send(finish)
			reply := p.recv()["toolResponse"].(map[string]any)["functionResponses"].([]any)[0].(map[string]any)
			if !told(reply["response"].(map[string]any)["error"]) {
				t.Errorf("화면을 쓰라고 해야 함: %v", reply)
			}
		},
	} {
		// 다시 시켜도 화면이 필요 없다고 하면 그 답을 받는다.
		url := startServer(t, func(p *peer) { script(p); p.send(idle); p.recv() })
		if got, err := testStore(t).run(t.Context(), url, &fakeRunner{}, "s", "계산해 줘", Mode{}, Hooks{}); err != nil || got != "4입니다." {
			t.Errorf("%s: got=%q err=%v", name, got, err)
		}
		url = startServer(t, func(p *peer) { script(p); p.send(openCall); p.recv(); p.send(idle); p.recv() })
		runner := &fakeRunner{}
		if _, err := testStore(t).run(t.Context(), url, runner, "s", "계산해 줘", Mode{}, Hooks{}); err != nil || len(runner.names) != 1 {
			t.Errorf("%s: names=%v err=%v", name, runner.names, err)
		}
	}
}

func TestRunStopsForTheUser(t *testing.T) {
	url := startServer(t, func(p *peer) { p.send(openCall); p.recv() })
	if _, err := testStore(t).run(t.Context(), url, &fakeRunner{err: computeruse.ErrStopped}, "s", "계산해 줘", Mode{}, Hooks{}); !errors.Is(err, computeruse.ErrStopped) {
		t.Fatalf("멈추기를 누르면 바로 끝나야 함: %v", err)
	}

	url = startServer(t, func(p *peer) { p.send(openCall); p.recv() })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := testStore(t).run(ctx, url, &fakeRunner{block: true}, "s", "계산해 줘", Mode{}, Hooks{}); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("창을 닫으면 하던 동작도 멈춰야 함: %v %s", err, time.Since(start))
	}
}

func TestRunTellsTheModelWhyAToolFailed(t *testing.T) {
	url := startServer(t, func(p *peer) {
		p.send(openCall)
		reply := p.recv()["toolResponse"].(map[string]any)["functionResponses"].([]any)[0].(map[string]any)
		if msg, _ := reply["response"].(map[string]any)["error"].(string); !strings.Contains(msg, "거절") || reply["parts"] != nil {
			t.Errorf("거절된 이유만 가야 함: %v", reply)
		}
		p.send(`{"serverContent":{"turnComplete":true,"interactionStatus":"IDLE"}}`)
		p.recv()
	})
	if _, err := testStore(t).run(t.Context(), url, &fakeRunner{err: errors.New("거절")}, "s", "계산해 줘", Mode{}, Hooks{}); err != nil {
		t.Fatal(err)
	}
}

func TestRunLimitsCalls(t *testing.T) {
	url := startServer(t, func(p *peer) {
		for range maxCalls + 1 {
			p.send(openCall)
		}
		for p.recv() != nil {
		}
	})
	runner := &fakeRunner{err: errors.New("안 됨")}
	if _, err := testStore(t).run(t.Context(), url, runner, "s", "계산해 줘", Mode{}, Hooks{}); err == nil || len(runner.names) != maxCalls {
		t.Fatalf("정한 횟수에서 멈춰야 함: %d %v", len(runner.names), err)
	}
}

func TestServerErrorsBecomePlainWords(t *testing.T) {
	for name, tc := range map[string]struct {
		err, want error
	}{
		"크레딧 402": {&statusError{402, ""}, ErrNoCredit},
		"크레딧 닫힘":  {&closeError{1011, "Your prepay credits are depleted"}, ErrNoCredit},
		"키 400":   {&statusError{400, "API key not valid"}, ErrBadKey},
		"키 403":   {&statusError{403, ""}, ErrBadKey},
		"한도 429":  {&statusError{429, "You exceeded your current quota, please check your plan and billing details."}, ErrRateLimit},
		"한도 닫힘":   {&closeError{1011, "RESOURCE_EXHAUSTED"}, ErrRateLimit},
		"사용자가 멈춤": {context.Canceled, context.Canceled},
	} {
		if got := explain(tc.err); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	url := startServer(t, func(p *peer) { p.closeWith(1011, "prepay balance is empty") })
	if _, err := testStore(t).run(t.Context(), url, &fakeRunner{}, "s", "계산해 줘", Mode{}, Hooks{}); err != ErrNoCredit {
		t.Fatalf("닫힌 이유를 읽어야 함: %v", err)
	}
	if _, err := openStore(t.TempDir(), "", time.Now).Run(t.Context(), &fakeRunner{}, "s", "x", Mode{}, Hooks{}); err != ErrNoKey {
		t.Fatalf("키가 없으면 연결하지 않아야 함: %v", err)
	}
}

func TestKeyIsCheckedAndKeptPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != testKey {
			http.Error(w, "API key not valid: "+r.Header.Get("x-goog-api-key"), http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	s := openStore(dir, srv.URL, time.Now)
	for _, bad := range []string{"짧음", "AQ.this-key-is-wrong-0123456", "AQ.with space 0123456789abc"} {
		if err := s.SetKey(t.Context(), bad); err != ErrBadKey || s.Info().HasKey {
			t.Fatalf("틀린 키는 저장하면 안 됨: %v", err)
		}
	}
	if err := s.SetKey(t.Context(), " "+testKey+"\n"); err != nil || !s.Info().HasKey {
		t.Fatal(err)
	}
	if st, err := os.Stat(s.keyPath()); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("키 파일은 나만 읽을 수 있어야 함: %v %v", st, err)
	}
	if raw, _ := json.Marshal(s.Info()); strings.Contains(string(raw), "test-key") {
		t.Fatal("상태에 키가 들어 있으면 안 됨")
	}
	if !openStore(dir, srv.URL, time.Now).Info().HasKey {
		t.Fatal("다시 켜도 키를 기억해야 함")
	}
	if err := s.ClearKey(); err != nil || s.Info().HasKey || s.ClearKey() != nil {
		t.Fatal("키를 지울 수 있어야 함")
	}
}

func TestUsageStartsOverEachMonth(t *testing.T) {
	now := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	s := openStore(dir, "", func() time.Time { return now })
	s.record(Usage{TextIn: 1_000_000})
	s.record(Usage{AudioOut: 1_000_000})
	if got := openStore(dir, "", func() time.Time { return now }).Info(); got.Runs != 2 || math.Abs(got.USD-12.75) > 1e-9 {
		t.Fatalf("이번 달 합계가 다름: %+v", got)
	}
	now = now.Add(2 * time.Hour)
	if got := s.Info(); got.Runs != 0 || got.USD != 0 {
		t.Fatalf("달이 바뀌면 0부터여야 함: %+v", got)
	}
	if s.record(Usage{TextIn: 1}); s.Info().Runs != 1 {
		t.Fatal("새 달은 한 번부터 세야 함")
	}
}

func TestFillerIsDropped(t *testing.T) {
	for in, want := range map[string]string{
		"hmm... hang on...The answer is 46.": "The answer is 46.",
		"어... 어디 보자...답은 849입니다.":            "답은 849입니다.",
		"음… 답은 3입니다.":                        "답은 3입니다.",
		"답은 3.14입니다. 더 할까요...":               "답은 3.14입니다. 더 할까요...",
		"잠시만요...":                            "잠시만요...",
	} {
		var sp speech
		sp.add(in)
		if got := sp.String(); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}
