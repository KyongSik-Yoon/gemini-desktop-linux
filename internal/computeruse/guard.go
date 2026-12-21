package computeruse

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/cua"
)

// Decision은 앱 허락 카드에서 사용자가 고른 답이다.
type Decision string

const (
	AllowOnce   Decision = "once"   // 이번 작업이 끝날 때까지
	AllowChat   Decision = "chat"   // 이 대화에서 계속
	AllowAlways Decision = "always" // 설정에 저장
	Deny        Decision = "deny"
)

// Control은 지금 누가 마우스와 키보드를 잡고 있는지다.
type Control string

const (
	ControlGemini    Control = "gemini"
	ControlRequested Control = "requested" // Gemini가 사용자에게 직접 해 달라고 부탁한 상태
	ControlUser      Control = "user"
)

// Eligibility는 Google이 이 계정에 컴퓨터 사용을 열어 주었는지다.
type Eligibility string

const (
	EligibilityUnknown Eligibility = "unknown"
	EligibilityYes     Eligibility = "yes"
	EligibilityNo      Eligibility = "no"
	// EligibilityLanguage는 계정에는 열렸지만 지금 쓰는 언어에서는 닫힌 경우다.
	EligibilityLanguage Eligibility = "language"
)

// ConsentRequest는 사용자의 답을 기다리는 앱 허락 하나다.
type ConsentRequest struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	App       App    `json:"app"`
}

// State는 화면에 보여 줄 컴퓨터 사용 상태다.
type State struct {
	Enabled      bool            `json:"enabled"`
	AllowAllApps bool            `json:"allow_all_apps"`
	AllowedApps  []App           `json:"allowed_apps"`
	BlockedApps  []App           `json:"blocked_apps"`
	Eligibility  Eligibility     `json:"eligibility"`
	Active       bool            `json:"active"`
	SessionID    string          `json:"session_id,omitempty"`
	Control      Control         `json:"control,omitempty"`
	RequestKind  string          `json:"request_kind,omitempty"`
	Pending      *ConsentRequest `json:"pending,omitempty"`
	// StoppedReason은 앱이 스스로 멈춘 이유다(locked, no_display).
	StoppedReason string `json:"stopped_reason,omitempty"`
	// FastMode는 이 앱에서 시킨 작업을 실시간 API로 처리할지다.
	FastMode bool     `json:"fast_mode"`
	Live     LiveInfo `json:"live"`
	// FastPlan은 계획 모드(실험)다.
	FastPlan bool `json:"fast_plan"`
	// PlanUnready는 계획 모드를 켰지만 이 PC에 이름을 읽을 도우미가 없어 보통 빠른 모드로 한다는 뜻이다.
	PlanUnready bool `json:"plan_unready,omitempty"`
	// A11yOn은 누군가 PC의 접근성 스위치를 켜 두었다는 뜻이다. 크롬이 느려질 수 있어 화면에 알린다.
	A11yOn bool `json:"a11y_on,omitempty"`
	// Chrome은 크롬 조종(실험)이다. ChromeNeed는 켰는데 아직 더 필요한 것이다(key, node, extension).
	Chrome       bool   `json:"chrome"`
	ChromeHasKey bool   `json:"chrome_has_key"`
	ChromeNeed   string `json:"chrome_need,omitempty"`
}

// ChromeInfo는 크롬 조종의 준비 상태다. 열쇠 값은 담지 않는다.
type ChromeInfo interface {
	HasKey() bool
	Need() string
}

// WebTool은 크롬의 웹 페이지를 다루는 도구다. 화면이 아니라 자기가 연 탭만 만진다.
const WebTool = "web_actions"

// chromeClass는 크롬 창의 클래스다.
const chromeClass = cua.ChromeClass

// LiveInfo는 빠른 모드의 준비 상태와 이번 달 사용량이다. 금액은 공개 요금으로 어림한 값이다.
type LiveInfo struct {
	HasKey bool    `json:"has_key"`
	Runs   int     `json:"runs"`
	USD    float64 `json:"usd"`
}

// SettingsPatch는 바꿀 설정만 담는다. nil은 그대로 둔다.
type SettingsPatch struct {
	Enabled      *bool  `json:"enabled"`
	AllowAllApps *bool  `json:"allow_all_apps"`
	AllowedApps  *[]App `json:"allowed_apps"`
	BlockedApps  *[]App `json:"blocked_apps"`
	FastMode     *bool  `json:"fast_mode"`
	FastPlan     *bool  `json:"fast_plan"`
	Chrome       *bool  `json:"chrome"`
}

