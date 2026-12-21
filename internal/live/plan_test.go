package live

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func setupParts(t *testing.T, mode Mode) (model, text string, gen obj, item obj) {
	t.Helper()
	s := setupMessage(mode)["setup"].(obj)
	gen = s["generationConfig"].(obj)
	text = s["systemInstruction"].(obj)["parts"].([]obj)[0]["text"].(string)
	for _, f := range s["tools"].([]obj)[0]["functionDeclarations"].([]obj) {
		if f["name"] == "computer_actions" {
			item = f["parameters"].(obj)["properties"].(obj)["actions"].(obj)["items"].(obj)["properties"].(obj)
		}
	}
	return s["model"].(string), text, gen, item
}

func TestPlanModeSetup(t *testing.T) {
	model, text, gen, item := setupParts(t, Mode{Plan: true})
	if model != "models/gemini-4-live" || gen["thinkingConfig"] != nil {
		t.Fatalf("계획 모드는 생각을 끈 gemini-4-live 여야 함: %s %v", model, gen)
	}
	if strings.Contains(text, planSentence) || !strings.Contains(text, "click it by target") || !strings.Contains(text, "do not call the open_app or take_screenshot tool first") {
		t.Fatalf("계획 안내로 바뀌어야 함: %s", text)
	}
	if item["target"] == nil {
		t.Fatal("동작에 target 이 있어야 함")
	}

	model, text, gen, item = setupParts(t, Mode{})
	if model != "models/gemini-live-1" || gen["thinkingConfig"] == nil || text != instruction || item["target"] != nil {
		t.Fatalf("보통 빠른 모드는 그대로여야 함: %s %v", model, gen)
	}
}

// 생각을 끄면 도구를 부를 때마다 차례가 끝난다. 거기서 멈추면 계산을 반만 하고 끝난다(시험에서 실제로 그랬다).
func TestPlanRunKeepsGoingAfterEachTurnEnds(t *testing.T) {
	defer func(q time.Duration) { planQuiet = q }(planQuiet)
	planQuiet = 300 * time.Millisecond
	const turnEnd = `{"serverContent":{"turnComplete":true}}`
	const act = `{"toolCall":{"functionCalls":[{"id":"%s","name":"computer_actions","args":{"actions":[{"action":"click","target":"1"}]}}]}}`
	url := startServer(t, func(p *peer) {
		p.send(strings.Replace(act, "%s", "1", 1))
		p.send(turnEnd) // 도구 답을 보내기 전에 끝난 차례다. 이것으로는 기다리기 시작하지 않는다
		reply := p.recv()["toolResponse"].(map[string]any)["functionResponses"].([]any)[0].(map[string]any)
		if names, _ := reply["response"].(map[string]any)["clickable_names"].([]any); len(names) != 2 || names[0] != "Main Menu" {
			t.Errorf("계획 모드는 사진과 함께 누를 수 있는 이름을 알려야 함: %v", reply["response"])
		}
		time.Sleep(2 * planQuiet)
		p.send(strings.Replace(act, "%s", "2", 1))
		p.send(turnEnd)
		p.recv()
		time.Sleep(planQuiet / 3)
		p.send(turnEnd) // 답을 받은 뒤에 끝났지만 곧 다음 호출이 온다
		time.Sleep(planQuiet / 3)
		p.send(strings.Replace(act, "%s", "3", 1))
		p.send(turnEnd)
		p.recv()
		p.send(`{"serverContent":{"outputTranscription":{"text":"46이에요."}}}`)
		p.send(turnEnd) // finish 없이 멈췄다. 조용하면 끝낸다
		p.recv()
	})
	runner := &fakeRunner{delay: 50 * time.Millisecond}
	start := time.Now()
	got, err := testStore(t).run(t.Context(), url, runner, "s", "계산해 줘", Mode{Plan: true}, Hooks{})
	if err != nil || got != "46이에요." || len(runner.names) != 3 {
		t.Fatalf("세 번 다 하고 끝나야 함: got=%q err=%v names=%v", got, err, runner.names)
	}
	if d := time.Since(start); d < planQuiet || d > 5*time.Second {
		t.Fatalf("조용해진 뒤 잠깐만 기다려야 함: %v", d)
	}
}

func TestWarmConnectionMatchesTheMode(t *testing.T) {
	models := make(chan string, 4)
	url, conns := liveServer(t, func(p *peer, n int32) {
		setup, _ := p.recv()["setup"].(map[string]any)
		models <- setup["model"].(string)
		p.send(`{"setupComplete":{}}`)
		if n == 1 {
			p.recv() // 버려질 연결이다
			return
		}
		expectAsk(t, p)
		acts(p)
	})
	s := testStore(t)
	s.warmAt(url, Mode{Plan: true})
	readyWarm(t, s)
	if _, err := s.run(t.Context(), url, &fakeRunner{}, "s", "계산해 줘", Mode{}, Hooks{}); err != nil {
		t.Fatal(err)
	}
	if n := conns.Load(); n != 2 || <-models != "models/gemini-4-live" || <-models != "models/gemini-live-1" {
		t.Fatalf("모드가 다른 미리 연 연결은 버리고 새로 열어야 함: %d번 연결", n)
	}
}

