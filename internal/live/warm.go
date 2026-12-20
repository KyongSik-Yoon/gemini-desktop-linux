package live

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// setupWait는 설정을 보낸 뒤 서버가 준비됐다고 할 때까지 기다리는 시간이다.
const setupWait = 15 * time.Second

var errSetupTimeout = errors.New("서버가 설정에 답하지 않음")

// warmTTL만큼만 미리 연 연결을 둔다. 서버는 120초 동안 아무것도 안 오면 끊는다. 시험에서 줄인다.
var warmTTL = 90 * time.Second

// liveConn은 설정까지 마친 실시간 연결이다. 받은 메시지는 따로 도는 읽기가 events 로 넘긴다.
type liveConn struct {
	ws     *wsConn
	events chan event
	gone   chan struct{} // 우리가 닫았다
	down   chan struct{} // 읽기가 멈췄다
	once   sync.Once
}

// connect는 연결하고 설정을 보낸 뒤 서버가 준비될 때까지 기다린다.
// 설정만 보내는 동안은 요금이 들지 않는다. 토큰은 부탁과 대답이 오가는 차례마다 센다.
func connect(ctx context.Context, url, key string, plan bool) (*liveConn, error) {
	ws, err := dial(ctx, url, key)
	if err != nil {
		return nil, explain(err)
	}
	c := &liveConn{ws: ws, events: make(chan event, 256), gone: make(chan struct{}), down: make(chan struct{})}
	go c.readLoop()
	if err := c.send(setupMessage(plan)); err != nil {
		c.close()
		return nil, err
	}
	limit := time.NewTimer(setupWait)
	defer limit.Stop()
	for {
		select {
		case ev := <-c.events:
			if ev.err != nil {
				c.close()
				return nil, explain(ev.err)
			}
			if ev.msg.SetupComplete != nil {
				return c, nil
			}
		case <-limit.C:
			c.close()
			return nil, explain(errSetupTimeout)
		case <-ctx.Done():
			c.close()
			return nil, ctx.Err()
		}
	}
}

func (c *liveConn) readLoop() {
	defer close(c.down)
	for {
		raw, err := c.ws.read()
		ev := event{err: err, at: time.Now()}
		if err == nil {
			ev.msg = &serverMessage{}
			ev.err = json.Unmarshal(raw, ev.msg)
		}
		select {
		case c.events <- ev:
		case <-c.gone:
			return
		}
		if ev.err != nil {
			return
		}
	}
}

func (c *liveConn) send(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return explain(c.ws.write(opText, raw))
}

// alive는 서버가 아직 연결을 끊지 않았는지다.
func (c *liveConn) alive() bool {
	select {
	case <-c.down:
		return false
	default:
		return true
	}
}

func (c *liveConn) close() {
	c.once.Do(func() {
		close(c.gone)
		c.ws.close()
	})
}

// warmConn은 부탁이 오기 전에 미리 열고 있는 연결이다.
type warmConn struct {
	key, url string
	plan     bool // 계획 모드는 모델과 설정이 달라 따로 연다
	born     time.Time
	expire   *time.Timer
	ready    chan struct{}
	conn     *liveConn // ready 가 닫힌 뒤에만 읽는다
	err      error
}

// Warm은 작은 창이 열렸을 때 연결과 설정을 미리 해 둔다. 부탁을 보낼 때 연결 시간(0.5~0.7초)이 빠진다.
// 이미 열어 둔 것이 아직 새것이면 그대로 둔다. plan이면 계획 모드 설정으로 연다.
func (s *Store) Warm(plan bool) { s.warmAt(endpoint, plan) }

func (s *Store) warmAt(url string, plan bool) {
	s.mu.Lock()
	key := s.key
	if key == "" {
		s.mu.Unlock()
		return
	}
	if w := s.warm; w != nil && w.key == key && w.url == url && w.plan == plan && time.Since(w.born) < warmTTL/2 {
		s.mu.Unlock()
		return
	}
	old := s.warm
	w := &warmConn{key: key, url: url, plan: plan, born: time.Now(), ready: make(chan struct{})}
	w.expire = time.AfterFunc(warmTTL, func() { s.dropWarm(w) })
	s.warm = w
	s.mu.Unlock()
	old.discard()
	go func() {
		// 부탁이 이 연결을 넘겨받아 계속 쓰므로 끝나는 시간이 있는 ctx 를 쓰지 않는다.
		// 연결과 설정에 걸리는 시간은 httpClient 와 setupWait 가 묶는다.
		w.conn, w.err = connect(context.Background(), url, key, plan)
		close(w.ready)
	}()
}

// Cool은 미리 열어 둔 연결을 닫는다. 부탁 없이 작은 창을 닫았을 때 부른다.
func (s *Store) Cool() {
	s.mu.Lock()
	w := s.warm
	s.warm = nil
	s.mu.Unlock()
	w.discard()
}

func (s *Store) dropWarm(w *warmConn) {
	s.mu.Lock()
	mine := s.warm == w
	if mine {
		s.warm = nil
	}
	s.mu.Unlock()
	if mine {
		w.discard()
	}
}

// takeWarm은 미리 열어 둔 연결을 꺼낸다. 아직 여는 중이면 기다린다. 쓸 수 없으면 nil 이다.
func (s *Store) takeWarm(ctx context.Context, url, key string, plan bool) *liveConn {
	s.mu.Lock()
	w := s.warm
	s.warm = nil
	s.mu.Unlock()
	if w == nil {
		return nil
	}
	w.expire.Stop()
	if w.key != key || w.url != url || w.plan != plan {
		w.discard()
		return nil
	}
	select {
	case <-w.ready:
	case <-ctx.Done():
		w.discard()
		return nil
	}
	if w.err != nil || !w.conn.alive() {
		w.discard()
		return nil
	}
	return w.conn
}

// discard는 연결이 다 열리기를 기다렸다가 닫는다. 부르는 쪽은 기다리지 않는다.
func (w *warmConn) discard() {
	if w == nil {
		return
	}
	w.expire.Stop()
	go func() {
		<-w.ready
		if w.conn != nil {
			w.conn.close()
		}
	}()
}
