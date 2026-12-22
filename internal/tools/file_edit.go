package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// textEdit은 파일 고치기 한 건이다. 줄 번호는 view_file과 같이 1부터 세고, 둘 다 0이면 파일 전체에서 찾는다.
type textEdit struct {
	oldText       string
	newText       string
	startLine     int
	endLine       int
	allowMultiple bool
}

// textSpan은 원본에서 갈아 끼울 바이트 구간이다.
type textSpan struct {
	start, end int
	newText    string
}

func parseTextEdit(args map[string]any) (textEdit, error) {
	ed := textEdit{
		oldText:       strArg(args, "old_str", "TargetContent"),
		newText:       strArg(args, "new_str", "ReplacementContent"),
		startLine:     intArg(args, 0, "start_line", "StartLine"),
		endLine:       intArg(args, 0, "end_line", "EndLine"),
		allowMultiple: boolArg(args, "allow_multiple", "AllowMultiple"),
	}
	if ed.oldText == "" {
		return textEdit{}, fmt.Errorf("바꿀 내용(TargetContent)이 비어 있어 치환할 수 없습니다")
	}
	return ed, nil
}

// parseReplacementChunks는 고칠 목록을 읽는다. 공식 스키마의 ReplacementChunks는 배열이 아니라 JSON 배열을 담은 글자다.
func parseReplacementChunks(args map[string]any) ([]textEdit, error) {
	var raw []any
	for _, key := range []string{"replacement_chunks", "ReplacementChunks"} {
		switch v := args[key].(type) {
		case []any:
			raw = v
		case string:
			if err := json.Unmarshal([]byte(v), &raw); err != nil {
				return nil, fmt.Errorf("ReplacementChunks 형식이 잘못되었습니다(JSON 배열이어야 함): %w", err)
			}
		}
		if len(raw) > 0 {
			break
		}
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("ReplacementChunks가 비어 있습니다")
	}
	edits := make([]textEdit, 0, len(raw))
	for i, item := range raw {
		chunk, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("ReplacementChunks의 %d번째 항목이 객체가 아닙니다", i+1)
		}
		ed, err := parseTextEdit(chunk)
		if err != nil {
			return nil, fmt.Errorf("ReplacementChunks의 %d번째 항목: %w", i+1, err)
		}
		edits = append(edits, ed)
	}
	return edits, nil
}

// lineStartOffsets는 각 줄이 시작하는 바이트 위치다.
func lineStartOffsets(text string) []int {
	starts := make([]int, 1, strings.Count(text, "\n")+1)
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// lineOf는 바이트 위치가 몇 번째 줄인지 돌려준다.
func lineOf(starts []int, offset int) int {
	return sort.SearchInts(starts, offset+1)
}

// applyTextEdits는 모든 고치기를 원본 기준으로 찾아 한 번에 반영하고, 새 본문과 바꾼 곳의 수를 돌려준다.
// 하나라도 못 찾거나 어디를 고칠지 분명하지 않으면 아무것도 바꾸지 않고 오류를 낸다.
func applyTextEdits(text string, edits []textEdit) (string, int, error) {
	starts := lineStartOffsets(text)
	var spans []textSpan
	for _, ed := range edits {
		found, err := locateTextEdit(text, starts, ed)
		if err != nil {
			return "", 0, err
		}
		spans = append(spans, found...)
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })

	var sb strings.Builder
	pos := 0
	for _, sp := range spans {
		if sp.start < pos {
			return "", 0, fmt.Errorf("고칠 곳이 서로 겹칩니다(%d번째 줄)", lineOf(starts, sp.start))
		}
		sb.WriteString(text[pos:sp.start])
		sb.WriteString(sp.newText)
		pos = sp.end
	}
	sb.WriteString(text[pos:])
	return sb.String(), len(spans), nil
}

func locateTextEdit(text string, starts []int, ed textEdit) ([]textSpan, error) {
	lo, hi := 0, len(text)
	where := "파일"
	if ed.startLine != 0 || ed.endLine != 0 {
		if ed.startLine < 1 || ed.endLine < ed.startLine || ed.startLine > len(starts) {
			return nil, fmt.Errorf("줄 범위가 잘못되었습니다: StartLine=%d, EndLine=%d (파일은 %d줄)", ed.startLine, ed.endLine, len(starts))
		}
		lo = starts[ed.startLine-1]
		if ed.endLine < len(starts) {
			hi = starts[ed.endLine]
		}
		where = fmt.Sprintf("%d-%d번째 줄", ed.startLine, ed.endLine)
	}

	found := findTextSpans(text, lo, hi, ed)
	if len(found) == 0 {
		msg := where + "에서 TargetContent를 찾을 수 없습니다"
		if others := findTextSpans(text, 0, len(text), ed); len(others) > 0 {
			msg += "(같은 내용이 있는 줄: " + spanLines(starts, others) + ")"
		}
		return nil, fmt.Errorf("%s", msg)
	}
	if len(found) > 1 && !ed.allowMultiple {
		return nil, fmt.Errorf("%s에 TargetContent가 여러 번 나옵니다(줄: %s). AllowMultiple을 true로 하거나 줄 범위를 좁혀 주세요", where, spanLines(starts, found))
	}
	return found, nil
}

func findTextSpans(text string, lo, hi int, ed textEdit) []textSpan {
	var out []textSpan
	for lo < hi {
		i := strings.Index(text[lo:hi], ed.oldText)
		if i < 0 {
			break
		}
		start := lo + i
		lo = start + len(ed.oldText)
		out = append(out, textSpan{start: start, end: lo, newText: ed.newText})
	}
	return out
}

func spanLines(starts []int, spans []textSpan) string {
	const maxShown = 10
	var parts []string
	for i, sp := range spans {
		if i == maxShown {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, strconv.Itoa(lineOf(starts, sp.start)))
	}
	return strings.Join(parts, ", ")
}

func (e *Executor) editFile(rawPath string, edits []textEdit) (map[string]any, error) {
	p, err := e.validatePathInWorkspace(rawPath)
	if err != nil {
		return nil, err
	}
	data, err := readRegularFileLimited(p, maxReadFileBytes)
	if err != nil {
		return nil, err
	}
	updated, replaced, err := applyTextEdits(string(data), edits)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if err := os.WriteFile(p, []byte(updated), existingFilePerm(p)); err != nil {
		return nil, err
	}
	return map[string]any{
		"success":            true,
		"path":               p,
		"applied_edits":      len(edits),
		"total_replacements": replaced,
	}, nil
}

func (e *Executor) toolReplaceFileContent(args map[string]any) (map[string]any, error) {
	ed, err := parseTextEdit(args)
	if err != nil {
		return nil, err
	}
	return e.editFile(strArg(args, "path", "TargetFile"), []textEdit{ed})
}

func (e *Executor) toolMultiReplaceFileContent(args map[string]any) (map[string]any, error) {
	edits, err := parseReplacementChunks(args)
	if err != nil {
		return nil, err
	}
	return e.editFile(strArg(args, "path", "TargetFile"), edits)
}