// 이름을 안 알려 주는 앱에서 생각을 끈 모델이 자리로 누르면 빗나간다. 보통 빠른 모드가 이어받아야 한다.
func TestPlanHandsNamelessAppsToFastMode(t *testing.T) {
	const act = `{"toolCall":{"functionCalls":[{"id":"1","name":"computer_actions","args":{"actions":[%s]}}]}}`
	const look = `{"toolCall":{"functionCalls":[{"id":"0","name":"take_screenshot","args":{}}]}}`
	for name, tc := range map[string]struct {
		first  []string // 계획 모델이 부르는 것
		missed map[string]any
		ran    string // 실제로 실행한 도구
		note   string // 이어받는 모델이 알아야 하는 것
	}{
		"이름을 못 찾음": {
			[]string{strings.Replace(act, "%s", `{"action":"open_app","name":"Slack"},{"action":"click","target":"Send"}`, 1)},
			obj{"error": "no element named Send", "completed": 1}, "computer_actions,take_screenshot", `"completed":1`,
		},
		"자리로 누르려 함": {
			[]string{look, strings.Replace(act, "%s", `{"action":"click","x":10,"y":10}`, 1)},
			nil, "take_screenshot,take_screenshot", "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			url, conns := liveServer(t, func(p *peer, n int32) {
				model := p.recv()["setup"].(map[string]any)["model"]
				p.send(`{"setupComplete":{}}`)
				text, _ := p.recv()["realtimeInput"].(map[string]any)["text"].(string)
				if n == 1 {
					for i, call := range tc.first {
						p.send(call)
						if i < len(tc.first)-1 {
							p.recv()
						}
					}
					p.recv()
					return
				}
				if model != "models/gemini-live-1" || !strings.HasPrefix(text, "계산해 줘") || !strings.Contains(text, tc.note) || (tc.note == "") != (text == "계산해 줘") {
					t.Errorf("보통 빠른 모드가 부탁과 한 일을 받아야 함: %v %q", model, text)
				}
				p.send(look)
				p.recv()
				p.send(`{"serverContent":{"outputTranscription":{"text":"보냈어요."}}}`)
				p.send(`{"serverContent":{"turnComplete":true}}`)
				p.recv()
			})
			runner := &fakeRunner{nameless: true, missed: tc.missed}
			got, err := testStore(t).run(t.Context(), url, runner, "s", "계산해 줘", Mode{Plan: true}, Hooks{})
			if err != nil || got != "보냈어요." || conns.Load() != 2 || strings.Join(runner.names, ",") != tc.ran {
				t.Fatalf("got=%q err=%v 연결=%d 실행=%v", got, err, conns.Load(), runner.names)
			}
			if last := runner.seen[len(runner.seen)-1]; last != nil {
				t.Error("이어받은 모델은 앞 모델이 본 사진의 자리를 쓰면 안 됨")
			}
		})
	}
}

// 키보드만 쓰는 일은 이름이 없어도 잘 된다. 넘기면 느려지기만 한다.
func TestPlanKeepsKeyboardWorkInNamelessApps(t *testing.T) {
	url := startServer(t, func(p *peer) {
		for _, keys := range []string{`{"action":"open_app","name":"Slack"},{"action":"type","text":"1"}`, `{"action":"press_key","key":"Return"}`} {
			p.send(`{"toolCall":{"functionCalls":[{"id":"1","name":"computer_actions","args":{"actions":[` + keys + `]}}]}}`)
			p.recv()
		}
		p.send(`{"toolCall":{"functionCalls":[{"id":"2","name":"finish","args":{"answer":"됐어요."}}]}}`)
		p.recv()
	})
	settleTime = 50 * time.Millisecond
	t.Cleanup(func() { settleTime = 6 * time.Second })
	used := make(chan struct{})
	runner := &fakeRunner{nameless: true}
	got, err := testStore(t).run(t.Context(), url, runner, "s", "계산해 줘", Mode{Plan: true}, Hooks{Used: func() { close(used) }})
	if err != nil || got != "됐어요." || len(runner.names) != 2 {
		t.Fatalf("got=%q err=%v names=%v", got, err, runner.names)
	}
	<-used
}

func TestWebToolOnlyWhenChromeIsOn(t *testing.T) {
	for _, plan := range []bool{false, true} {
		for _, web := range []bool{false, true} {
			raw, err := json.Marshal(setupMessage(Mode{Plan: plan, Web: web}))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(raw), "web_actions"); got != web {
				t.Fatalf("계획=%v 크롬=%v 인데 web_actions 가 보임=%v", plan, web, got)
			}
		}
	}
}
