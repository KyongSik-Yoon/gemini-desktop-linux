package chrome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/config"
)

const testKey = "test-key-0123456789abcdef"

// fakeHelper는 가짜 Playwright 도우미다. 고정 코드를 돌리라고 하면 answers를 차례로 준다.
type fakeHelper struct {
	answers []string
	codes   []string
	tools   []string
	servers []config.MCPServerConfig
	closed  int
	err     error
	onRun   func()
}

func text(s string) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}}
}

func result(v any) string {
	raw, _ := json.Marshal(v)
	return "### Result\n" + string(raw) + "\n### Ran Playwright code\n```js\nawait (...)\n```"
}

func (f *fakeHelper) CallOnce(_ context.Context, sc config.MCPServerConfig, tool string, args map[string]any) (map[string]any, error) {
	f.tools, f.servers = append(f.tools, tool), append(f.servers, sc)
	if tool != "browser_run_code_unsafe" {
		return text("### Result\n"), nil
	}
	f.codes = append(f.codes, args["code"].(string))
	if f.onRun != nil {
		f.onRun()
	}
	if f.err != nil {
		return nil, f.err
	}
	next := f.answers[0]
	f.answers = f.answers[1:]
	return text(next), nil
}

func (f *fakeHelper) CloseStdio(string) { f.closed++ }

