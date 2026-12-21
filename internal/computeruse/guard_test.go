package computeruse

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/cua"
)

func writeDesktop(t *testing.T, dir, id, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, id+".desktop"), []byte("[Desktop Entry]\nType=Application\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// newTestGuard는 왼쪽에 계산기, 오른쪽에 메모장이 떠 있고 계산기에 포커스가 있는 화면을 흉내 낸다.
func newTestGuard(t *testing.T) (*Guard, *cua.Screen) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	apps := t.TempDir()
	writeDesktop(t, apps, "org.gnome.Calculator", "Name=Calculator\nExec=gnome-calculator %U\n")
	writeDesktop(t, apps, "notes", "Name=My Notes\nStartupWMClass=NotesApp\nExec=/opt/notes/notes\n")
	writeDesktop(t, apps, "org.keepassxc.KeePassXC", "Name=KeePassXC\nExec=keepassxc\n")
	writeDesktop(t, apps, "com.mitchellh.ghostty", "Name=Ghostty\nExec=ghostty\n")

	scr := &cua.Screen{Windows: []cua.Window{
		{Class: "org.gnome.Calculator", W: 500, H: 1000, Focused: true},
		{Class: "NotesApp", X: 500, W: 500, H: 1000},
	}}
	g := NewGuard(&config.Config{DeviceID: "T"}, nil)
	g.catalog = &Catalog{dirs: []string{apps}}
	g.readScreen = func(context.Context) (*cua.Screen, error) { c := *scr; return &c, nil }
	g.defaultBrowser = func(context.Context) string { return "" }
	g.consentTimeout, g.takeoverTimeout, g.idleTimeout = 3*time.Second, 3*time.Second, time.Minute
	return g, scr
}

func set[T any](v T) *T { return &v }

func enable(t *testing.T, g *Guard) {
	t.Helper()
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true)}); err != nil {
		t.Fatal(err)
	}
}

// typeKey는 포커스된 창에 글자를 치는 호출 하나를 끝까지 실행한다.
func typeKey(g *Guard, session string) error {
	p, err := g.Begin(context.Background(), session, "type", map[string]any{"text": "1"})
	if err == nil {
		p.Done()
	}
	return err
}

func async(fn func() error) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- fn() }()
	return ch
}

func waitState(t *testing.T, g *Guard, what string, ok func(State) bool) State {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if st := g.State(); ok(st) {
			return st
		}
	}
	t.Fatalf("%s 상태가 되지 않음: %+v", what, g.State())
	return State{}
}

func pending(s State) bool { return s.Pending != nil }

func wantErr(t *testing.T, got error, want string) {
	t.Helper()
	if got == nil || !strings.Contains(got.Error(), want) {
		t.Fatalf("오류 %q 를 기대했는데 %v", want, got)
	}
}

func TestOffUntilUserEnables(t *testing.T) {
	g, _ := newTestGuard(t)
	g.SetEligibility(EligibilityYes)
	if err := typeKey(g, "c1"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("켜기 전에는 막아야 함: %v", err)
	}
	if err := g.RequestTakeControl(context.Background(), "c1", "captcha"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("켜기 전에는 막아야 함: %v", err)
	}
	if g.Advertise() {
		t.Fatal("켜기 전에는 서버에 알리면 안 됨")
	}
}

func TestAdvertiseNeedsUserAndAccount(t *testing.T) {
	g, _ := newTestGuard(t)
	enable(t, g)
	for e, want := range map[Eligibility]bool{EligibilityUnknown: false, EligibilityNo: false, EligibilityLanguage: false, EligibilityYes: true} {
		g.SetEligibility(e)
		if g.Advertise() != want {
			t.Fatalf("eligibility=%s: Advertise()=%v", e, !want)
		}
	}
}