// 모델에게 그대로 전달되는 거절 이유다. 앞의 이름은 macOS 앱의 오류 코드와 같다.
var (
	ErrDisabled     = errors.New("COMPUTER_USE_DISABLED: computer use is turned off on this computer. Do not retry; tell the user to turn it on in Settings > Computer use")
	ErrStopped      = errors.New("USER_STOPPED: the user stopped this task. Do not retry; end your turn")
	ErrLocked       = errors.New("SCREEN_LOCKED: computer use was stopped because the screen is locked. Ask the user to unlock it and try again")
	ErrNoDisplay    = errors.New("NO_HOST_DISPLAY: computer use was stopped because no display is turned on. Ask the user to turn on a display and try again")
	ErrBusy         = errors.New("USER_CONSENT_REQUIRED: another chat is using the computer right now. Try again after it finishes")
	ErrNoAnswer     = errors.New("USER_CONSENT_REQUIRED: the user did not answer the permission request in time. Ask the user to open the Gemini app and try again")
	ErrHandedBack   = errors.New("USER_TAKE_OVER_ACTIVE: the user took control and has now handed it back, so the screen may have changed. This action was not performed. Take a new screenshot first")
	ErrCutShort     = errors.New("USER_TAKE_OVER_ACTIVE: the user took control while this action was running and has now handed it back. The action may already have taken effect. Take a new screenshot and check before repeating it")
	ErrNoTakeover   = errors.New("USER_TAKE_OVER_ACTIVE: the user did not hand back control in time. End your turn and tell the user what is left to do")
	ErrUnknownApp   = errors.New("NO_TARGET_APP: no installed application has exactly that name")
	ErrScriptScope  = errors.New("SECURITY_BLOCKED: scripts can reach any application, so they are not available here. Use the individual tools (click, type, open_app) instead")
	ErrNoWindows    = errors.New("SECURITY_BLOCKED: this desktop does not report which application would receive the input, so computer use needs the \"Allow all apps\" setting")
	ErrChromeOff    = errors.New("CHROME_DISABLED: controlling Chrome is turned off on this computer. Do not retry; tell the user to turn it on in Settings > Computer use")
	ErrWebHanded    = errors.New("USER_TAKE_OVER_ACTIVE: the user took control and has now handed it back, so the page may have changed. Nothing was performed. Send {\"action\": \"read\"} first")
	ErrWebCutShort  = errors.New("USER_TAKE_OVER_ACTIVE: the user took control while this was running and has now handed it back. Some actions may already have been done. Send {\"action\": \"read\"} and check before repeating anything")
	ErrScreenUnread = errors.New("SECURITY_BLOCKED: the open windows could not be read just now, so this action was not performed. Try again in a moment")
)

const (
	defaultConsentTimeout  = 5 * time.Minute
	defaultTakeoverTimeout = 10 * time.Minute
	defaultIdleTimeout     = 3 * time.Minute
	stopHold               = time.Minute
)

// Guard는 컴퓨터 사용 도구가 실행되기 전에 거치는 문지기다.
type Guard struct {
	cfg     *config.Config
	catalog *Catalog

	readScreen     func(context.Context) (*cua.Screen, error)
	defaultBrowser func(context.Context) string
	notify         func(title, body string)

	consentTimeout, takeoverTimeout, idleTimeout time.Duration

	mu sync.Mutex
	// changed는 상태가 바뀔 때마다 닫히고 새로 만들어져, 기다리던 호출을 모두 깨운다.
	changed       chan struct{}
	onChange      func()
	liveInfo      func() LiveInfo
	chrome        ChromeInfo
	a11y          a11yState
	seq           uint64
	eligibility   Eligibility
	session       string
	control       Control
	requestKind   string
	stoppedReason string
	pending       *ConsentRequest
	answer        Decision
	idleTimer     *time.Timer
	cancelRun     context.CancelFunc
	onceAllowed   map[string]map[string]bool
	chatAllowed   map[string]map[string]bool
	stopped       map[string]time.Time
}

// NewGuard는 설정을 공유하는 문지기를 만든다.
func NewGuard(cfg *config.Config, notify func(title, body string)) *Guard {
	if notify == nil {
		notify = func(string, string) {}
	}
	return &Guard{
		cfg: cfg, catalog: NewCatalog(),
		readScreen: cua.ReadScreen, defaultBrowser: cua.DefaultBrowserDesktopID, notify: notify,
		consentTimeout: defaultConsentTimeout, takeoverTimeout: defaultTakeoverTimeout, idleTimeout: defaultIdleTimeout,
		changed: make(chan struct{}), eligibility: EligibilityUnknown,
		onceAllowed: make(map[string]map[string]bool), chatAllowed: make(map[string]map[string]bool),
		stopped: make(map[string]time.Time),
	}
}

// SetOnChange는 화면에 알릴 상태가 바뀔 때 부를 함수를 정한다.
func (g *Guard) SetOnChange(fn func()) {
	g.mu.Lock()
	g.onChange = fn
	g.mu.Unlock()
}

