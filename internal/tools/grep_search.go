package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	grepMaxMatches        = 100
	grepSearchTimeout     = 20 * time.Second
	grepBinaryProbeBytes  = 8 * 1024
	grepMaxFilesScanned   = 20000
	grepMaxBytesScanned   = 256 * 1024 * 1024 // 256MB
	grepLineTruncateBytes = 300
)

var grepSkipDirs = map[string]struct{}{
	".git":          {},
	"node_modules":  {},
	"target":        {},
	"build":         {},
	"dist":          {},
	".gradle":       {},
	".venv":         {},
	"venv":          {},
	"__pycache__":   {},
	".next":         {},
	".nuxt":         {},
	".cache":        {},
	"vendor":        {},
	".idea":         {},
	".tox":          {},
	".mypy_cache":   {},
	".pytest_cache": {},
	"coverage":      {},
	".turbo":        {},
	".svelte-kit":   {},
}

var grepSkipExts = map[string]struct{}{
	".png": {}, ".jpg": {}, ".jpeg": {}, ".gif": {}, ".webp": {}, ".ico": {}, ".bmp": {},
	".pdf": {}, ".zip": {}, ".tar": {}, ".gz": {}, ".bz2": {}, ".xz": {}, ".zst": {}, ".7z": {}, ".rar": {},
	".jar": {}, ".war": {}, ".ear": {}, ".class": {},
	".o": {}, ".a": {}, ".so": {}, ".dylib": {}, ".dll": {}, ".exe": {}, ".rlib": {}, ".rmeta": {}, ".wasm": {},
	".pyc": {}, ".pyo": {},
	".mp3": {}, ".mp4": {}, ".mov": {}, ".avi": {}, ".mkv": {}, ".wav": {}, ".flac": {},
	".woff": {}, ".woff2": {}, ".ttf": {}, ".otf": {}, ".eot": {},
	".db": {}, ".sqlite": {}, ".sqlite3": {},
	".bin": {}, ".dat": {}, ".pack": {}, ".idx": {}, ".bundle": {},
}

type grepMatcher struct {
	useRegex        bool
	caseInsensitive bool
	queryBytes      []byte
	lowerASCII      []byte // 리터럴 + 대소문자 무시 + ASCII 전용 빠른 경로
	prefixBytes     []byte // 정규식 리터럴 접두사 선필터링
	prefixComplete  bool
	re              *regexp.Regexp
}

func newGrepMatcher(query string, isRegex, caseInsensitive bool) *grepMatcher {
	m := &grepMatcher{
		useRegex:        isRegex,
		caseInsensitive: caseInsensitive,
	}
	flags := ""
	if caseInsensitive {
		flags = "(?i)"
	}

	if isRegex {
		re, err := regexp.Compile(flags + query)
		if err == nil {
			m.re = re
			if !caseInsensitive {
				if prefix, complete := re.LiteralPrefix(); prefix != "" {
					m.prefixBytes = []byte(prefix)
					m.prefixComplete = complete
				}
			}
			return m
		}
		// 잘못된 정규식은 case_insensitive를 유지한 채 리터럴 검색으로 폴백
		m.useRegex = false
	}

	m.queryBytes = []byte(query)
	if caseInsensitive {
		if isASCIIString(query) {
			m.lowerASCII = []byte(strings.ToLower(query))
		} else {
			m.re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
		}
	}
	return m
}

