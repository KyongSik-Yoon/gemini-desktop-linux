package live

import (
	"strings"
	"testing"
	"time"
)

func setupParts(t *testing.T, plan bool) (model, text string, gen obj, item obj) {
	t.Helper()
	s := setupMessage(plan)["setup"].(obj)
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
	model, text, gen, item := setupParts(t, true)
	if model != "models/gemini-4-live" || gen["thinkingConfig"] != nil {
		t.Fatalf("계획 모드는 생각을 끈 gemini-4-live 여야 함: %s %v", model, gen)
	}
	if strings.Contains(text, planSentence) || !strings.Contains(text, "click it by target") || !strings.Contains(text, "do not call the open_app or take_screenshot tool first") {
		t.Fatalf("계획 안내로 바뀌어야 함: %s", text)
	}
	if item["target"] == nil {
		t.Fatal("동작에 target 이 있어야 함")
	}

	model, text, gen, item = setupParts(t, false)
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
	got, err := testStore(t).run(t.Context(), url, runner, "s", "계산해 줘", true, Hooks{})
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
	s.warmAt(url, true)
	readyWarm(t, s)
	if _, err := s.run(t.Context(), url, &fakeRunner{}, "s", "계산해 줘", false, Hooks{}); err != nil {
		t.Fatal(err)
	}
	if n := conns.Load(); n != 2 || <-models != "models/gemini-4-live" || <-models != "models/gemini-live-1" {
		t.Fatalf("모드가 다른 미리 연 연결은 버리고 새로 열어야 함: %d번 연결", n)
	}
}