// start는 켜져 있는 크롬과 열쇠가 있는 상태를 만든다.
func start(t *testing.T, f *fakeHelper, desktop Desktop) *Controller {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	dir, profile := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(profile, "Default", "Extensions", extensionID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fmt.Sprintf("my-pc-%d", os.Getpid()), filepath.Join(profile, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	c := open(dir, profile, f, desktop)
	if err := c.SetKey(testKey); err != nil {
		t.Fatal(err)
	}
	return c
}

func do(acts ...map[string]any) map[string]any {
	list := make([]any, len(acts))
	for i, a := range acts {
		list[i] = a
	}
	return map[string]any{"actions": list}
}

func click(target string) map[string]any { return map[string]any{"action": "click", "target": target} }

var samplePage = &page{URL: "https://example.com/a", Title: "바구니", Text: `- button "담기" [ref=e3]`}

func TestRunReturnsThePageInOneCall(t *testing.T) {
	f := &fakeHelper{answers: []string{result(outcome{Done: 2, Page: samplePage})}}
	c := start(t, f, Desktop{})
	res, err := c.Run(context.Background(), do(map[string]any{"action": "open", "url": "example.com"}, click("담기")))
	if err != nil {
		t.Fatal(err)
	}
	if res["completed"] != 2 || res["error"] != nil || res["title"] != "바구니" || res["url"] != "https://example.com/a" || res["page"] != `- button "담기" [ref=e3]` {
		t.Fatalf("결과가 다름: %v", res)
	}
	if got := strings.Join(f.tools, " "); got != "browser_run_code_unsafe" {
		t.Fatalf("도우미를 부른 순서: %s", got)
	}
	sc := f.servers[0]
	if sc.Env[keyEnv] != testKey || strings.Contains(strings.Join(sc.Args, " "), testKey) || !strings.Contains(strings.Join(sc.Args, " "), helperPackage) {
		t.Fatalf("열쇠는 환경 변수로만 준다: %v", sc.Args)
	}
	if _, err := os.Stat(c.outputDir()); !os.IsNotExist(err) {
		t.Fatal("페이지 내용이 디스크에 남음")
	}
}

// Gemini가 준 값은 무엇이든 글자로만 들어가야 한다. 코드가 되면 이 PC에서 아무거나 돌릴 수 있다.
func TestValuesNeverBecomeCode(t *testing.T) {
	nasty := "\"); require('child_process').exec('x'); (\"\\ ` ${1+1} \u2028 </script> __INPUT__ JSON.parse(__INPUT__)\n'"
	src, err := script([]action{{Action: "fill", Target: nasty, Text: nasty}})
	if err != nil {
		t.Fatal(err)
	}
	before, after, ok := strings.Cut(actionsJS, "JSON.parse(__INPUT__)")
	if !ok || strings.Contains(after, "JSON.parse(__INPUT__)") {
		t.Fatal("값이 들어갈 자리는 하나여야 함")
	}
	inner, ok1 := strings.CutPrefix(src, before+"JSON.parse(")
	inner, ok2 := strings.CutSuffix(inner, ")"+after)
	if !ok1 || !ok2 {
		t.Fatal("고정 코드가 바뀜")
	}
	var literal string // 글자 하나로 끝나지 않으면 여기서 오류가 난다
	if err := json.Unmarshal([]byte(inner), &literal); err != nil {
		t.Fatalf("글자 하나가 아님: %v", err)
	}
	var in struct{ Actions []action }
	if err := json.Unmarshal([]byte(literal), &in); err != nil || in.Actions[0].Text != nasty || in.Actions[0].Target != nasty {
		t.Fatalf("값이 그대로 전해지지 않음: %v %+v", err, in)
	}
	if strings.ContainsAny(inner, "\u2028\n") {
		t.Fatal("줄이 바뀌는 글자가 그대로 남음")
	}
}

func TestBadRequestsDoNothing(t *testing.T) {
	many := make([]map[string]any, maxActions+1)
	for i := range many {
		many[i] = click("a")
	}
	for name, args := range map[string]map[string]any{
		"파일":     do(map[string]any{"action": "open", "url": "file:///etc/passwd"}),
		"크롬 설정":  do(map[string]any{"action": "open", "url": "chrome://settings"}),
		"코드 주소":  do(map[string]any{"action": "open", "url": "javascript:alert(1)"}),
		"모르는 동작": do(map[string]any{"action": "evaluate", "code": "1"}),
		"뒤가 틀림":  do(click("담기"), map[string]any{"action": "click"}),
		"없음":     {},
		"너무 많음":  do(many...),
	} {
		f := &fakeHelper{}
		if _, err := start(t, f, Desktop{}).Run(context.Background(), args); err == nil || !strings.Contains(err.Error(), "Nothing was done") {
			t.Errorf("%s: 거절해야 함: %v", name, err)
		}
		if len(f.tools) != 0 {
			t.Errorf("%s: 도우미를 부름: %v", name, f.tools)
		}
	}
}

func TestStopsAndReportsWithoutPressingAgain(t *testing.T) {
	f := &fakeHelper{answers: []string{result(outcome{Done: 1, Code: "NO_CHANGE", Error: "pressing changed nothing", Dialogs: []string{"confirm: 지울까요?"}, Page: samplePage})}}
	res, err := start(t, f, Desktop{}).Run(context.Background(), do(click("담기"), click("보내기")))
	if err != nil || res["completed"] != 1 || res["error"] != "NO_CHANGE: pressing changed nothing" || len(res["dialogs"].([]string)) != 1 {
		t.Fatalf("res=%v err=%v", res, err)
	}
	if len(f.codes) != 1 {
		t.Fatalf("다시 누르면 안 됨: %d번", len(f.codes))
	}
}

func TestBrokenHelperIsNotRetriedAndHidesTheKey(t *testing.T) {
	f := &fakeHelper{err: errors.New("exit: token " + testKey)}
	_, err := start(t, f, Desktop{}).Run(context.Background(), do(click("담기")))
	if err == nil || strings.Contains(err.Error(), testKey) || !strings.Contains(err.Error(), "may or may not") {
		t.Fatalf("err=%v", err)
	}
	if len(f.codes) != 1 {
		t.Fatalf("다시 부르면 단추를 두 번 누를 수 있음: %d번", len(f.codes))
	}
}

func TestKeyIsRemovedFromPageText(t *testing.T) {
	f := &fakeHelper{answers: []string{result(outcome{Done: 1, Page: &page{Text: testKey}})}}
	res, err := start(t, f, Desktop{}).Run(context.Background(), do(click("담기")))
	if err != nil || strings.Contains(fmt.Sprint(res), testKey) {
		t.Fatalf("열쇠가 Gemini에게 감: %v %v", res, err)
	}
}

func TestStoppedTaskEndsAtOnce(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakeHelper{err: context.Canceled, onRun: cancel}
	if _, err := start(t, f, Desktop{}).Run(ctx, do(click("담기"))); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if len(f.tools) != 1 {
		t.Fatalf("멈춘 뒤에도 도우미를 부름: %v", f.tools)
	}
}

func TestHiddenChromeIsShownOnlyForTheRest(t *testing.T) {
	f := &fakeHelper{answers: []string{
		result(outcome{Done: 1, Code: "HIDDEN", Error: "not visible"}), result(true), result(outcome{Done: 1, Page: samplePage}),
	}}
	restored := 0
	c := start(t, f, Desktop{Reveal: func(_ context.Context, shown func() bool) (func(), error) {
		if !shown() {
			t.Fatal("우리 탭이 보이는데 아니라고 함")
		}
		return func() { restored++ }, nil
	}})
	strict := click("진짜만")
	strict["real"] = true
	res, err := c.Run(context.Background(), do(click("담기"), strict))
	if err != nil || res["completed"] != 2 || res["error"] != nil || restored != 1 {
		t.Fatalf("res=%v err=%v 되돌림=%d", res, err, restored)
	}
	if last := f.codes[len(f.codes)-1]; strings.Contains(last, "담기") || !strings.Contains(last, "진짜만") {
		t.Fatal("이미 한 동작을 다시 보냄")
	}

	f.answers = []string{result(outcome{Code: "HIDDEN", Error: "not visible"})}
	c.desktop.Reveal = func(context.Context, func() bool) (func(), error) { return nil, errors.New("같은 모니터") }
	if res, err = c.Run(context.Background(), do(strict)); err != nil || res["completed"] != 0 || !strings.HasPrefix(res["error"].(string), "HIDDEN: ") {
		t.Fatalf("보이게 못 하면 안 눌렀다고 알려야 함: %v %v", res, err)
	}
}

func TestDialogThatSlippedThroughIsCancelled(t *testing.T) {
	f := &fakeHelper{answers: []string{"### Modal state\n- [\"confirm\" dialog with message \"나갈까요?\"]: can be handled by browser_handle_dialog", result(outcome{Page: samplePage})}}
	res, err := start(t, f, Desktop{}).Run(context.Background(), do(click("담기")))
	if err != nil || !strings.HasPrefix(res["error"].(string), "PAGE_ASKED") || !strings.Contains(res["error"].(string), "나갈까요?") || f.tools[1] != "browser_handle_dialog" || res["title"] != "바구니" {
		t.Fatalf("res=%v err=%v tools=%v", res, err, f.tools)
	}
	if _, ok := res["completed"]; ok {
		t.Fatal("몇 개를 했는지 모르면 말하지 않아야 함")
	}
}

func TestKeyFile(t *testing.T) {
	f := &fakeHelper{}
	c := start(t, f, Desktop{})
	st, err := os.Stat(c.keyPath())
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("나만 읽을 수 있어야 함: %v %v", st, err)
	}
	if err := c.SetKey("  " + keyEnv + "=other-key-0123456789  "); err != nil || c.currentKey() != "other-key-0123456789" {
		t.Fatalf("확장이 복사해 주는 모양도 받아야 함: %v", err)
	}
	for _, bad := range []string{"", "short", "한글로 된 열쇠입니다 아주 길게", strings.Repeat("a", 600), "has space 0123456789"} {
		if err := c.SetKey(bad); !errors.Is(err, ErrBadKey) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if open(c.dir, c.profile, f, Desktop{}).currentKey() != "other-key-0123456789" {
		t.Fatal("다시 켜면 열쇠를 읽어야 함")
	}
	closed := f.closed
	if err := c.ClearKey(); err != nil || c.HasKey() || c.Need() != NeedKey || f.closed != closed+1 {
		t.Fatalf("지우면 떨어져야 함: %v need=%q", err, c.Need())
	}
	if _, err := os.Stat(c.keyPath()); !os.IsNotExist(err) {
		t.Fatal("파일이 남음")
	}
	if _, err := c.Run(context.Background(), do(click("담기"))); err == nil || len(f.tools) != 0 {
		t.Fatalf("열쇠가 없으면 부르지 않아야 함: %v", err)
	}
}

func TestNeedSaysWhatIsMissing(t *testing.T) {
	c := start(t, &fakeHelper{}, Desktop{})
	t.Setenv("PATH", t.TempDir())
	if got := c.Need(); got != NeedNode {
		t.Fatalf("got %q", got)
	}
	c.profile = t.TempDir()
	if got := c.Need(); got != NeedExtension {
		t.Fatalf("got %q", got)
	}
}

func TestClosedChromeIsStartedByUsNotTheHelper(t *testing.T) {
	f := &fakeHelper{answers: []string{result(outcome{Page: samplePage})}}
	c := start(t, f, Desktop{})
	lock := filepath.Join(c.profile, "SingletonLock")
	_ = os.Remove(lock)
	launched := 0
	c.desktop.Launch = func(context.Context) error {
		launched++
		return os.Symlink(fmt.Sprintf("my-pc-%d", os.Getpid()), lock)
	}
	if _, err := c.Run(context.Background(), do(map[string]any{"action": "read"})); err != nil || launched != 1 {
		t.Fatalf("err=%v 켠 횟수=%d", err, launched)
	}
	_ = os.Remove(lock)
	f.tools = nil
	c.desktop.Launch = func(context.Context) error { return errors.New("x") }
	if _, err := c.Run(context.Background(), do(map[string]any{"action": "read"})); err == nil || len(f.tools) != 0 {
		t.Fatalf("크롬을 못 켰으면 도우미도 부르지 않아야 함: %v %v", err, f.tools)
	}
}

func TestLongPageIsShortenedAndSplit(t *testing.T) {
	var b strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&b, "              - generic [ref=e%d]:\n                - button \"단추 %d\" [ref=x%d]\n                  - /url: \"https://example.com/%d\"\n", i, i, i, i)
	}
	long := &page{Text: b.String()}
	seen := ""
	for part := 1; ; part++ {
		out := map[string]any{}
		long.show(part, out)
		body := out["page"].(string)
		if len(body) > partBytes {
			t.Fatalf("%d번째가 %d바이트", part, len(body))
		}
		if strings.Contains(body, "/url:") || strings.Contains(body, "- generic [ref=") {
			t.Fatal("쓸모없는 줄이 남음")
		}
		seen += body
		if strings.HasPrefix(out["part"].(string), fmt.Sprintf("%d of %d.", part, part)) {
			break
		}
	}
	if n := strings.Count(seen, "button"); n != 3000 {
		t.Fatalf("단추가 빠짐: %d", n)
	}
	short := "- generic [ref=e1]:\n  - /url: \"/a\""
	if compact(short) != short {
		t.Fatal("짧은 페이지는 그대로 둔다")
	}
}