// update는 잠근 채로 상태를 바꾸고, 잠금을 푼 뒤 기다리던 쪽과 화면에 알린다.
func (g *Guard) update(fn func()) {
	g.mu.Lock()
	fn()
	close(g.changed)
	g.changed = make(chan struct{})
	notify := g.onChange
	g.mu.Unlock()
	if notify != nil {
		notify()
	}
}

// SetLiveInfo는 빠른 모드 상태를 읽을 함수를 정한다.
func (g *Guard) SetLiveInfo(fn func() LiveInfo) {
	g.mu.Lock()
	g.liveInfo = fn
	g.mu.Unlock()
}

// SetChrome은 크롬 조종의 준비 상태를 알려 줄 쪽을 정한다.
func (g *Guard) SetChrome(info ChromeInfo) {
	g.mu.Lock()
	g.chrome = info
	g.mu.Unlock()
}

// chromeState는 크롬 조종의 준비 상태다. 파일을 보므로 잠그지 않고 부른다.
func (g *Guard) chromeState(set config.ComputerUseConfig) (hasKey bool, need string) {
	g.mu.Lock()
	info := g.chrome
	g.mu.Unlock()
	if info == nil {
		return false, ""
	}
	if set.Chrome {
		need = info.Need()
	}
	return info.HasKey(), need
}

// AdvertiseWeb은 크롬 조종을 Gemini에게 알려도 되는지다. 켰고, 준비가 다 되었고, 크롬을 막지 않았을 때만 알린다.
func (g *Guard) AdvertiseWeb() bool {
	set := g.cfg.GetComputerUse()
	if !set.Enabled || !set.Chrome {
		return false
	}
	hasKey, need := g.chromeState(set)
	return hasKey && need == "" && g.blockedError(g.appForClass(chromeClass)) == nil
}

// State는 현재 상태의 복사본이다.
func (g *Guard) State() State {
	if g == nil {
		return State{AllowedApps: []App{}, BlockedApps: []App{}, Eligibility: EligibilityUnknown}
	}
	set := g.cfg.GetComputerUse()
	a11yOn := set.Enabled && g.a11yOn() // 스위치를 묻는 동안 문지기를 잡고 있지 않는다
	chromeKey, chromeNeed := g.chromeState(set)
	g.mu.Lock()
	defer g.mu.Unlock()
	st := State{
		A11yOn: a11yOn, PlanUnready: set.FastPlan && !cua.NamesReady(),
		Enabled: set.Enabled, AllowAllApps: set.AllowAllApps,
		AllowedApps: append([]App{}, set.AllowedApps...), BlockedApps: append([]App{}, set.BlockedApps...),
		Eligibility: g.eligibility, Active: g.session != "", SessionID: g.session,
		Control: g.control, RequestKind: g.requestKind, StoppedReason: g.stoppedReason,
		FastMode: set.FastMode, FastPlan: set.FastPlan,
		Chrome: set.Chrome, ChromeHasKey: chromeKey, ChromeNeed: chromeNeed,
	}
	if g.liveInfo != nil {
		st.Live = g.liveInfo()
	}
	if g.pending != nil {
		p := *g.pending
		st.Pending = &p
	}
	return st
}

// Apps는 설정에서 고를 수 있는 설치된 앱 목록이다.
func (g *Guard) Apps() []App { return g.catalog.List() }

// SetEligibility는 계정 확인 결과를 기억한다. 바뀌었으면 true를 돌려준다.
func (g *Guard) SetEligibility(e Eligibility) bool {
	g.mu.Lock()
	same := g.eligibility == e
	g.mu.Unlock()
	if same {
		return false
	}
	g.update(func() { g.eligibility = e })
	return true
}

