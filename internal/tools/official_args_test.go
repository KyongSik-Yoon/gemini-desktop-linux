package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sam/gemini-remote-linux/internal/config"
)

// 서버는 우리가 등록한 선언이 아니라 공식 앱(1.159.5.1849)의 도구 이름과 입력으로 부른다.
// 이 파일은 그 모양 그대로 불렀을 때의 동작을 고정한다.

type officialCaller struct {
	t  *testing.T
	ex *Executor
}

func newOfficialCaller(t *testing.T, folder string) officialCaller {
	t.Helper()
	ex := NewExecutor(&config.Config{ConnectedFolders: []string{folder}}, nil, nil, nil)
	t.Cleanup(ex.Close)
	return officialCaller{t: t, ex: ex}
}

func (c officialCaller) call(name string, args map[string]any) map[string]any {
	c.t.Helper()
	return c.ex.ExecuteCall(context.Background(), CallRequest{ID: "1", Name: "client:" + name, Args: args}, true).Response
}

func (c officialCaller) mustFail(name string, args map[string]any, want string) {
	c.t.Helper()
	res := c.call(name, args)
	msg, _ := res["error"].(string)
	if msg == "" || !strings.Contains(msg, want) {
		c.t.Fatalf("%s: %q가 든 오류를 기대했는데 %v", name, want, res)
	}
}

func (c officialCaller) mustPass(name string, args map[string]any) map[string]any {
	c.t.Helper()
	res := c.call(name, args)
	if msg, bad := res["error"]; bad {
		c.t.Fatalf("%s 실패: %v", name, msg)
	}
	return res
}

func writeTestFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, p, want string) {
	t.Helper()
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s 내용: got %q want %q", filepath.Base(p), got, want)
	}
}

func TestOfficialWriteToFileKeepsExistingFile(t *testing.T) {
	ws := t.TempDir()
	c := newOfficialCaller(t, ws)
	p := filepath.Join(ws, "dir", "a.txt")

	c.mustPass("write_to_file", map[string]any{"TargetFile": p, "Content": "old"})
	c.mustFail("write_to_file", map[string]any{"TargetFile": p, "Content": "new"}, "Overwrite")
	c.mustFail("write_to_file", map[string]any{"TargetFile": p, "Content": "new", "Overwrite": false}, "Overwrite")
	wantFile(t, p, "old")
	c.mustPass("write_to_file", map[string]any{"TargetFile": p, "Content": "new", "Overwrite": true})
	wantFile(t, p, "new")

	// 우리가 따로 선언한 write_file 은 덮어쓰기 도구다.
	c.mustPass("write_file", map[string]any{"path": p, "content": "x"})
	wantFile(t, p, "x")
}

func TestOfficialReplaceFileContentHonorsLineRange(t *testing.T) {
	const body = "x\nfoo\nbar\nfoo\nend\n"
	ws := t.TempDir()
	c := newOfficialCaller(t, ws)
	p := filepath.Join(ws, "a.txt")
	args := func(old string, start, end float64, extra ...any) map[string]any {
		m := map[string]any{"TargetFile": p, "TargetContent": old, "ReplacementContent": "ZZ", "StartLine": start, "EndLine": end}
		for i := 0; i+1 < len(extra); i += 2 {
			m[extra[i].(string)] = extra[i+1]
		}
		return m
	}

	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"둘째 것만", args("foo", 4, 4), "x\nfoo\nbar\nZZ\nend\n"},
		{"여러 줄에 걸친 내용", args("foo\nbar\n", 2, 3), "x\nZZfoo\nend\n"},
		{"범위 안 전부", args("foo", 1, 5, "AllowMultiple", true), "x\nZZ\nbar\nZZ\nend\n"},
		{"끝 줄이 파일보다 길면 끝까지", args("end", 5, 99), "x\nfoo\nbar\nfoo\nZZ\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeTestFile(t, p, body)
			officialCaller{t, c.ex}.mustPass("replace_file_content", tc.args)
			wantFile(t, p, tc.want)
		})
	}

	writeTestFile(t, p, body)
	c.mustFail("replace_file_content", args("foo", 1, 5), "AllowMultiple")
	c.mustFail("replace_file_content", args("foo", 3, 3), "2, 4") // 어느 줄에 있는지 알려 준다
	c.mustFail("replace_file_content", args("foo\nbar", 2, 2), "찾을 수 없습니다")
	c.mustFail("replace_file_content", args("foo", 4, 2), "줄 범위")
	c.mustFail("replace_file_content", args("foo", 50, 60), "줄 범위")
	wantFile(t, p, body)
}

