// Package chrome은 사용자의 크롬에 깔린 Playwright 확장으로 웹 페이지를 다룬다.
//
// 확장은 자기가 연 탭만 만진다. PC의 접근성 스위치는 쓰지 않는다. 켜면 크롬이 느려지기 때문이다.
// 도우미에는 아무 코드나 돌리는 도구가 있다. 그래서 Gemini에게 도우미를 그대로 보여 주지 않고,
// 여기 있는 고정 코드(actions.js)만 돌린다.
package chrome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
)

const (
	// helperPackage는 버전을 고정한다. 답의 모양이 바뀌면 페이지를 못 읽고, 모르는 새 판을 바로 돌리는 것도 위험하다.
	helperPackage = "@playwright/mcp@0.0.88"
	extensionID   = "mmlmfjhmonkocbjadbfplnigmagldckm"
	keyEnv        = "PLAYWRIGHT_MCP_EXTENSION_TOKEN"
	serverID      = "gemini-chrome-helper"

	runTimeout     = 90 * time.Second
	prepareTimeout = 3 * time.Minute
	launchWait     = 12 * time.Second
)

// ErrBadKey는 열쇠 모양이 이상하다는 뜻이다. 받은 값은 담지 않는다.
var ErrBadKey = errors.New("열쇠가 맞지 않습니다. 크롬의 Playwright Extension 화면에 나온 값을 그대로 붙여 넣어 주세요")

// 준비가 안 된 까닭이다. 화면이 이 값을 보고 할 일을 알려 준다.
const (
	NeedKey       = "key"
	NeedNode      = "node"
	NeedExtension = "extension"
)

// Caller는 도우미의 도구를 한 번 부른다(mcp.Registry.CallOnce).
type Caller interface {
	CallOnce(ctx context.Context, sc config.MCPServerConfig, tool string, args map[string]any) (map[string]any, error)
	CloseStdio(serverID string)
}

// Desktop은 창을 다루는 일이다.
type Desktop struct {
	// Launch는 크롬을 켠다. 도우미가 켜게 두면 도우미가 꺼질 때 크롬도 함께 꺼진다.
	Launch func(ctx context.Context) error
	// Reveal은 숨은 크롬 창을 잠깐 보이게 하고, 되돌리는 함수를 준다. shown은 우리 탭이 보이는지다.
	Reveal func(ctx context.Context, shown func() bool) (restore func(), err error)
}

// Controller는 열쇠를 지키고 동작을 시킨다. 열쇠는 밖으로 돌려주지 않는다.
type Controller struct {
	dir     string // 열쇠를 두는 폴더
	profile string // 크롬 설정 폴더
	caller  Caller
	desktop Desktop

	run sync.Mutex // 탭이 하나라 한 번에 하나씩 한다
	mu  sync.Mutex
	key string
}

// New는 설정 폴더에 저장된 열쇠를 읽는다.
func New(caller Caller, desktop Desktop) *Controller {
	dir, err := config.ConfigDir()
	if err != nil {
		dir = ""
	}
	base, _ := os.UserConfigDir()
	return open(dir, filepath.Join(base, "google-chrome"), caller, desktop)
}

func open(dir, profile string, caller Caller, desktop Desktop) *Controller {
	c := &Controller{dir: dir, profile: profile, caller: caller, desktop: desktop}
	if raw, err := os.ReadFile(c.keyPath()); err == nil {
		c.key = strings.TrimSpace(string(raw))
	}
	return c
}

func (c *Controller) keyPath() string { return filepath.Join(c.dir, "chrome-key") }

func (c *Controller) currentKey() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.key
}

// HasKey는 열쇠가 저장되어 있는지다.
func (c *Controller) HasKey() bool { return c != nil && c.currentKey() != "" }