func TestConsentAnswers(t *testing.T) {
	for _, tc := range []struct {
		decision                      Decision
		sameTurn, nextTurn, otherChat bool
	}{
		{AllowOnce, true, false, false},
		{AllowChat, true, true, false},
		{AllowAlways, true, true, true},
	} {
		t.Run(string(tc.decision), func(t *testing.T) {
			g, _ := newTestGuard(t)
			enable(t, g)
			done := async(func() error { return typeKey(g, "c1") })
			st := waitState(t, g, "허락 대기", pending)
			if st.Pending.App.Name != "Calculator" || st.Pending.App.ID != "org.gnome.calculator" {
				t.Fatalf("다른 앱의 허락을 물음: %+v", st.Pending)
			}
			if err := g.Answer(st.Pending.ID, tc.decision); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			app := st.Pending.App
			if g.allowed("c1", app) != tc.sameTurn {
				t.Fatal("같은 작업에서의 허락이 다름")
			}
			g.EndTurn("c1")
			if g.allowed("c1", app) != tc.nextTurn {
				t.Fatal("다음 작업에서의 허락이 다름")
			}
			if g.allowed("c2", app) != tc.otherChat {
				t.Fatal("다른 대화에서의 허락이 다름")
			}
			if err := g.Answer(st.Pending.ID, AllowAlways); err == nil {
				t.Fatal("끝난 질문에 다시 답할 수 있으면 안 됨")
			}
		})
	}
}

func TestDenyAndTimeout(t *testing.T) {
	g, _ := newTestGuard(t)
	enable(t, g)
	done := async(func() error { return typeKey(g, "c1") })
	st := waitState(t, g, "허락 대기", pending)
	if err := g.Answer(st.Pending.ID, Deny); err != nil {
		t.Fatal(err)
	}
	wantErr(t, <-done, "USER_CONSENT_DENIED")

	g.consentTimeout = 20 * time.Millisecond
	if err := typeKey(g, "c1"); !errors.Is(err, ErrNoAnswer) {
		t.Fatalf("답이 없으면 거절해야 함: %v", err)
	}
	if g.State().Pending != nil {
		t.Fatal("시간이 지난 질문이 남아 있음")
	}
}

func TestAllowAllAppsSkipsQuestions(t *testing.T) {
	g, scr := newTestGuard(t)
	enable(t, g)
	// 묻는 중에 골라도 그 질문이 함께 풀린다.
	done := async(func() error { return typeKey(g, "c1") })
	waitState(t, g, "허락 대기", pending)
	if err := g.UpdateSettings(SettingsPatch{AllowAllApps: set(true)}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// 무조건 허용이어도 비밀번호 앱·터미널·이 앱 자신·직접 막은 앱은 안 된다.
	if err := g.UpdateSettings(SettingsPatch{BlockedApps: &[]App{{ID: "notes", Name: "My Notes"}}}); err != nil {
		t.Fatal(err)
	}
	for class, want := range map[string]string{
		"org.keepassxc.KeePassXC": "passwords", "com.mitchellh.ghostty": "run_command",
		"gemini-ui": "Gemini app itself", "NotesApp": "user blocked",
	} {
		scr.Windows = []cua.Window{{Class: class, W: 1000, H: 1000, Focused: true}}
		wantErr(t, typeKey(g, "c1"), want)
	}
}

func TestClickAsksForWindowUnderPointer(t *testing.T) {
	g, _ := newTestGuard(t)
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), AllowedApps: &[]App{{ID: "org.gnome.calculator"}}}); err != nil {
		t.Fatal(err)
	}
	// 좌표 계산은 실제 화면 정보로 만든 Screen이 있어야 하므로 cua 쪽에서 시험하고, 여기서는 빈 바탕을 누른다.
	done := async(func() error {
		_, err := g.Begin(context.Background(), "c1", "drag_and_drop", map[string]any{"start_x": 1.0, "start_y": 1.0, "end_x": 2.0, "end_y": 2.0})
		return err
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatalf("허락한 앱인데 다시 물음: %+v", g.State().Pending)
	}
}

func TestFocusMovedWhileAnswering(t *testing.T) {
	g, scr := newTestGuard(t)
	enable(t, g)
	done := async(func() error { return typeKey(g, "c1") })
	st := waitState(t, g, "허락 대기", pending)
	g.mu.Lock()
	scr.Windows = []cua.Window{{Class: "gemini-ui", W: 1000, H: 1000, Focused: true}}
	g.mu.Unlock()
	if err := g.Answer(st.Pending.ID, AllowChat); err != nil {
		t.Fatal(err)
	}
	wantErr(t, <-done, "another window is in front")
}

