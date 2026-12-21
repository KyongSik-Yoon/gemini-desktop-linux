// Package computeruse는 "컴퓨터 사용"의 켜짐 여부, 앱별 허락, 멈춤·직접 제어를 지키는 문지기다.
// macOS Gemini.app 1.159의 컴퓨터 사용 흐름(사용 설정 → 앱 허락 → 직접 제어/다시 맡기기)을 따른다.
package computeruse

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
)

// App은 허락을 묻는 단위다. ID는 소문자 .desktop 이름이며, 설치 정보가 없으면 창 클래스를 쓴다.
type App = config.ComputerUseApp

// secretApps는 비밀번호·인증을 다루는 앱이다. 조작도 화면 전송도 하지 않는다.
var secretApps = []string{
	"keepassxc", "bitwarden", "1password", "lastpass", "dashlane", "enpass", "proton-pass", "protonpass",
	"seahorse", "kwalletmanager", "gcr-prompter", "pinentry", "polkit", "hyprlock", "swaylock",
	"ssh-askpass", "ksshaskpass", "hyprpolkitagent", "keepass", "keepass2", "passwordsafe", "secrets", "authenticator", "authy",
}

// terminalApps는 명령 실행 도구(run_command)를 대신 쓰게 하려고 조작을 막는 터미널이다.
var terminalApps = []string{
	"ghostty", "kitty", "alacritty", "foot", "footclient", "wezterm", "konsole", "gnome-terminal", "xterm",
	"tilix", "ptyxis", "terminator", "warp", "org.gnome.console", "kgx", "xfce4-terminal", "termite", "rio",
	"terminal", "lxterminal", "mate-terminal", "qterminal", "guake", "yakuake", "cosmic-term", "blackbox", "tabby",
	"urxvt", "rxvt", "uxterm", "st", "st-256color", "contour", "waveterm", "x-terminal-emulator",
}

// selfApps는 이 앱 자신이다. Gemini가 허락 버튼을 스스로 누르지 못하게 막는다.
var selfApps = []string{"gemini-ui", "gemini-desktop-linux", "gemini-remote"}

type blockKind int

const (
	blockNone blockKind = iota
	blockSecret
	blockTerminal
	blockSelf
)

func matchesAny(list []string, id string) bool {
	for _, name := range list {
		if id == name {
			return true
		}
		// 역도메인 이름(com.mitchellh.ghostty)이나 접미사가 붙은 이름(pinentry-gtk)도 잡는다.
		for _, part := range strings.FieldsFunc(id, func(r rune) bool { return r == '.' || r == '_' }) {
			if part == name || strings.HasPrefix(part, name+"-") {
				return true
			}
		}
	}
	return false
}

func builtinBlock(app App) blockKind {
	for _, id := range []string{normalizeID(app.ID), strings.ReplaceAll(normalizeID(app.Name), " ", "-")} {
		switch {
		case id == "":
		case matchesAny(secretApps, id):
			return blockSecret
		case matchesAny(selfApps, id):
			return blockSelf
		case matchesAny(terminalApps, id):
			return blockTerminal
		}
	}
	return blockNone
}

// block은 조작을 막을 앱인지 본다. 설치 정보가 있으면 실행 파일·창 이름·분류까지 봐서,
// org.gnome.Terminal 처럼 이름만으로는 알기 어려운 앱도 잡는다.
func (c *Catalog) block(app App) blockKind {
	if kind := builtinBlock(app); kind != blockNone {
		return kind
	}
	for _, e := range c.load() {
		if e.app.ID == normalizeID(app.ID) {
			return e.block()
		}
	}
	return blockNone
}

func (e desktopEntry) block() blockKind {
	for _, app := range []App{e.app, {ID: e.execBase}, {ID: e.wmClass}} {
		if kind := builtinBlock(app); kind != blockNone {
			return kind
		}
	}
	if e.terminal {
		return blockTerminal
	}
	return blockNone
}

func normalizeID(raw string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".desktop")
}

type desktopEntry struct {
	app       App
	launchID  string // 대소문자를 살린 .desktop 이름(gtk-launch용)
	wmClass   string
	execBase  string
	noDisplay bool
	terminal  bool // Categories에 TerminalEmulator가 있다
}

// Catalog는 설치된 앱(.desktop) 목록이다.
type Catalog struct {
	dirs []string

	mu       sync.Mutex
	entries  []desktopEntry
	loadedAt time.Time
}

const catalogTTL = time.Minute