// SetKey는 열쇠를 저장한다. 맞는 열쇠인지는 크롬에 붙어 봐야 안다.
func (c *Controller) SetKey(key string) error {
	key = strings.TrimSpace(key)
	// 확장 화면은 "이름=값"으로 복사해 준다.
	key = strings.TrimSpace(strings.TrimPrefix(key, keyEnv+"="))
	if len(key) < 16 || len(key) > 512 || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ErrBadKey
	}
	if err := config.WritePrivate(c.keyPath(), []byte(key+"\n")); err != nil {
		return fmt.Errorf("열쇠를 저장하지 못했습니다: %w", err)
	}
	c.setKey(key)
	return nil
}

// ClearKey는 저장한 열쇠를 지우고 크롬에서 떨어진다.
func (c *Controller) ClearKey() error {
	if err := os.Remove(c.keyPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("열쇠를 지우지 못했습니다: %w", err)
	}
	c.setKey("")
	return nil
}

func (c *Controller) setKey(key string) {
	c.mu.Lock()
	c.key = key
	c.mu.Unlock()
	c.Close() // 옛 열쇠로 붙은 도우미는 쓰지 않는다
}

// Close는 크롬에서 떨어진다. 연 탭은 "Gemini" 묶음으로 남는다.
func (c *Controller) Close() {
	if c != nil {
		c.caller.CloseStdio(serverID)
	}
}

// Need는 쓰기 전에 더 필요한 것이다. 다 되었으면 빈 문자열이다.
func (c *Controller) Need() string {
	switch {
	case c == nil || c.profileName() == "":
		return NeedExtension
	case !c.HasKey():
		return NeedKey
	}
	if _, err := exec.LookPath("npx"); err != nil {
		return NeedNode
	}
	return ""
}

// profileName은 확장이 깔린 크롬 프로필이다. 여럿이면 기본 프로필을 먼저 쓴다.
func (c *Controller) profileName() string {
	found, _ := filepath.Glob(filepath.Join(c.profile, "*", "Extensions", extensionID))
	name := ""
	for _, p := range found {
		if base := filepath.Base(filepath.Dir(filepath.Dir(p))); base == "Default" || name == "" {
			name = base
		}
	}
	return name
}

// Prepare는 도우미를 미리 내려받아 첫 일이 늦지 않게 한다. 크롬에는 붙지 않는다.
func (c *Controller) Prepare() {
	ctx, cancel := context.WithTimeout(context.Background(), prepareTimeout)
	defer cancel()
	if err := exec.CommandContext(ctx, "npx", "-y", helperPackage, "--version").Run(); err != nil {
		fmt.Printf("[chrome] 도우미 준비 실패: %v\n", err)
	}
}

func (c *Controller) outputDir() string {
	base := os.Getenv("XDG_RUNTIME_DIR") // 메모리에만 있고 나만 볼 수 있다
	if base == "" {
		base = c.dir
	}
	return filepath.Join(base, "gemini-remote-chrome")
}

func (c *Controller) helper(key string) config.MCPServerConfig {
	return config.MCPServerConfig{
		ServerID: serverID, Command: "npx",
		Args: []string{"-y", helperPackage, "--extension", "--background", "--session-name", "Gemini", "--resume-session",
			"--profile-dir-name", c.profileName(), "--snapshot-mode", "none", "--output-dir", c.outputDir()},
		Env: map[string]string{keyEnv: key},
	}
}

// tool은 도우미의 도구를 부르고 글을 돌려준다. 글에 열쇠가 섞여 있으면 지운다.
func (c *Controller) tool(ctx context.Context, name string, args map[string]any) (text string, failed bool, err error) {
	key := c.currentKey()
	if key == "" {
		return "", false, errors.New("CHROME_NOT_READY: the user has not set up Chrome control yet. Tell them to finish it in Settings > Computer use")
	}
	res, err := c.caller.CallOnce(ctx, c.helper(key), name, args)
	if err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		fmt.Printf("[chrome] 도우미 오류: %s\n", strings.ReplaceAll(err.Error(), key, "<key>"))
		return "", false, errors.New("CHROME_NOT_READY: the helper that controls Chrome stopped. The last actions may or may not have been done; read the page before repeating anything")
	}
	var b strings.Builder
	list, _ := res["content"].([]any)
	for _, item := range list {
		if part, ok := item.(map[string]any); ok {
			t, _ := part["text"].(string)
			b.WriteString(t)
		}
	}
	failed, _ = res["isError"].(bool)
	if raw, ok := res["error"]; ok && b.Len() == 0 {
		failed = true
		fmt.Fprint(&b, raw)
	}
	return strings.ReplaceAll(b.String(), key, "<key>"), failed, nil
}

