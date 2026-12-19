// Package live는 Gemini Live API(실시간)로 컴퓨터 사용 작업을 빠르게 처리한다.
package live

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const maxMessage = 32 << 20

const (
	opContinue = 0x0
	opText     = 0x1
	opBinary   = 0x2
	opClose    = 0x8
	opPing     = 0x9
	opPong     = 0xA
)

// statusError는 연결하기 전에 서버가 돌려준 HTTP 오류다.
type statusError struct {
	code int
	body string
}

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.code, e.body) }

// closeError는 서버가 웹소켓을 닫으며 알려 준 이유다.
type closeError struct {
	code   int
	reason string
}

func (e *closeError) Error() string { return fmt.Sprintf("연결 종료 %d: %s", e.code, e.reason) }

// wsConn은 이 패키지에 필요한 만큼만 만든 웹소켓(RFC 6455) 클라이언트다.
// 닫힌 이유를 읽어야 크레딧이 떨어졌는지 알 수 있는데 x/net/websocket 은 그것을 버린다.
type wsConn struct {
	rwc io.ReadWriteCloser
	br  *bufio.Reader
	mu  sync.Mutex
}

func dial(ctx context.Context, url, key string) (*wsConn, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	wsKey := base64.StdEncoding.EncodeToString(nonce)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", wsKey)
	req.Header.Set("x-goog-api-key", key)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, &statusError{code: resp.StatusCode, body: strings.TrimSpace(string(body))}
	}
	rwc, ok := resp.Body.(io.ReadWriteCloser)
	sum := sha1.Sum([]byte(wsKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if !ok || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		resp.Body.Close()
		return nil, errors.New("웹소켓 연결 응답이 올바르지 않습니다")
	}
	return &wsConn{rwc: rwc, br: bufio.NewReaderSize(rwc, 64<<10)}, nil
}

func (c *wsConn) write(op byte, payload []byte) error {
	frame := make([]byte, 0, len(payload)+14)
	frame = append(frame, 0x80|op)
	switch n := len(payload); {
	case n < 126:
		frame = append(frame, 0x80|byte(n))
	case n <= 0xFFFF:
		frame = binary.BigEndian.AppendUint16(append(frame, 0x80|126), uint16(n))
	default:
		frame = binary.BigEndian.AppendUint64(append(frame, 0x80|127), uint64(n))
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	frame = append(frame, mask[:]...)
	for i, b := range payload {
		frame = append(frame, b^mask[i&3])
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.rwc.Write(frame)
	return err
}

// read는 메시지 하나를 다 모아 돌려준다. 핑에는 알아서 답한다.
func (c *wsConn) read() ([]byte, error) {
	var msg []byte
	for {
		var head [2]byte
		if _, err := io.ReadFull(c.br, head[:]); err != nil {
			return nil, err
		}
		size := uint64(head[1] & 0x7F)
		var ext [8]byte
		switch size {
		case 126:
			if _, err := io.ReadFull(c.br, ext[6:]); err != nil {
				return nil, err
			}
			size = binary.BigEndian.Uint64(ext[:])
		case 127:
			if _, err := io.ReadFull(c.br, ext[:]); err != nil {
				return nil, err
			}
			size = binary.BigEndian.Uint64(ext[:])
		}
		if head[1]&0x80 != 0 || size > maxMessage || uint64(len(msg))+size > maxMessage {
			return nil, errors.New("웹소켓 메시지 형식이 올바르지 않습니다")
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return nil, err
		}
		switch head[0] & 0x0F {
		case opContinue, opText, opBinary:
			msg = append(msg, payload...)
			if head[0]&0x80 != 0 {
				return msg, nil
			}
		case opPing:
			if err := c.write(opPong, payload); err != nil {
				return nil, err
			}
		case opClose:
			e := &closeError{code: 1005}
			if len(payload) >= 2 {
				e.code, e.reason = int(binary.BigEndian.Uint16(payload)), string(payload[2:])
			}
			return nil, e
		}
	}
}

// close는 정상 종료를 알리고 끊는다. 상대가 응답하지 않아도 오래 붙잡지 않는다.
func (c *wsConn) close() {
	done := make(chan struct{})
	go func() {
		_ = c.write(opClose, binary.BigEndian.AppendUint16(nil, 1000))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
	}
	_ = c.rwc.Close()
}