func TestAwaitFrontNeedsTheOpenedApp(t *testing.T) {
	g, scr := newTestGuard(t)
	wait := func(app string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		return g.AwaitFront(ctx, app)
	}
	if err := wait("Calculator"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, wait("My Notes"), "NOT_IN_FRONT")
	wantErr(t, wait("없는 앱"), "NO_TARGET_APP")
	scr.Locked = true
	wantErr(t, wait("Calculator"), "NOT_IN_FRONT")
}

func TestTakeControlStopsActionAndWaits(t *testing.T) {
	g, _ := newTestGuard(t)
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), AllowAllApps: set(true)}); err != nil {
		t.Fatal(err)
	}
	permit, err := g.Begin(context.Background(), "c1", "type", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.TakeControl(); err != nil {
		t.Fatal(err)
	}
	if permit.Ctx.Err() == nil {
		t.Fatal("실행 중인 동작이 바로 끊겨야 함")
	}
	permit.Done()
	next := async(func() error { return typeKey(g, "c1") })
	select {
	case err := <-next:
		t.Fatalf("직접 제어 중에는 기다려야 함: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := g.HandBack(); err != nil {
		t.Fatal(err)
	}
	if err := <-next; !errors.Is(err, ErrHandedBack) {
		t.Fatalf("다시 맡긴 뒤 옛 동작을 그대로 하면 안 됨: %v", err)
	}
	if err := typeKey(g, "c1"); err != nil {
		t.Fatalf("그다음 동작은 되어야 함: %v", err)
	}
}

func TestRequestTakeControlWaitsForHandBack(t *testing.T) {
	g, _ := newTestGuard(t)
	enable(t, g)
	done := async(func() error { return g.RequestTakeControl(context.Background(), "c1", "password_field") })
	st := waitState(t, g, "직접 제어 요청", func(s State) bool { return s.Control == ControlRequested })
	if st.RequestKind != "password_field" || !st.Active {
		t.Fatalf("요청 내용이 화면에 전달되지 않음: %+v", st)
	}
	if err := g.TakeControl(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Fatalf("다시 맡기기 전에 끝나면 안 됨: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := g.HandBack(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestStopRejectsUntilTurnEnds(t *testing.T) {
	g, _ := newTestGuard(t)
	enable(t, g)
	done := async(func() error { return typeKey(g, "c1") })
	waitState(t, g, "허락 대기", pending)
	g.Stop()
	if err := <-done; !errors.Is(err, ErrStopped) {
		t.Fatalf("멈추면 기다리던 호출도 끝나야 함: %v", err)
	}
	if err := typeKey(g, "c1"); !errors.Is(err, ErrStopped) {
		t.Fatalf("같은 작업의 다음 호출도 막아야 함: %v", err)
	}
	if st := g.State(); st.Active || st.Pending != nil {
		t.Fatalf("멈춘 뒤 상태가 남음: %+v", st)
	}
	g.EndTurn("c1")
	if err := g.checkSession("c1"); err != nil {
		t.Fatalf("다음 작업은 다시 할 수 있어야 함: %v", err)
	}
}

func TestOneChatAtATimeAndIdleEnd(t *testing.T) {
	g, _ := newTestGuard(t)
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), AllowAllApps: set(true)}); err != nil {
		t.Fatal(err)
	}
	g.idleTimeout = 60 * time.Millisecond
	if err := typeKey(g, "c1"); err != nil {
		t.Fatal(err)
	}
	if err := typeKey(g, "c2"); !errors.Is(err, ErrBusy) {
		t.Fatalf("두 대화가 함께 조작하면 안 됨: %v", err)
	}
	waitState(t, g, "조용하면 종료", func(s State) bool { return !s.Active })
	if err := typeKey(g, "c2"); err != nil {
		t.Fatal(err)
	}
}

func TestLockedScreenStops(t *testing.T) {
	g, scr := newTestGuard(t)
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), AllowAllApps: set(true)}); err != nil {
		t.Fatal(err)
	}
	if err := typeKey(g, "c1"); err != nil {
		t.Fatal(err)
	}
	scr.Locked = true
	if err := typeKey(g, "c1"); !errors.Is(err, ErrLocked) {
		t.Fatalf("잠긴 화면에서는 멈춰야 함: %v", err)
	}
	if st := g.State(); st.Active || st.StoppedReason != "locked" {
		t.Fatalf("멈춘 이유가 남아야 함: %+v", st)
	}
}