func TestOfficialMultiReplaceAcceptsJSONTextAndIsAllOrNothing(t *testing.T) {
	const body = "a\nfoo\nbar\nfoo\n"
	ws := t.TempDir()
	c := newOfficialCaller(t, ws)
	p := filepath.Join(ws, "a.txt")
	args := func(chunks any) map[string]any {
		return map[string]any{"TargetFile": p, "ReplacementChunks": chunks}
	}

	// 줄 번호는 모두 원본 기준이다. 앞에서 줄이 늘어도 뒤 항목이 밀리지 않는다.
	writeTestFile(t, p, body)
	res := c.mustPass("multi_replace_file_content", args(`[
		{"StartLine":4,"EndLine":4,"TargetContent":"foo","ReplacementContent":"L4"},
		{"StartLine":1,"EndLine":1,"TargetContent":"a","ReplacementContent":"1\n2\n3"}]`))
	wantFile(t, p, "1\n2\n3\nfoo\nbar\nL4\n")
	if res["applied_edits"] != 2 || res["total_replacements"] != 2 {
		t.Fatalf("바꾼 수: %v", res)
	}

	writeTestFile(t, p, body)
	c.mustPass("multi_replace_file_content", args([]any{map[string]any{"TargetContent": "bar", "ReplacementContent": ""}}))
	wantFile(t, p, "a\nfoo\n\nfoo\n")

	writeTestFile(t, p, body)
	c.mustFail("multi_replace_file_content", args("not json"), "JSON")
	c.mustFail("multi_replace_file_content", args("[]"), "비어")
	c.mustFail("multi_replace_file_content", args(`["x"]`), "객체")
	c.mustFail("multi_replace_file_content", args(`[{"TargetContent":"bar","ReplacementContent":"B"},{"TargetContent":"nope","ReplacementContent":"N"}]`), "찾을 수 없습니다")
	c.mustFail("multi_replace_file_content", args(`[{"TargetContent":"foo\nbar","ReplacementContent":"1"},{"TargetContent":"bar","ReplacementContent":"2"}]`), "겹칩니다")
	wantFile(t, p, body)
}

func TestOfficialRunCommandUsesCwd(t *testing.T) {
	ws := t.TempDir()
	sub, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", sub)
	c := newOfficialCaller(t, ws)
	for _, cwd := range []string{sub, "$HOME", "~"} {
		res := c.mustPass("run_command", map[string]any{"CommandLine": "pwd -P", "Cwd": cwd, "WaitMsBeforeAsync": 10000.0})
		if got, _ := res["stdout"].(string); strings.TrimSpace(got) != sub {
			t.Fatalf("Cwd=%q: got %q want %q", cwd, got, sub)
		}
	}
	c.mustFail("run_command", map[string]any{"CommandLine": "pwd", "Cwd": filepath.Join(sub, "none"), "WaitMsBeforeAsync": 10000.0}, "no such file")
}

func TestOfficialPathsExpandEnvironmentVariables(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	ws := filepath.Join(home, "ws")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(ws, "a.txt"), "hi")
	writeTestFile(t, filepath.Join(ws, "Outer$Inner.txt"), "inner")
	writeTestFile(t, filepath.Join(home, ".ssh", "id"), "key")
	c := newOfficialCaller(t, ws)

	for p, want := range map[string]string{
		"$HOME/ws/a.txt":           "hi",
		"${HOME}/ws/a.txt":         "hi",
		"~/ws/a.txt":               "hi",
		"$HOME/ws/Outer$Inner.txt": "inner", // 없는 변수는 이름의 일부다
	} {
		if got := c.mustPass("view_file", map[string]any{"AbsolutePath": p})["content"]; got != want {
			t.Fatalf("%s: got %v want %q", p, got, want)
		}
	}
	// 변수를 풀어도 연결 폴더와 민감 경로 검사는 그대로다.
	c.mustFail("view_file", map[string]any{"AbsolutePath": "$HOME/.ssh/id"}, "민감한 경로")
	c.mustFail("view_file", map[string]any{"AbsolutePath": "$HOME/ws/../other.txt"}, "밖의 경로")
}

func TestOfficialGrepSearchIgnoresCaseByDefault(t *testing.T) {
	ws := t.TempDir()
	writeTestFile(t, filepath.Join(ws, "a.txt"), "Hello\nhello\n")
	c := newOfficialCaller(t, ws)
	for _, disableRG := range []bool{false, true} { // rg 와 Go 대체 경로가 같아야 한다
		limits := defaultGrepLimits()
		limits.disableRG = disableRG
		for _, tc := range []struct {
			extra map[string]any
			want  int
		}{
			{nil, 2},
			{map[string]any{"CaseInsensitive": true}, 2},
			{map[string]any{"CaseInsensitive": false}, 1},
		} {
			args := map[string]any{"SearchPath": ws, "Query": "hello"}
			for k, v := range tc.extra {
				args[k] = v
			}
			res, err := c.ex.toolGrepSearchWithLimits(context.Background(), args, limits)
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := res["matches"].([]map[string]any); len(got) != tc.want {
				t.Fatalf("disableRG=%v %v: got %d want %d", disableRG, tc.extra, len(got), tc.want)
			}
		}
	}
}