// Advertise는 서버에 컴퓨터 사용을 할 수 있다고 알려도 되는지다.
// 사용자가 켰고, Google이 이 계정에 열어 준 것을 확인했을 때만 알린다.
func (g *Guard) Advertise() bool {
	if !g.cfg.GetComputerUse().Enabled {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.eligibility == EligibilityYes
}

func without(list []App, drop []App) []App {
	var out []App
	for _, a := range list {
		if !containsApp(drop, a.ID) {
			out = append(out, a)
		}
	}
	return out
}

func containsApp(list []App, id string) bool {
	for _, a := range list {
		if a.ID == id {
			return true
		}
	}
	return false
}

func cleanApps(list []App) []App {
	var out []App
	for _, a := range list {
		a.ID, a.Name = normalizeID(a.ID), strings.TrimSpace(a.Name)
		if a.ID == "" || containsApp(out, a.ID) {
			continue
		}
		if a.Name == "" {
			a.Name = a.ID
		}
		out = append(out, a)
	}
	return out
}

func (g *Guard) save(change func(*config.ComputerUseConfig)) error {
	prev := g.cfg.GetComputerUse()
	next := g.cfg.GetComputerUse()
	change(&next)
	g.cfg.SetComputerUse(next)
	if err := g.cfg.Save(); err != nil {
		g.cfg.SetComputerUse(prev)
		return fmt.Errorf("설정 저장 실패: %w", err)
	}
	return nil
}

// UpdateSettings는 설정을 저장한다. 끄면 하던 조작도 바로 멈춘다.
// 같은 앱이 허용과 차단에 함께 있지 않도록, 나중에 바꾼 쪽을 따른다.
func (g *Guard) UpdateSettings(p SettingsPatch) error {
	err := g.save(func(c *config.ComputerUseConfig) {
		if p.Enabled != nil {
			c.Enabled = *p.Enabled
		}
		if p.AllowAllApps != nil {
			c.AllowAllApps = *p.AllowAllApps
		}
		if p.FastMode != nil {
			c.FastMode = *p.FastMode
		}
		if p.FastPlan != nil {
			c.FastPlan = *p.FastPlan
		}
		if p.Chrome != nil {
			c.Chrome = *p.Chrome
		}
		if p.AllowedApps != nil {
			c.AllowedApps = cleanApps(*p.AllowedApps)
			c.BlockedApps = without(c.BlockedApps, c.AllowedApps)
		}
		if p.BlockedApps != nil {
			c.BlockedApps = cleanApps(*p.BlockedApps)
			c.AllowedApps = without(c.AllowedApps, c.BlockedApps)
		}
	})
	if err != nil {
		return err
	}
	g.update(func() {
		set := g.cfg.GetComputerUse()
		if !set.Enabled {
			g.endLocked()
			clear(g.onceAllowed)
			clear(g.chatAllowed)
		}
		// 허용 목록에서 뺀 앱은 대화에 남은 허락도 함께 거둔다.
		if p.AllowedApps != nil || p.BlockedApps != nil || p.AllowAllApps != nil {
			clear(g.onceAllowed)
			clear(g.chatAllowed)
			if g.cancelRun != nil && !set.AllowAllApps {
				g.cancelRun()
			}
		}
		if p.Chrome != nil && !*p.Chrome && g.cancelRun != nil {
			g.cancelRun() // 끄면 하던 일도 바로 멈춘다
		}
		// 허락을 묻는 중에 "모든 앱 허용"을 고르면 그 질문도 허용으로 끝낸다.
		if set.Enabled && set.AllowAllApps && g.pending != nil && g.answer == "" {
			g.answer = AllowOnce
		}
	})
	g.releaseA11y()
	return nil
}

// endLocked는 조작을 끝낸다. 실행 중인 동작과 기다리던 허락도 함께 정리한다.
func (g *Guard) endLocked() {
	if g.cancelRun != nil {
		g.cancelRun()
	}
	if g.idleTimer != nil {
		g.idleTimer.Stop()
		g.idleTimer = nil
	}
	delete(g.onceAllowed, g.session)
	g.session, g.control, g.requestKind, g.pending, g.answer = "", "", "", nil, ""
}

// Answer는 허락 카드의 답을 받는다. 이미 끝난 질문이면 오류다.
func (g *Guard) Answer(id string, d Decision) error {
	switch d {
	case AllowOnce, AllowChat, AllowAlways, Deny:
	default:
		return fmt.Errorf("알 수 없는 답입니다: %q", d)
	}
	g.mu.Lock()
	if g.pending == nil || g.pending.ID != id || g.answer != "" {
		g.mu.Unlock()
		return errors.New("이미 끝난 허락 요청입니다")
	}
	app := g.pending.App
	g.mu.Unlock()
	if d == AllowAlways {
		if err := g.save(func(c *config.ComputerUseConfig) {
			if !containsApp(c.AllowedApps, app.ID) {
				c.AllowedApps = append(c.AllowedApps, app)
			}
		}); err != nil {
			return err
		}
	}
	g.update(func() {
		if g.pending != nil && g.pending.ID == id {
			g.answer = d
		}
	})
	return nil
}

// TakeControl은 사용자가 마우스와 키보드를 가져간다. 실행 중인 동작은 바로 끊는다.
func (g *Guard) TakeControl() error {
	err := errors.New("지금은 컴퓨터 사용 중이 아닙니다")
	g.update(func() {
		if g.session == "" {
			return
		}
		err = nil
		g.control = ControlUser
		if g.idleTimer != nil {
			g.idleTimer.Stop()
		}
		if g.cancelRun != nil {
			g.cancelRun()
		}
	})
	return err
}

// HandBack은 Gemini에게 다시 맡긴다.
func (g *Guard) HandBack() error {
	err := errors.New("직접 제어 중이 아닙니다")
	g.update(func() {
		if g.session == "" || g.control == ControlGemini {
			return
		}
		err = nil
		g.control, g.requestKind = ControlGemini, ""
		g.restartIdleLocked()
	})
	return err
}

// Stop은 이 작업의 컴퓨터 사용을 멈춘다. Gemini가 계속 시도하는 동안에는 계속 거절한다.
func (g *Guard) Stop() {
	g.update(func() {
		sessionID := g.session
		if g.pending != nil {
			sessionID = g.pending.SessionID
		}
		if sessionID != "" {
			g.stopped[sessionID] = time.Now().Add(stopHold)
		}
		g.endLocked()
	})
}

// DismissStopped는 "멈췄습니다" 안내를 닫는다.
func (g *Guard) DismissStopped() {
	g.update(func() { g.stoppedReason = "" })
}

// EndTurn은 대화의 이번 작업이 끝났음을 알린다. "한 번 허용"은 여기서 사라진다.
func (g *Guard) EndTurn(sessionID string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	_, once := g.onceAllowed[sessionID]
	_, stopped := g.stopped[sessionID]
	mine := sessionID != "" && g.session == sessionID
	g.mu.Unlock()
	if !once && !stopped && !mine {
		return
	}
	g.update(func() {
		delete(g.onceAllowed, sessionID)
		delete(g.stopped, sessionID)
		if g.session == sessionID {
			g.endLocked()
		}
	})
}

func (g *Guard) restartIdleLocked() {
	if g.idleTimer != nil {
		g.idleTimer.Stop()
	}
	sessionID := g.session
	var timer *time.Timer
	timer = time.AfterFunc(g.idleTimeout, func() {
		g.mu.Lock()
		current := g.idleTimer == timer && g.session == sessionID
		g.mu.Unlock()
		if current {
			g.EndTurn(sessionID)
		}
	})
	g.idleTimer = timer
}

func (g *Guard) allowed(sessionID string, app App) bool {
	set := g.cfg.GetComputerUse()
	if set.AllowAllApps || containsApp(set.AllowedApps, app.ID) {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.onceAllowed[sessionID][app.ID] || g.chatAllowed[sessionID][app.ID]
}

func (g *Guard) blockedError(app App) error {
	switch g.catalog.block(app) {
	case blockSecret:
		return fmt.Errorf("SECURITY_BLOCKED: computer use cannot use %s because it handles passwords. Do not retry; ask the user to do this step", app.Name)
	case blockTerminal:
		return fmt.Errorf("SECURITY_BLOCKED: computer use cannot control the terminal %s. Use client:run_command instead", app.Name)
	case blockSelf:
		return fmt.Errorf("SECURITY_BLOCKED: computer use cannot control the Gemini app itself (%s)", app.Name)
	}
	if containsApp(g.cfg.GetComputerUse().BlockedApps, app.ID) {
		return fmt.Errorf("SECURITY_BLOCKED: the user blocked %s in Settings > Computer use. Do not retry", app.Name)
	}
	return nil
}

// hiddenFromView는 화면을 Gemini에게 보내면 안 되는 앱인지다.
func (g *Guard) hiddenFromView(app App) bool {
	return g.catalog.block(app) == blockSecret || containsApp(g.cfg.GetComputerUse().BlockedApps, app.ID)
}

func (g *Guard) viewError(scr *cua.Screen) error {
	for _, w := range scr.Windows {
		if app := g.catalog.ForWindow(w.Class); g.hiddenFromView(app) {
			return fmt.Errorf("SECURITY_BLOCKED: the screen cannot be read while %s is visible. Ask the user to hide it and try again", app.Name)
		}
	}
	return nil
}

// FrontApp은 앞 창의 클래스다. 그 앱을 이 작업이 쓰도록 허락받았고 화면을 보내도 될 때만 ok 다.
// 계획 모드가 앞 창의 단추 이름을 모델에게 알리기 전에 본다.
func (g *Guard) FrontApp(ctx context.Context, sessionID string) (string, bool) {
	scr, err := g.readScreen(ctx)
	if err != nil || scr.Locked || g.viewError(scr) != nil {
		return "", false
	}
	class := scr.FocusedClass()
	app := g.appForClass(class)
	if class == "" || g.blockedError(app) != nil || !g.allowed(sessionID, app) {
		return "", false
	}
	return class, true
}

// ViewAllowed는 방금 끝난 동작 뒤의 화면을 보내도 되는지다.
func (g *Guard) ViewAllowed(ctx context.Context) bool {
	scr, err := g.readScreen(ctx)
	if err != nil {
		return errors.Is(err, cua.ErrNoWindowList) && g.cfg.GetComputerUse().AllowAllApps
	}
	return !scr.Locked && g.viewError(scr) == nil
}

// RedactUIState는 다른 작업 공간에 있는 가려야 할 앱의 창 제목을 목록에서 뺀다.
func (g *Guard) RedactUIState(state string) string {
	lines := strings.Split(state, "\n")
	out := lines[:0]
	for _, line := range lines {
		if rest, ok := strings.CutPrefix(line, "  - ["); ok {
			if class, _, ok := strings.Cut(rest, "]"); ok && g.hiddenFromView(g.catalog.ForWindow(class)) {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// launchTarget은 open_app이 실제로 실행할 앱을 정한다. 허락받은 앱과 여는 앱이 항상 같게 한다.
func (g *Guard) launchTarget(ctx context.Context, name string) (App, string, error) {
	if strings.EqualFold(name, "default_web_browser") {
		name = g.defaultBrowser(ctx)
	}
	app, launchID, ok := g.catalog.ForLaunch(name)
	if !ok {
		return App{}, "", ErrUnknownApp
	}
	return app, launchID, nil
}

// AwaitFront는 방금 연 앱의 창이 키보드 입력을 받을 때까지 기다린다. 그대로면 ctx가 끝날 때 오류를 돌려준다.
func (g *Guard) AwaitFront(ctx context.Context, name string) error {
	app, _, err := g.launchTarget(ctx, name)
	if err != nil {
		return err
	}
	for {
		if scr, err := g.readScreen(ctx); err == nil && !scr.Locked && scr.FocusedClass() != "" && g.appForClass(scr.FocusedClass()).ID == app.ID {
			return nil
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return fmt.Errorf("NOT_IN_FRONT: the window of %s is not in front. Take a new screenshot first", app.Name)
		}
	}
}

// desktopApp은 창이 없는 바탕·막대를 누를 때 허락을 묻는 이름이다.
var desktopApp = App{ID: "desktop", Name: "Desktop"}

func (g *Guard) appForClass(class string) App {
	if class == "" {
		return desktopApp
	}
	return g.catalog.ForWindow(class)
}

// targets는 이 호출이 건드릴 앱을 찾는다.
func (g *Guard) targets(tool string, args map[string]any, scr *cua.Screen) ([]App, error) {
	switch tool {
	case "type", "press_key", "key_down", "key_up", "hotkey", "get_clipboard", "set_clipboard":
		return []App{g.appForClass(scr.FocusedClass())}, nil
	case "click_element":
		el, ok := cua.LookupSOMElement(cua.ElementIndexArg(args))
		if !ok {
			return nil, nil // 요소가 없다는 오류는 도구가 알려 준다
		}
		return []App{g.appForClass(scr.ClassAt(el.X+el.Width/2, el.Y+el.Height/2))}, nil
	}
	var apps []App
	for _, pt := range cua.PointArgs(tool, args) {
		if app := g.appForClass(scr.ClassAtNorm(pt[0], pt[1])); !containsApp(apps, app.ID) {
			apps = append(apps, app)
		}
	}
	return apps, nil
}

func isViewTool(tool string) bool {
	return tool == "take_screenshot" || tool == "read_screen" || tool == "read_som"
}

// Permit은 통과한 도구 호출이다. 동작이 끝나면 Done을 부른다.
type Permit struct {
	Ctx context.Context
	// LaunchID는 open_app이 열 .desktop 이름이다.
	LaunchID string
	Done     func()
}

// Begin은 도구를 실행해도 되는지 확인하고, 필요하면 사용자의 답을 기다린다.
func (g *Guard) Begin(ctx context.Context, sessionID, tool string, args map[string]any) (*Permit, error) {
	if sessionID == "" {
		sessionID = "local"
	}
	set := g.cfg.GetComputerUse()
	if !set.Enabled {
		return nil, ErrDisabled
	}
	if tool == WebTool && !set.Chrome {
		return nil, ErrChromeOff
	}
	if err := g.checkSession(sessionID); err != nil {
		return nil, err
	}
	// 사용자가 직접 제어하는 동안에는 기다린다. 그 사이 화면이 바뀌었으니 누르는 동작은 다시 보게 한다.
	waited, err := g.waitForControl(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if waited && tool == WebTool {
		return nil, ErrWebHanded
	}
	if waited && !isViewTool(tool) && tool != "wait" {
		return nil, ErrHandedBack
	}

	permit := &Permit{}
	scr, scrErr := g.readScreen(ctx)
	if scrErr == nil {
		if err := g.checkScreen(scr); err != nil {
			return nil, err
		}
	}
	// 창을 구분할 수 없는 데스크톱에서는 막을 앱도 알아볼 수 없다. 사용자가 그 설명을 보고
	// "모든 앱 허용"을 켰을 때만 쓴다. 구분할 수 있는 데스크톱에서 잠깐 실패한 것이면 언제나 거절한다.
	noWindowList := errors.Is(scrErr, cua.ErrNoWindowList)
	switch {
	case tool == "wait":
	case scrErr != nil && !noWindowList:
		return nil, ErrScreenUnread
	case tool == WebTool:
		// 자기가 연 탭만 만지고 사용자가 켤 때 이미 허락했다. 막은 앱인지만 본다.
		if err := g.blockedError(g.appForClass(chromeClass)); err != nil {
			return nil, err
		}
	case tool == "ui_control" && (!noWindowList || !set.AllowAllApps):
		// 스크립트는 중간에 터미널이나 비밀번호 앱도 건드릴 수 있어 여기서 막을 방법이 없다.
		return nil, ErrScriptScope
	case tool == "open_app":
		app, launchID, err := g.launchTarget(ctx, cua.AppNameArg(args))
		if err != nil {
			return nil, err
		}
		if err := g.ensureAllowed(ctx, sessionID, app); err != nil {
			return nil, err
		}
		permit.LaunchID = launchID
	case noWindowList:
		if !set.AllowAllApps {
			return nil, ErrNoWindows
		}
	case isViewTool(tool):
		if err := g.viewError(scr); err != nil {
			return nil, err
		}
	default:
		apps, err := g.targets(tool, args, scr)
		if err != nil {
			return nil, err
		}
		asked := false
		for _, app := range apps {
			asked = asked || !g.allowed(sessionID, app)
			if err := g.ensureAllowed(ctx, sessionID, app); err != nil {
				return nil, err
			}
		}
		// 답을 누르느라 Gemini 창이 앞에 왔을 수 있다. 그대로 치면 엉뚱한 창에 들어가므로 다시 본다.
		if asked {
			now, err := g.readScreen(ctx)
			if err != nil {
				return nil, ErrScreenUnread
			}
			if err := g.checkScreen(now); err != nil {
				return nil, err
			}
			again, err := g.targets(tool, args, now)
			if err != nil {
				return nil, err
			}
			for _, app := range again {
				if !containsApp(apps, app.ID) {
					return nil, fmt.Errorf("APP_CONSENT_GRANTED: the user allowed %s, but another window is in front now. This action was not performed. Use open_app to bring it forward or take a new screenshot", apps[0].Name)
				}
			}
		}
	}
	return g.start(ctx, sessionID, permit)
}

func (g *Guard) checkSession(sessionID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if until, ok := g.stopped[sessionID]; ok {
		if time.Now().Before(until) {
			g.stopped[sessionID] = time.Now().Add(stopHold)
			return ErrStopped
		}
		delete(g.stopped, sessionID)
	}
	if (g.session != "" && g.session != sessionID) || (g.pending != nil && g.pending.SessionID != sessionID) {
		return ErrBusy
	}
	return nil
}

func (g *Guard) checkScreen(scr *cua.Screen) error {
	reason, err := "", error(nil)
	switch {
	case scr.Locked:
		reason, err = "locked", ErrLocked
	case scr.NoDisplay:
		reason, err = "no_display", ErrNoDisplay
	default:
		return nil
	}
	g.update(func() {
		g.endLocked()
		g.stoppedReason = reason
	})
	return err
}

func (g *Guard) start(ctx context.Context, sessionID string, permit *Permit) (*Permit, error) {
	if err := g.checkSession(sessionID); err != nil {
		return nil, err
	}
	if !g.cfg.GetComputerUse().Enabled {
		return nil, ErrDisabled
	}
	runCtx, cancel := context.WithCancel(ctx)
	taken := false
	begin := func() {
		// 허락을 확인한 뒤에도 사용자가 제어권을 가져갔을 수 있다.
		if taken = g.session == sessionID && g.control != ControlGemini; taken {
			return
		}
		g.session, g.control, g.requestKind, g.stoppedReason = sessionID, ControlGemini, "", ""
		g.cancelRun = cancel
		g.restartIdleLocked()
	}
	g.mu.Lock()
	first := g.session != sessionID || g.stoppedReason != ""
	if !first {
		begin()
	}
	g.mu.Unlock()
	if first {
		g.update(begin) // 조작이 시작될 때만 화면에 알린다. 동작마다 알릴 필요는 없다.
	}
	if taken {
		cancel()
		if err := g.Interrupted(ctx, sessionID); err != nil {
			return nil, err
		}
		return nil, ErrHandedBack
	}
	permit.Ctx = runCtx
	permit.Done = func() {
		cancel()
		g.mu.Lock()
		if g.session == sessionID && g.control == ControlGemini {
			g.cancelRun = nil
			g.restartIdleLocked()
		}
		g.mu.Unlock()
	}
	return permit, nil
}

// Interrupted는 끊긴 동작이 사용자 때문이면 그 이유를 돌려준다.
func (g *Guard) Interrupted(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		sessionID = "local"
	}
	if !g.cfg.GetComputerUse().Enabled {
		return ErrDisabled
	}
	if err := g.checkSession(sessionID); err != nil {
		return err
	}
	waited, err := g.waitForControl(ctx, sessionID)
	if err != nil {
		return err
	}
	if waited {
		return ErrHandedBack
	}
	return nil
}

// waitUntil은 조건이 맞을 때까지 상태 변화를 기다린다. ready는 잠긴 채로 불린다.
func (g *Guard) waitUntil(ctx context.Context, timeout time.Duration, ready func() bool) (timedOut bool, err error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		g.mu.Lock()
		done := ready()
		changed := g.changed
		g.mu.Unlock()
		if done {
			return false, nil
		}
		select {
		case <-changed:
		case <-deadline.C:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

func (g *Guard) waitForControl(ctx context.Context, sessionID string) (waited bool, err error) {
	timedOut, err := g.waitUntil(ctx, g.takeoverTimeout, func() bool {
		held := g.session == sessionID && g.control != ControlGemini
		waited = waited || held
		return !held
	})
	if err != nil {
		return waited, err
	}
	if timedOut {
		g.EndTurn(sessionID)
		return waited, ErrNoTakeover
	}
	if waited {
		return true, g.checkSession(sessionID) // 기다리는 동안 멈췄을 수 있다
	}
	return false, nil
}

// RequestTakeControl은 비밀번호처럼 사람이 해야 하는 일을 부탁하고, 다시 맡길 때까지 기다린다.
func (g *Guard) RequestTakeControl(ctx context.Context, sessionID, kind string) error {
	if sessionID == "" {
		sessionID = "local"
	}
	if !g.cfg.GetComputerUse().Enabled {
		return ErrDisabled
	}
	if err := g.checkSession(sessionID); err != nil {
		return err
	}
	g.update(func() {
		if g.idleTimer != nil {
			g.idleTimer.Stop()
		}
		g.session, g.stoppedReason = sessionID, ""
		if g.control != ControlUser {
			g.control, g.requestKind = ControlRequested, kind
		}
	})
	g.notify("Gemini 컴퓨터 사용", "직접 해야 하는 단계가 있습니다. Gemini 앱에서 '직접 제어'를 눌러 주세요.")
	_, err := g.waitForControl(ctx, sessionID)
	if ctx.Err() != nil {
		g.EndTurn(sessionID)
	}
	return err
}

// ensureAllowed는 앱 허락을 확인하고, 없으면 카드를 띄워 답을 기다린다.
func (g *Guard) ensureAllowed(ctx context.Context, sessionID string, app App) error {
	if err := g.blockedError(app); err != nil {
		return err
	}
	if g.allowed(sessionID, app) {
		return nil
	}
	id, busy := "", false
	g.update(func() {
		if g.pending != nil {
			busy = true
			return
		}
		g.seq++
		id = strconv.FormatUint(g.seq, 10)
		g.pending, g.answer = &ConsentRequest{ID: id, SessionID: sessionID, App: app}, ""
		if g.idleTimer != nil {
			g.idleTimer.Stop()
		}
	})
	if busy {
		return ErrBusy
	}
	g.notify("Gemini 컴퓨터 사용", fmt.Sprintf("Gemini가 %s 앱을 사용하려고 합니다. Gemini 앱에서 허용할지 골라 주세요.", app.Name))

	var answer Decision
	gone := false
	_, err := g.waitUntil(ctx, g.consentTimeout, func() bool {
		gone = g.pending == nil || g.pending.ID != id
		if !gone {
			answer = g.answer
		}
		return gone || answer != ""
	})
	g.update(func() {
		if g.pending != nil && g.pending.ID == id {
			g.pending, g.answer = nil, ""
		}
		if g.session == sessionID {
			g.restartIdleLocked()
		}
		allow := map[Decision]map[string]map[string]bool{AllowOnce: g.onceAllowed, AllowChat: g.chatAllowed}[answer]
		if allow != nil && !gone {
			if allow[sessionID] == nil {
				allow[sessionID] = make(map[string]bool)
			}
			allow[sessionID][app.ID] = true
		}
	})
	switch {
	case err != nil:
		return err
	case gone: // 멈췄거나 설정에서 껐다
		if err := g.checkSession(sessionID); err != nil {
			return err
		}
		return ErrDisabled
	case answer == "":
		return ErrNoAnswer
	case answer == Deny:
		return fmt.Errorf("USER_CONSENT_DENIED: the user did not allow computer use with %s. Do not retry or use another way to reach this app", app.Name)
	}
	return nil
}