// NewCatalog는 XDG 경로에서 앱 목록을 읽는 카탈로그를 만든다.
func NewCatalog() *Catalog {
	var dirs []string
	home, _ := os.UserHomeDir()
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		dirs = append(dirs, filepath.Join(v, "applications"))
	} else if home != "" {
		dirs = append(dirs, filepath.Join(home, ".local/share/applications"))
	}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".local/share/flatpak/exports/share/applications"))
	}
	system := os.Getenv("XDG_DATA_DIRS")
	if system == "" {
		system = "/usr/local/share:/usr/share"
	}
	for _, d := range append(filepath.SplitList(system), "/var/lib/flatpak/exports/share") {
		if d != "" {
			dirs = append(dirs, filepath.Join(d, "applications"))
		}
	}
	return &Catalog{dirs: dirs}
}

func (c *Catalog) load() []desktopEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loadedAt.IsZero() && time.Since(c.loadedAt) < catalogTTL {
		return c.entries
	}
	seen := make(map[string]bool)
	var out []desktopEntry
	for _, dir := range c.dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			id := normalizeID(f.Name())
			if !strings.HasSuffix(f.Name(), ".desktop") || seen[id] {
				continue
			}
			ent, ok := parseDesktopFile(filepath.Join(dir, f.Name()))
			if !ok {
				continue
			}
			seen[id] = true
			ent.app.ID = id
			ent.launchID = strings.TrimSuffix(f.Name(), ".desktop")
			out = append(out, ent)
		}
	}
	c.entries, c.loadedAt = out, time.Now()
	return out
}

func parseDesktopFile(path string) (desktopEntry, bool) {
	f, err := os.Open(path)
	if err != nil {
		return desktopEntry{}, false
	}
	defer f.Close()
	var ent desktopEntry
	inMain, isApp := false, false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 256*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			if inMain {
				break
			}
			inMain = line == "[Desktop Entry]"
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !inMain || !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "Type":
			isApp = val == "Application"
		case "Name":
			ent.app.Name = val
		case "StartupWMClass":
			ent.wmClass = strings.ToLower(val)
		case "Exec":
			if fields := strings.Fields(val); len(fields) > 0 {
				ent.execBase = strings.ToLower(filepath.Base(strings.Trim(fields[0], `"'`)))
			}
		case "Categories":
			ent.terminal = strings.Contains(";"+val+";", ";TerminalEmulator;")
		case "NoDisplay", "Hidden":
			ent.noDisplay = ent.noDisplay || val == "true"
		}
	}
	return ent, isApp && ent.app.Name != ""
}

// List는 사용자가 고를 수 있는 앱을 이름순으로 돌려준다. 조작을 막아 둔 앱은 뺀다.
func (c *Catalog) List() []App {
	out := []App{}
	for _, e := range c.load() {
		if !e.noDisplay && e.block() == blockNone {
			out = append(out, e.app)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// owner는 설정에서 고를 수 있는 이름으로 바꾼다. 같은 앱이 숨은 .desktop 을 하나 더 두기도 한다
// (크롬의 com.google.Chrome). 숨은 쪽 이름을 쓰면 설정에서 막거나 허용한 것과 달라서 통하지 않는다.
func (e desktopEntry) owner(entries []desktopEntry) App {
	if !e.noDisplay || e.wmClass == "" {
		return e.app
	}
	for _, v := range entries {
		if !v.noDisplay && (v.wmClass == e.wmClass || v.wmClass == "" && v.app.ID == e.wmClass) {
			return v.app
		}
	}
	return e.app
}

// ForWindow는 창 클래스의 주인 앱을 찾는다. 설치 정보가 없으면 클래스 이름을 그대로 쓴다.
func (c *Catalog) ForWindow(class string) App {
	id := normalizeID(class)
	entries := c.load()
	for _, e := range entries {
		if e.wmClass != "" && e.wmClass == id {
			return e.owner(entries)
		}
	}
	for _, e := range entries {
		if e.app.ID == id {
			return e.owner(entries)
		}
	}
	return App{ID: id, Name: class}
}

// ForLaunch는 open_app이 부른 이름으로 설치된 앱을 찾는다. 못 찾으면 실행하지 않는다.
// 이름이 비슷하기만 한 다른 앱을 여는 일이 없도록 정확히 같은 것만 고른다.
func (c *Catalog) ForLaunch(name string) (app App, launchID string, ok bool) {
	want := normalizeID(name)
	if want == "" {
		return App{}, "", false
	}
	entries := c.load()
	match := []func(desktopEntry) bool{
		func(e desktopEntry) bool { return e.app.ID == want },
		func(e desktopEntry) bool { return strings.ToLower(e.app.Name) == want },
		func(e desktopEntry) bool { return e.wmClass == want },
		func(e desktopEntry) bool { return e.execBase == want && !e.noDisplay },
	}
	for _, fits := range match {
		for _, e := range entries {
			if fits(e) {
				return e.owner(entries), e.launchID, true
			}
		}
	}
	return App{}, "", false
}