// outcome은 actions.js 가 돌려주는 결과다.
type outcome struct {
	Done    int      `json:"done"`
	Dialogs []string `json:"dialogs"`
	Code    string   `json:"code"`
	Error   string   `json:"error"`
}

// section은 도우미의 답에서 "### 제목" 아래 글이다.
func section(text, title string) string {
	_, rest, ok := strings.Cut("\n"+text, "\n### "+title)
	if !ok {
		return ""
	}
	_, rest, _ = strings.Cut(rest, "\n")
	body, _, _ := strings.Cut(rest, "\n### ")
	return strings.TrimSpace(body)
}

func (c *Controller) code(ctx context.Context, code string) (string, error) {
	text, failed, err := c.tool(ctx, "browser_run_code_unsafe", map[string]any{"code": code})
	if err != nil {
		return "", err
	}
	if asked := section(text, "Modal state"); asked != "" {
		// 페이지가 열리자마자 띄운 창처럼 우리가 먼저 받지 못한 것이다. 취소하고 알린다.
		_, _, err := c.tool(ctx, "browser_handle_dialog", map[string]any{"accept": false})
		line, _, _ := strings.Cut(asked, "\n")
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("PAGE_ASKED: the page showed a dialog and it was answered with Cancel: %s. Some actions may not have been done; check the page text", line)
	}
	if failed {
		line, _, _ := strings.Cut(section(text, "Error"), "\n")
		if strings.Contains(strings.ToLower(line), "extension") || strings.Contains(line, "Timeout") {
			fmt.Printf("[chrome] 크롬에 붙지 못함: %.200s\n", line)
			return "", errors.New("CHROME_NOT_READY: Chrome did not accept the connection. Ask the user to check that Chrome is open and that the key in Settings > Computer use matches the one shown by the Playwright Extension")
		}
		return "", fmt.Errorf("FAILED: %.300s", line)
	}
	return section(text, "Result"), nil
}

func (c *Controller) play(ctx context.Context, acts []action) (outcome, error) {
	src, err := script(acts)
	if err != nil {
		return outcome{}, err
	}
	raw, err := c.code(ctx, src)
	if err != nil {
		return outcome{}, err
	}
	var out outcome
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return outcome{}, errors.New("FAILED: the result could not be read. Some actions may have been done; check the page text")
	}
	return out, nil
}

// shownJS는 우리 탭이 그림을 그리는지 본다. 안 보이는 창의 탭은 한 장도 그리지 않는다.
const shownJS = `async (page) => page.evaluate(() => Promise.race([
  new Promise((r) => requestAnimationFrame(() => r(true))),
  new Promise((r) => setTimeout(() => r(false), 1000)),
]))`

const errHidden = "HIDDEN: this action needs Chrome to be visible, and it cannot be shown now without getting in the user's way. It was not done. Ask the user to bring Chrome into view on the screen, then try again"

// Run은 동작들을 차례로 하고 마지막 페이지의 글을 돌려준다. ctx가 끊기면 도우미가 바로 꺼져 더 누르지 않는다.
func (c *Controller) Run(ctx context.Context, args map[string]any) (map[string]any, error) {
	acts, part, err := parse(args)
	if err != nil {
		return nil, err
	}
	c.run.Lock()
	defer c.run.Unlock()
	res, err := c.runLocked(ctx, acts, part)
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("TIMED_OUT: Chrome took too long. Some actions may have been done; send {\"action\": \"read\"} and check before repeating anything")
	}
	return res, err
}

