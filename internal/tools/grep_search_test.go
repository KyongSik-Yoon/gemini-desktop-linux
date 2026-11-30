package tools

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sam/gemini-remote-linux/internal/config"
)

func TestGrepSearchRGAndGoFallbackParity(t *testing.T) {
	ws := t.TempDir()

	// 일반 소스 파일
	mustWrite := func(rel string, data []byte) {
		t.Helper()
		full := filepath.Join(ws, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	mustWrite("src/app.go", []byte("package main\n// NeedleToken here\nconst flag = \"--dash-query\"\nvar x = \"foo123\"\nvar y = \"alpha[0\"\n"))
	mustWrite("src/upper.txt", []byte("ALPHA[0 matched\n"))

	// 빌드 산출물 디렉터리는 스킵되어야 함
	mustWrite("target/debug/out.txt", []byte("NeedleToken inside rust target\n"))
	mustWrite("build/out.txt", []byte("NeedleToken inside gradle build\n"))
	mustWrite("dist/bundle.js", []byte("NeedleToken inside dist\n"))
	mustWrite(".venv/lib.py", []byte("NeedleToken inside venv\n"))

	// 바이너리 파일(NUL 바이트 조기 판별)은 두 경로 모두 스킵되어야 함
	binWithNul := append([]byte("header\x00"), bytes.Repeat([]byte("NeedleToken\n"), 2000)...)
	mustWrite("src/binary_no_ext", binWithNul)
	// 확장자 기반 사전 스킵은 Go 폴백 전용 최적화로 검증
	mustWrite("src/fake.rlib", []byte("ExtSkipOnlyToken inside rlib\n"))

	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)

	modes := []struct {
		name      string
		disableRG bool
	}{
		{name: "go-fallback", disableRG: true},
	}
	if _, err := exec.LookPath("rg"); err == nil {
		modes = append(modes, struct {
			name      string
			disableRG bool
		}{name: "ripgrep", disableRG: false})
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			limits := defaultGrepLimits()
			limits.disableRG = mode.disableRG

			// 1) 빌드 디렉터리 및 바이너리 제외 확인
			res, err := ex.toolGrepSearchWithLimits(context.Background(), map[string]any{
				"path":  ws,
				"query": "NeedleToken",
			}, limits)
			if err != nil {
				t.Fatalf("grep failed: %v", err)
			}
			matches, _ := res["matches"].([]map[string]any)
			if len(matches) != 1 {
				t.Fatalf("expected exactly 1 match (build/binary skipped), got %d: %+v", len(matches), matches)
			}
			if !strings.HasSuffix(matches[0]["path"].(string), filepath.Join("src", "app.go")) {
				t.Fatalf("unexpected match path: %+v", matches[0])
			}
			if matches[0]["line_number"] != 2 {
				t.Fatalf("unexpected line_number: %+v", matches[0])
			}

			// 2) 대시(-)로 시작하는 쿼리 안전 처리
			dashRes, err := ex.toolGrepSearchWithLimits(context.Background(), map[string]any{
				"path":  ws,
				"query": "--dash-query",
			}, limits)
			if err != nil {
				t.Fatalf("dash query failed: %v", err)
			}
			if m, _ := dashRes["matches"].([]map[string]any); len(m) != 1 {
				t.Fatalf("expected 1 match for --dash-query, got %+v", m)
			}

			// 3) 정규식 검색
			reRes, err := ex.toolGrepSearchWithLimits(context.Background(), map[string]any{
				"path":     ws,
				"query":    "foo[0-9]+",
				"is_regex": true,
			}, limits)
			if err != nil {
				t.Fatalf("regex query failed: %v", err)
			}
			if m, _ := reRes["matches"].([]map[string]any); len(m) != 1 {
				t.Fatalf("expected 1 regex match, got %+v", m)
			}

			// 4) 잘못된 정규식 폴백 + case_insensitive 유지
			fbRes, err := ex.toolGrepSearchWithLimits(context.Background(), map[string]any{
				"path":             ws,
				"query":            "ALPHA[0",
				"is_regex":         true,
				"case_insensitive": true,
			}, limits)
			if err != nil {
				t.Fatalf("invalid regex fallback failed: %v", err)
			}
			if m, _ := fbRes["matches"].([]map[string]any); len(m) != 2 {
				t.Fatalf("expected 2 matches on invalid regex fallback, got %d: %+v", len(m), m)
			}

			// 5) Go 폴백에서는 바이너리 확장자(.rlib)를 open 전 사전 스킵
			if mode.disableRG {
				extRes, err := ex.toolGrepSearchWithLimits(context.Background(), map[string]any{
					"path":  ws,
					"query": "ExtSkipOnlyToken",
				}, limits)
				if err != nil {
					t.Fatalf("ext skip query failed: %v", err)
				}
				if m, _ := extRes["matches"].([]map[string]any); len(m) != 0 {
					t.Fatalf("expected 0 matches for skipped .rlib extension, got %+v", m)
				}
			}
		})
	}
}