func (m *grepMatcher) matchLine(line []byte) bool {
	if m.useRegex {
		if len(m.prefixBytes) > 0 {
			if !bytes.Contains(line, m.prefixBytes) {
				return false
			}
			if m.prefixComplete {
				return true
			}
		}
		return m.re.Match(line)
	}
	if !m.caseInsensitive {
		return bytes.Contains(line, m.queryBytes)
	}
	if len(m.lowerASCII) > 0 {
		return containsFoldASCII(line, m.lowerASCII)
	}
	return m.re.Match(line)
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// containsFoldASCII는 추가 할당 없이 ASCII 대소문자 무시 부분 문자열 포함 여부를 판별한다.
func containsFoldASCII(haystack, lowerNeedle []byte) bool {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return true
	}
	if len(haystack) < nLen {
		return false
	}
	first := lowerNeedle[0]
	limit := len(haystack) - nLen
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != first {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			hc := haystack[i+j]
			if hc >= 'A' && hc <= 'Z' {
				hc += 'a' - 'A'
			}
			if hc != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

type grepLimits struct {
	maxMatches   int
	maxFiles     int
	maxBytes     int64
	timeout      time.Duration
	disableRG    bool
}

func defaultGrepLimits() grepLimits {
	return grepLimits{
		maxMatches: grepMaxMatches,
		maxFiles:   grepMaxFilesScanned,
		maxBytes:   grepMaxBytesScanned,
		timeout:    grepSearchTimeout,
	}
}

func (e *Executor) toolGrepSearch(ctx context.Context, args map[string]any) (map[string]any, error) {
	return e.toolGrepSearchWithLimits(ctx, args, defaultGrepLimits())
}

func (e *Executor) toolGrepSearchWithLimits(ctx context.Context, args map[string]any, limits grepLimits) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	query := strArg(args, "query", "Query")
	if query == "" {
		return nil, fmt.Errorf("query가 비어 있습니다")
	}
	searchPath, err := e.validatePathInWorkspace(strArg(args, "path", "SearchPath"))
	if err != nil {
		return nil, err
	}
	isRegex := boolArg(args, "is_regex", "IsRegex")
	caseInsensitive := boolArgOr(args, true, "case_insensitive", "CaseInsensitive") // 공식 기본값은 true

	matcher := newGrepMatcher(query, isRegex, caseInsensitive)

	searchCtx := ctx
	var cancel context.CancelFunc
	if limits.timeout > 0 {
		searchCtx, cancel = context.WithTimeout(ctx, limits.timeout)
		defer cancel()
	}

	if !limits.disableRG {
		if rgPath, lookErr := exec.LookPath("rg"); lookErr == nil {
			matches, truncated, timedOut, rgErr := e.grepWithRG(ctx, searchCtx, rgPath, searchPath, query, matcher.useRegex, caseInsensitive, limits.maxMatches)
			if rgErr == nil {
				return buildGrepResult(matches, truncated, timedOut), nil
			}
			// 상위 컨텍스트가 이미 취소된 경우 폴백하지 않고 즉시 종료
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
	}

	matches, truncated, timedOut, goErr := e.grepWithGo(ctx, searchCtx, searchPath, matcher, limits)
	if goErr != nil {
		return nil, goErr
	}
	return buildGrepResult(matches, truncated, timedOut), nil
}

func buildGrepResult(matches []map[string]any, truncated, timedOut bool) map[string]any {
	res := map[string]any{
		"matches":   matches,
		"truncated": truncated,
	}
	if timedOut {
		res["timed_out"] = true
	}
	return res
}

type rgJSONEvent struct {
	Type string `json:"type"`
	Data struct {
		Path struct {
			Text string `json:"text"`
		} `json:"path"`
		Lines struct {
			Text string `json:"text"`
		} `json:"lines"`
		LineNumber int `json:"line_number"`
	} `json:"data"`
}

func (e *Executor) grepWithRG(
	parentCtx, searchCtx context.Context,
	rgPath, searchPath, query string,
	useRegex, caseInsensitive bool,
	maxMatches int,
) ([]map[string]any, bool, bool, error) {
	rgCtx, rgCancel := context.WithCancel(searchCtx)
	defer rgCancel()

	rgArgs := []string{
		"--json",
		"--no-follow",
		"--hidden",
		fmt.Sprintf("--max-filesize=%d", maxReadFileBytes),
	}
	for dir := range grepSkipDirs {
		rgArgs = append(rgArgs, "--glob=!"+dir+"/")
	}
	// 홈 디렉터리 전체가 연결된 경우에도 민감 경로를 사전에 제외
	rgArgs = append(rgArgs, "--glob=!.ssh/", "--glob=!.gnupg/", "--glob=!.aws/")

	if caseInsensitive {
		rgArgs = append(rgArgs, "-i")
	} else {
		rgArgs = append(rgArgs, "-s")
	}
	if !useRegex {
		rgArgs = append(rgArgs, "-F")
	}
	rgArgs = append(rgArgs, "-e", query, "--", searchPath)

	cmd := exec.CommandContext(rgCtx, rgPath, rgArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, false, err
	}

	var matches []map[string]any
	truncated := false
	reader := bufio.NewReaderSize(stdout, 64*1024)
	matchMarker := []byte(`"type":"match"`)

	for {
		line, readErr := readLineNoLimit(reader)
		if len(line) > 0 && bytes.Contains(line, matchMarker) {
			var ev rgJSONEvent
			if json.Unmarshal(line, &ev) == nil && ev.Type == "match" && ev.Data.Path.Text != "" {
				p := ev.Data.Path.Text
				if !isSensitivePath(p, p) {
					text := strings.TrimRight(ev.Data.Lines.Text, "\r\n")
					matches = append(matches, map[string]any{
						"path":         p,
						"line_number":  ev.Data.LineNumber,
						"line_content": truncateStr(text, grepLineTruncateBytes),
					})
					if len(matches) >= maxMatches {
						truncated = true
						rgCancel()
						killProcessGroup(cmd)
						break
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			break
		}
	}

	if searchCtx.Err() != nil {
		killProcessGroup(cmd)
	}
	waitErr := cmd.Wait()

	if truncated {
		return matches, true, false, nil
	}
	if parentCtx.Err() != nil {
		return nil, false, false, parentCtx.Err()
	}
	if errors.Is(searchCtx.Err(), context.DeadlineExceeded) {
		return matches, true, true, nil
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		// rg 종료 코드 1은 "매치 없음" (정상)
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == 1 {
			return matches, false, false, nil
		}
		return nil, false, false, waitErr
	}
	return matches, false, false, nil
}

func (e *Executor) grepWithGo(
	parentCtx, searchCtx context.Context,
	searchPath string,
	matcher *grepMatcher,
	limits grepLimits,
) ([]map[string]any, bool, bool, error) {
	var matches []map[string]any
	truncated := false
	timedOut := false
	filesScanned := 0
	var bytesScanned int64

	probeBuf := make([]byte, grepBinaryProbeBytes)
	stopErr := errors.New("grep-stop")

	walkErr := filepath.WalkDir(searchPath, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if searchCtx.Err() != nil {
			if parentCtx.Err() != nil {
				return parentCtx.Err()
			}
			truncated = true
			timedOut = true
			return stopErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if path != searchPath {
				if _, skip := grepSkipDirs[d.Name()]; skip {
					return filepath.SkipDir
				}
				if isSensitivePath(path, path) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if isSensitivePath(path, path) {
			return nil
		}
		if _, skipExt := grepSkipExts[strings.ToLower(filepath.Ext(d.Name()))]; skipExt {
			return nil
		}
		if limits.maxFiles > 0 && filesScanned >= limits.maxFiles {
			truncated = true
			return stopErr
		}
		if limits.maxBytes > 0 && bytesScanned >= limits.maxBytes {
			truncated = true
			return stopErr
		}

		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxReadFileBytes {
			return nil
		}

		filesScanned++
		hitLimit, hitTimeout, scanErr := scanFileForGrep(
			parentCtx, searchCtx, path, matcher, probeBuf,
			limits, &bytesScanned, &matches,
		)
		if scanErr != nil {
			return scanErr
		}
		if hitTimeout {
			truncated = true
			timedOut = true
			return stopErr
		}
		if hitLimit {
			truncated = true
			return stopErr
		}
		return nil
	})

	if walkErr != nil && !errors.Is(walkErr, stopErr) {
		if parentCtx.Err() != nil {
			return nil, false, false, parentCtx.Err()
		}
		return nil, false, false, walkErr
	}
	return matches, truncated, timedOut, nil
}

type countingReader struct {
	r     io.Reader
	total *int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	*c.total += int64(n)
	return n, err
}

func scanFileForGrep(
	parentCtx, searchCtx context.Context,
	path string,
	matcher *grepMatcher,
	probeBuf []byte,
	limits grepLimits,
	bytesScanned *int64,
	matches *[]map[string]any,
) (hitLimit bool, hitTimeout bool, err error) {
	f, openErr := os.Open(path)
	if openErr != nil {
		return false, false, nil
	}
	defer f.Close()

	// 1) 앞부분(최대 8KB)만 먼저 읽어 NUL 바이트가 있으면 바이너리로 즉시 건너뜀
	n, probeErr := io.ReadFull(f, probeBuf)
	if probeErr != nil && !errors.Is(probeErr, io.EOF) && !errors.Is(probeErr, io.ErrUnexpectedEOF) {
		return false, false, nil
	}
	*bytesScanned += int64(n)
	if n == 0 || bytes.IndexByte(probeBuf[:n], 0) != -1 {
		return false, false, nil
	}

	var src io.Reader
	if errors.Is(probeErr, io.EOF) || errors.Is(probeErr, io.ErrUnexpectedEOF) {
		src = bytes.NewReader(probeBuf[:n])
	} else {
		rem := int64(maxReadFileBytes) - int64(n)
		if limits.maxBytes > 0 {
			budgetRem := limits.maxBytes - *bytesScanned
			if budgetRem <= 0 {
				return true, false, nil
			}
			if budgetRem < rem {
				rem = budgetRem
			}
		}
		src = io.MultiReader(
			bytes.NewReader(probeBuf[:n]),
			&countingReader{r: io.LimitReader(f, rem), total: bytesScanned},
		)
	}

	reader := bufio.NewReaderSize(src, 32*1024)
	lineNo := 0
	for {
		if lineNo&0x3ff == 0 && searchCtx.Err() != nil {
			if parentCtx.Err() != nil {
				return false, false, parentCtx.Err()
			}
			return true, true, nil
		}

		line, readErr := readLineNoLimit(reader)
		if len(line) > 0 {
			lineNo++
			// 본문 중간에 NUL 바이트가 나오면 바이너리 파일로 간주하고 중단
			if bytes.IndexByte(line, 0) != -1 {
				return false, false, nil
			}
			trimmed := bytes.TrimRight(line, "\r\n")
			if matcher.matchLine(trimmed) {
				*matches = append(*matches, map[string]any{
					"path":         path,
					"line_number":  lineNo,
					"line_content": truncateStr(string(trimmed), grepLineTruncateBytes),
				})
				if len(*matches) >= limits.maxMatches {
					return true, false, nil
				}
			}
			if limits.maxBytes > 0 && *bytesScanned >= limits.maxBytes {
				return true, false, nil
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return false, false, nil
			}
			return false, false, nil
		}
	}
}

// readLineNoLimit는 긴 줄에서도 bufio.Scanner의 토큰 제한 오류 없이 한 줄을 읽는다.
func readLineNoLimit(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		return line, err
	}
	var full []byte
	full = append(full, line...)
	for errors.Is(err, bufio.ErrBufferFull) {
		line, err = r.ReadSlice('\n')
		full = append(full, line...)
	}
	return full, err
}