func TestDisableStopsRunningAction(t *testing.T) {
	g, _ := newTestGuard(t)
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), AllowAllApps: set(true)}); err != nil {
		t.Fatal(err)
	}
	permit, err := g.Begin(context.Background(), "c1", "type", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(false)}); err != nil {
		t.Fatal(err)
	}
	if permit.Ctx.Err() == nil || g.State().Active {
		t.Fatal("설정을 끄면 바로 멈춰야 함")
	}
}

func TestSecretWindowHidesScreen(t *testing.T) {
	g, scr := newTestGuard(t)
	enable(t, g)
	look := func() error {
		p, err := g.Begin(context.Background(), "c1", "take_screenshot", nil)
		if err == nil {
			p.Done()
		}
		return err
	}
	if err := look(); err != nil {
		t.Fatal(err)
	}
	scr.Windows = append(scr.Windows, cua.Window{Class: "org.keepassxc.KeePassXC", W: 10, H: 10})
	wantErr(t, look(), "SECURITY_BLOCKED")
	if g.ViewAllowed(context.Background()) {
		t.Fatal("동작 뒤 화면도 보내면 안 됨")
	}
	in := "Windows:\n  - [NotesApp] \"a\"\n  - [org.keepassxc.KeePassXC] \"bank\"\nAccessibilityTree:\n  - \"[org.keepassxc.KeePassXC]\" button x=1 y=2"
	if out := g.RedactUIState(in); strings.Contains(out, "bank") || !strings.Contains(out, "NotesApp") || !strings.Contains(out, "button x=1") {
		t.Fatalf("가려야 할 창 제목이 남음: %q", out)
	}
}

func TestOpenAppOnlyInstalledApps(t *testing.T) {
	g, _ := newTestGuard(t)
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), AllowAllApps: set(true)}); err != nil {
		t.Fatal(err)
	}
	open := func(name string) (*Permit, error) {
		return g.Begin(context.Background(), "c1", "open_app", map[string]any{"AppName": name})
	}
	for name, want := range map[string]string{"my notes": "notes", "gnome-calculator": "org.gnome.Calculator"} {
		p, err := open(name)
		if err != nil || p.LaunchID != want {
			t.Fatalf("open_app(%q) = %+v, %v", name, p, err)
		}
		p.Done()
	}
	for _, name := range []string{"reboot", "note", "", "default_web_browser"} {
		if _, err := open(name); !errors.Is(err, ErrUnknownApp) {
			t.Fatalf("설치된 앱이 아닌 %q 를 열면 안 됨: %v", name, err)
		}
	}
	_, err := open("KeePassXC")
	wantErr(t, err, "passwords")
}