func (c *Controller) runLocked(ctx context.Context, acts []action, part int) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	if err := c.ensureChrome(ctx); err != nil {
		return nil, err
	}
	defer os.RemoveAll(c.outputDir())

	var (
		done outcome
		err  error
	)
	if len(acts) > 0 {
		done, err = c.playVisibly(ctx, acts)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	res := map[string]any{"completed": done.Done, "total": len(acts)}
	if len(done.Dialogs) > 0 {
		res["dialogs"] = done.Dialogs
	}
	switch {
	case err != nil:
		if strings.HasPrefix(err.Error(), "CHROME_NOT_READY") {
			return nil, err
		}
		res["error"] = err.Error()
		delete(res, "completed") // 몇 개까지 했는지 모른다
	case done.Error != "":
		res["error"] = done.Code + ": " + done.Error
	}
	page, err := c.page(ctx, part)
	if err != nil {
		if len(acts) == 0 {
			return nil, err
		}
		res["page_error"] = err.Error() // 동작은 이미 했으므로 실패로 알리지 않는다
		return res, nil
	}
	for k, v := range page {
		res[k] = v
	}
	return res, nil
}

// playVisibly는 진짜 마우스가 꼭 필요한 동작에서만 숨은 크롬을 잠깐 보이게 한다.
func (c *Controller) playVisibly(ctx context.Context, acts []action) (outcome, error) {
	first, err := c.play(ctx, acts)
	if err != nil || first.Code != "HIDDEN" {
		return first, err
	}
	first.Code, first.Error = "HIDDEN", strings.TrimPrefix(errHidden, "HIDDEN: ")
	if c.desktop.Reveal == nil {
		return first, nil
	}
	restore, err := c.desktop.Reveal(ctx, func() bool {
		raw, err := c.code(ctx, shownJS)
		return err == nil && raw == "true"
	})
	if err != nil {
		fmt.Printf("[chrome] 크롬을 보이게 하지 못함: %v\n", err)
		return first, nil
	}
	defer restore()
	rest, err := c.play(ctx, acts[first.Done:])
	rest.Done += first.Done
	rest.Dialogs = append(first.Dialogs, rest.Dialogs...)
	select { // 누른 뒤 움직임이 끝날 틈
	case <-time.After(400 * time.Millisecond):
	case <-ctx.Done():
	}
	return rest, err
}

func (c *Controller) page(ctx context.Context, part int) (map[string]any, error) {
	text, failed, err := c.tool(ctx, "browser_snapshot", map[string]any{})
	if err != nil {
		return nil, err
	}
	if failed {
		line, _, _ := strings.Cut(section(text, "Error"), "\n")
		return nil, fmt.Errorf("the page could not be read: %.200s", line)
	}
	return readPage(text, part), nil
}

// ensureChrome은 크롬이 꺼져 있으면 켠다. 도우미가 켜게 두지 않는다.
func (c *Controller) ensureChrome(ctx context.Context) error {
	if c.running() {
		return nil
	}
	const closed = "CHROME_NOT_READY: Chrome is not open and could not be started. Ask the user to open Chrome"
	if c.desktop.Launch == nil || c.desktop.Launch(ctx) != nil {
		return errors.New(closed)
	}
	for limit := time.Now().Add(launchWait); time.Now().Before(limit); {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
		if c.running() {
			return nil
		}
	}
	return errors.New(closed)
}

// running은 크롬이 켜져 있는지다. 크롬은 켜져 있는 동안 "컴퓨터이름-번호"를 가리키는 링크를 둔다.
func (c *Controller) running() bool {
	link, err := os.Readlink(filepath.Join(c.profile, "SingletonLock"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(link[strings.LastIndex(link, "-")+1:])
	return err == nil && pid > 0 && syscall.Kill(pid, 0) == nil
}