// 비밀 칸에 적힌 값은 고정 코드 안에서 지워져야 한다. 진짜 코드를 가짜 페이지로 돌려 본다.
func TestSecretFieldsNeverLeaveThePage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 가 없음")
	}
	src, err := script([]action{})
	if err != nil {
		t.Fatal(err)
	}
	const fake = `
const field = (o) => ({ matches: () => true, getAttribute: () => null, labels: [], type: 'text', name: '', id: '', placeholder: '', autocomplete: '', ...o });
const fields = {
  e1: field({ type: 'password' }), e2: field({ type: 'password' }), e3: field({ type: 'password' }),
  e4: field({ autocomplete: 'section-a cc-number' }), e5: field({ autocomplete: 'one-time-code' }),
  e6: field({ labels: [{ textContent: '비밀번호 확인' }] }), f1e7: field({ type: 'password' }),
  e9: field({ name: 'nickname' }),
};
const snapshot = [
  '- textbox "비밀번호" [ref=e1]: SECRET',
  "- 'textbox \"비번: 8자 이상\" [active] [ref=e2]': SECRET",
  '- generic [ref=e20]:',
  '  - textbox "비번" [ref=e3] [cursor=pointer]:',
  '    - /placeholder: 여기에',
  '    - text: SECRET',
  '  - textbox "카드" [ref=e4]: "SECRET: 1"',
  '  - spinbutton "코드" [ref=e5]: SECRET',
  '  - textbox "확인" [ref=e6]: SECRET',
  '- iframe [ref=e21]:',
  '  - textbox "안쪽" [ref=f1e7]: SECRET',
  '- textbox "사라진 칸" [ref=e8]: SECRET',
  '- textbox "별명" [ref=e9]: 보여도 됨',
  '- button "로그인" [ref=e10]',
].join('\n');
let heard = 0;
const page = {
  on() { heard++; }, off() { heard--; }, frames: () => [], url: () => 'https://example.com/', title: async () => 't', ariaSnapshot: async () => snapshot,
  locator: (l) => ({ evaluate: async (fn) => { const e = fields[l.replace('aria-ref=', '')]; if (!e) throw new Error('gone'); return fn(e); } }),
};
run(page).then((out) => console.log(out.page.text + '\\nlisteners=' + heard));`
	js := strings.Index(src, "async (page)")
	out, err := exec.Command(node, "-e", "const run = "+src[js:]+";"+fake).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := string(out)
	if strings.Contains(got, "SECRET") || strings.Count(got, "<hidden>") != 8 {
		t.Fatalf("비밀 값이 나감:\n%s", got)
	}
	if !strings.Contains(got, "listeners=0") {
		t.Fatalf("탭에 듣는 함수가 쌓임:\n%s", got)
	}
	if !strings.Contains(got, "보여도 됨") || !strings.Contains(got, `button "로그인"`) {
		t.Fatalf("다른 글까지 지움:\n%s", got)
	}
}