func TestGrepSearchContextCancelAndLimits(t *testing.T) {
	ws := t.TempDir()
	for i := 0; i < 10; i++ {
		p := filepath.Join(ws, "file_"+string(rune('a'+i))+".txt")
		content := strings.Repeat("MATCH_LINE_CONTENT\n", 20)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write failed: %v", err)
		}
	}

	ex := NewExecutor(&config.Config{ConnectedFolders: []string{ws}}, nil, nil, nil)

	// 1) 이미 취소된 context는 에러 반환
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	limits := defaultGrepLimits()
	limits.disableRG = true
	if _, err := ex.toolGrepSearchWithLimits(canceledCtx, map[string]any{"path": ws, "query": "MATCH_LINE"}, limits); err == nil {
		t.Fatalf("취소된 컨텍스트는 오류를 반환해야 함")
	}

	// 2) maxMatches 상한에서 조기 종료 및 truncated=true
	limits = defaultGrepLimits()
	limits.disableRG = true
	limits.maxMatches = 5
	res, err := ex.toolGrepSearchWithLimits(context.Background(), map[string]any{"path": ws, "query": "MATCH_LINE"}, limits)
	if err != nil {
		t.Fatalf("maxMatches 테스트 실패: %v", err)
	}
	if m, _ := res["matches"].([]map[string]any); len(m) != 5 {
		t.Fatalf("expected 5 matches, got %d", len(m))
	}
	if trunc, _ := res["truncated"].(bool); !trunc {
		t.Fatalf("expected truncated=true when maxMatches hit")
	}

	// 3) maxFiles 상한에서 조기 종료 및 truncated=true
	limits = defaultGrepLimits()
	limits.disableRG = true
	limits.maxFiles = 2
	res, err = ex.toolGrepSearchWithLimits(context.Background(), map[string]any{"path": ws, "query": "NO_SUCH_TOKEN"}, limits)
	if err != nil {
		t.Fatalf("maxFiles 테스트 실패: %v", err)
	}
	if trunc, _ := res["truncated"].(bool); !trunc {
		t.Fatalf("expected truncated=true when maxFiles hit")
	}

	// 4) maxBytes 상한에서 조기 종료 및 truncated=true
	limits = defaultGrepLimits()
	limits.disableRG = true
	limits.maxBytes = 100
	res, err = ex.toolGrepSearchWithLimits(context.Background(), map[string]any{"path": ws, "query": "NO_SUCH_TOKEN"}, limits)
	if err != nil {
		t.Fatalf("maxBytes 테스트 실패: %v", err)
	}
	if trunc, _ := res["truncated"].(bool); !trunc {
		t.Fatalf("expected truncated=true when maxBytes hit")
	}

	// 5) 내부 타임아웃 발생 시 에러 대신 부분 결과 + truncated/timed_out 반환
	limits = defaultGrepLimits()
	limits.disableRG = true
	limits.timeout = time.Nanosecond
	time.Sleep(time.Millisecond)
	res, err = ex.toolGrepSearchWithLimits(context.Background(), map[string]any{"path": ws, "query": "MATCH_LINE"}, limits)
	if err != nil {
		t.Fatalf("내부 타임아웃은 부분 결과를 반환해야 함: %v", err)
	}
	if trunc, _ := res["truncated"].(bool); !trunc {
		t.Fatalf("내부 타임아웃 시 truncated=true여야 함: %+v", res)
	}
}