func TestUnknownDesktopAndScriptsNeedAllowAll(t *testing.T) {
	g, _ := newTestGuard(t)
	enable(t, g)
	if _, err := g.Begin(context.Background(), "c1", "ui_control", nil); !errors.Is(err, ErrScriptScope) {
		t.Fatalf("스크립트는 모든 앱 허용이 필요함: %v", err)
	}
	script := func() error {
		p, err := g.Begin(context.Background(), "c1", "ui_control", nil)
		if err == nil {
			p.Done()
		}
		return err
	}
	screenErr := cua.ErrNoWindowList
	read := g.readScreen
	g.readScreen = func(context.Context) (*cua.Screen, error) { return nil, screenErr }
	if err := typeKey(g, "c1"); !errors.Is(err, ErrNoWindows) {
		t.Fatalf("어느 앱인지 모르면 막아야 함: %v", err)
	}
	if err := g.UpdateSettings(SettingsPatch{AllowAllApps: set(true)}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(typeKey(g, "c1"), script()); err != nil || !g.ViewAllowed(context.Background()) {
		t.Fatalf("창을 구분할 수 없는 데스크톱은 모든 앱 허용이면 쓸 수 있어야 함: %v", err)
	}
	// 창을 구분할 수 있는데 잠깐 실패한 것이면, 모든 앱 허용이어도 막는다.
	screenErr = errors.New("hyprctl timeout")
	if err := typeKey(g, "c1"); !errors.Is(err, ErrScreenUnread) {
		t.Fatalf("막을 앱인지 모르면 거절해야 함: %v", err)
	}
	if g.ViewAllowed(context.Background()) {
		t.Fatal("무엇이 보이는지 모르면 화면을 보내면 안 됨")
	}
	g.readScreen = read
	if err := script(); !errors.Is(err, ErrScriptScope) {
		t.Fatalf("막을 앱을 건드릴 수 있는 스크립트는 거절해야 함: %v", err)
	}
}

// 이름으로는 알 수 없는 터미널도 실행 파일이나 분류로 막는다.
func TestTerminalsAreBlockedByDesktopFile(t *testing.T) {
	g, _ := newTestGuard(t)
	dir := g.catalog.dirs[0]
	writeDesktop(t, dir, "com.example.Alpha", "Name=Alpha\nExec=/usr/bin/gnome-terminal --wait\n")
	writeDesktop(t, dir, "com.example.Beta", "Name=Beta\nExec=beta\nCategories=System;TerminalEmulator;\n")
	writeDesktop(t, dir, "com.example.Gamma", "Name=Gamma\nExec=gamma\nCategories=System;\n")
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), AllowAllApps: set(true)}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Alpha", "Beta"} {
		_, err := g.Begin(context.Background(), "c1", "open_app", map[string]any{"AppName": name})
		wantErr(t, err, "run_command")
	}
	for _, app := range g.catalog.List() {
		if app.Name == "Alpha" || app.Name == "Beta" {
			t.Errorf("고를 수 있는 목록에 터미널 %s 가 나옴", app.Name)
		}
	}
	p, err := g.Begin(context.Background(), "c1", "open_app", map[string]any{"AppName": "Gamma"})
	if err != nil {
		t.Fatal(err)
	}
	p.Done()
}

func TestBuiltinBlockNames(t *testing.T) {
	for id, want := range map[string]blockKind{
		"pinentry-gtk-2": blockSecret, "org.kde.polkit-kde-authentication-agent-1": blockSecret,
		"org.gnome.seahorse.application": blockSecret, "footclient": blockTerminal, "org.gnome.terminal": blockTerminal, "gnome-terminal-server": blockTerminal,
		"lxterminal": blockTerminal, "steam": blockNone, "dev.warp.warp": blockTerminal,
		"gemini-ui": blockSelf, "chromium": blockNone, "scenario": blockNone, "footnotes": blockNone, "kittycad": blockNone,
	} {
		if got := builtinBlock(App{ID: id}); got != want {
			t.Errorf("builtinBlock(%q) = %d, want %d", id, got, want)
		}
	}
}

type fakeChrome struct {
	key  bool
	need string
}

func (f *fakeChrome) HasKey() bool { return f.key }
func (f *fakeChrome) Need() string { return f.need }

func beginWeb(g *Guard, session string) error {
	p, err := g.Begin(context.Background(), session, WebTool, nil)
	if err == nil {
		p.Done()
	}
	return err
}

// 크롬 조종은 켤 때 한 번만 허락받는다. 그 뒤로는 창이나 앱을 묻지 않는다.
func TestWebNeedsOnlyItsSwitch(t *testing.T) {
	g, _ := newTestGuard(t)
	fake := &fakeChrome{key: true}
	g.SetChrome(fake)
	wantErr(t, beginWeb(g, "a"), "COMPUTER_USE_DISABLED")
	enable(t, g)
	wantErr(t, beginWeb(g, "a"), "CHROME_DISABLED")
	if g.AdvertiseWeb() {
		t.Fatal("켜기 전에는 알리지 않음")
	}
	if err := g.UpdateSettings(SettingsPatch{Chrome: set(true)}); err != nil {
		t.Fatal(err)
	}
	if err := beginWeb(g, "a"); err != nil {
		t.Fatalf("허락 창 없이 되어야 함: %v", err)
	}
	if st := g.State(); !st.Chrome || !st.ChromeHasKey || !st.Active || st.Pending != nil || !g.AdvertiseWeb() {
		t.Fatalf("st=%+v", st)
	}
	wantErr(t, beginWeb(g, "b"), "another chat")
	// 창 목록이 없는 데스크톱에서도 탭만 만지므로 된다.
	g.readScreen = func(context.Context) (*cua.Screen, error) { return nil, cua.ErrNoWindowList }
	if err := beginWeb(g, "a"); err != nil {
		t.Fatal(err)
	}

	fake.need = "node"
	if g.AdvertiseWeb() || g.State().ChromeNeed != "node" {
		t.Fatal("준비가 덜 되면 알리지 않고 까닭을 보여 줘야 함")
	}
	fake.need, fake.key = "", false
	if g.AdvertiseWeb() {
		t.Fatal("열쇠가 없으면 알리지 않음")
	}
}

