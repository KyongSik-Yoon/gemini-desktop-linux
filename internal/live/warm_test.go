package live

import (
	"sync/atomic"
	"testing"
	"time"
)

const idle = `{"serverContent":{"turnComplete":true,"interactionStatus":"IDLE"}}`

func held(s *Store) *warmConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.warm
}

// readyWarm은 미리 여는 연결이 다 열릴 때까지 기다린다.
func readyWarm(t *testing.T, s *Store) *warmConn {
	t.Helper()
	w := held(s)
	if w == nil {
		t.Fatal("미리 연 연결이 없음")
	}
	select {
	case <-w.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("미리 여는 연결이 열리지 않음")
	}
	if w.err != nil {
		t.Fatal(w.err)
	}
	return w
}

// acts는 도구를 한 번 쓰고 끝나는 모델이다.
func acts(p *peer) {
	p.send(openCall)
	p.recv()
	p.send(idle)
	p.recv()
}

func TestWarmConnectionIsUsed(t *testing.T) {
	url, conns := liveServer(t, func(p *peer, _ int32) {
		if setup := p.recv(); setup["setup"] == nil {
			t.Errorf("첫 메시지는 setup 이어야 함: %v", setup)
		}
		p.send(`{"setupComplete":{}}`)
		expectAsk(t, p)
		acts(p)
	})
	s := testStore(t)
	s.warmAt(url, Mode{})
	s.warmAt(url, Mode{}) // 새것이면 또 열지 않는다
	readyWarm(t, s)
	if _, err := s.run(t.Context(), url, &fakeRunner{}, "s", "계산해 줘", Mode{}, Hooks{}); err != nil {
		t.Fatal(err)
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("미리 연 연결 하나만 써야 함: %d번 연결", n)
	}
	if held(s) != nil {
		t.Fatal("쓴 연결은 칸에서 빠져야 함")
	}
}

func TestDroppedWarmConnectionIsReplaced(t *testing.T) {
	for name, dropAfterAsk := range map[string]bool{"꺼내기 전에 끊김": false, "부탁을 보낸 뒤 끊김": true} {
		t.Run(name, func(t *testing.T) {
			var asks atomic.Int32
			url, conns := liveServer(t, func(p *peer, n int32) {
				p.recv()
				p.send(`{"setupComplete":{}}`)
				if n == 1 && !dropAfterAsk {
					p.closeWith(1001, "idle")
					return
				}
				expectAsk(t, p)
				asks.Add(1)
				if n == 1 {
					p.closeWith(1001, "going away")
					return
				}
				acts(p)
			})
			s := testStore(t)
			s.warmAt(url, Mode{})
			w := readyWarm(t, s)
			if !dropAfterAsk {
				<-w.conn.down
			}
			runner := &fakeRunner{}
			if _, err := s.run(t.Context(), url, runner, "s", "계산해 줘", Mode{}, Hooks{}); err != nil {
				t.Fatal(err)
			}
			if conns.Load() != 2 || len(runner.names) != 1 {
				t.Fatalf("새로 열어 한 번만 해야 함: 연결 %d번, 동작 %v", conns.Load(), runner.names)
			}
			if dropAfterAsk && asks.Load() != 2 {
				t.Fatalf("새 연결에 부탁을 다시 보내야 함: %d번", asks.Load())
			}
		})
	}
}

func TestWarmConnectionIsClosedWhenUnused(t *testing.T) {
	closed := make(chan int32, 4)
	url, _ := liveServer(t, func(p *peer, n int32) {
		p.recv()
		p.send(`{"setupComplete":{}}`)
		if m := p.recv(); m != nil && m["op"] != float64(opClose) {
			t.Errorf("아무것도 보내지 말고 닫아야 함: %v", m)
		}
		closed <- n
	})
	wait := func(why string) {
		t.Helper()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Fatal(why)
		}
	}
	s := testStore(t)

	s.warmAt(url, Mode{})
	s.Cool()
	wait("창을 닫으면 연결도 닫아야 함")

	s.warmAt(url, Mode{})
	readyWarm(t, s)
	if s.takeWarm(t.Context(), url, "다른 키", Mode{}) != nil {
		t.Fatal("키가 바뀌면 미리 연 연결을 쓰지 않아야 함")
	}
	wait("키가 바뀌면 옛 연결을 닫아야 함")

	old := warmTTL
	warmTTL = 50 * time.Millisecond
	t.Cleanup(func() { warmTTL = old })
	s.warmAt(url, Mode{})
	wait("오래 안 쓰면 서버가 끊기 전에 닫아야 함")
	if held(s) != nil {
		t.Fatal("닫은 연결은 칸에서 빠져야 함")
	}

	s.mu.Lock()
	s.key = ""
	s.mu.Unlock()
	s.warmAt(url, Mode{})
	if held(s) != nil {
		t.Fatal("키가 없으면 미리 열지 않아야 함")
	}
}