func TestWebStopsLikeEverythingElse(t *testing.T) {
	g, scr := newTestGuard(t)
	g.SetChrome(&fakeChrome{key: true})
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), Chrome: set(true), BlockedApps: &[]App{{ID: "google-chrome", Name: "Chrome"}}}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, beginWeb(g, "a"), "SECURITY_BLOCKED")
	if g.AdvertiseWeb() {
		t.Fatal("크롬을 막았으면 알리지 않음")
	}
	if err := g.UpdateSettings(SettingsPatch{BlockedApps: &[]App{}}); err != nil {
		t.Fatal(err)
	}
	scr.Locked = true
	wantErr(t, beginWeb(g, "a"), "SCREEN_LOCKED")
	scr.Locked = false

	begin := func() *Permit {
		p, err := g.Begin(context.Background(), "a", WebTool, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := begin()
	if err := g.UpdateSettings(SettingsPatch{Chrome: set(false)}); err != nil || p.Ctx.Err() == nil {
		t.Fatalf("끄면 하던 일이 바로 멈춰야 함: %v", err)
	}
	p.Done()
	if err := g.UpdateSettings(SettingsPatch{Chrome: set(true)}); err != nil {
		t.Fatal(err)
	}
	p = begin()
	if err := g.TakeControl(); err != nil || p.Ctx.Err() == nil {
		t.Fatalf("내가 할게요를 누르면 멈춰야 함: %v", err)
	}
	p.Done()
	next := async(func() error { return beginWeb(g, "a") })
	time.Sleep(20 * time.Millisecond)
	if err := g.HandBack(); err != nil {
		t.Fatal(err)
	}
	wantErr(t, <-next, "Nothing was performed")
	p = begin()
	g.Stop()
	if p.Ctx.Err() == nil {
		t.Fatal("멈추기를 누르면 바로 멈춰야 함")
	}
	p.Done()
	wantErr(t, beginWeb(g, "a"), "USER_STOPPED")
}

// 크롬은 숨은 .desktop 을 하나 더 둔다. 설정에서 고른 것이 창과 여는 이름에 모두 통해야 한다.
func TestBlockWorksWhenAnAppHasAHiddenTwin(t *testing.T) {
	g, scr := newTestGuard(t)
	dir := g.catalog.dirs[0]
	writeDesktop(t, dir, "com.google.Chrome", "Name=Google Chrome\nStartupWMClass=google-chrome\nNoDisplay=true\nExec=/usr/bin/google-chrome-stable\n")
	writeDesktop(t, dir, "google-chrome", "Name=Google Chrome\nStartupWMClass=Google-chrome\nExec=/usr/bin/google-chrome-stable %U\n")
	g.SetChrome(&fakeChrome{key: true})
	picked := App{}
	for _, app := range g.Apps() {
		if app.Name == "Google Chrome" {
			picked = app
		}
	}
	if err := g.UpdateSettings(SettingsPatch{Enabled: set(true), Chrome: set(true), BlockedApps: &[]App{picked}}); err != nil {
		t.Fatal(err)
	}
	scr.Windows = []cua.Window{{Class: "google-chrome", W: 1000, H: 1000, Focused: true}}
	wantErr(t, typeKey(g, "a"), "the user blocked Google Chrome")
	wantErr(t, beginWeb(g, "a"), "the user blocked Google Chrome")
	for _, name := range []string{"Google Chrome", "google-chrome", "com.google.Chrome"} {
		_, err := g.Begin(context.Background(), "a", "open_app", map[string]any{"AppName": name})
		wantErr(t, err, "the user blocked Google Chrome")
	}
}
