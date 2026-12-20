package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/sam/gemini-remote-linux/internal/proto"
)

// 컴퓨터 사용을 어느 길로 할지. auto는 사용자가 설정에서 고른 대로 한다.
const (
	computerUseAuto   = "auto"
	computerUseFast   = "fast"
	computerUseNormal = "normal"

	computerUseMention = "@Computer Use"
	// fastSessionPrefix는 빠른 모드 작업의 번호 앞부분이다(daemon.RunFastComputerUse).
	fastSessionPrefix = "fast-"
)

var errDaemonDown = errors.New("컴퓨터 사용은 이 PC의 gemini-remote 데몬이 실행 중일 때만 됩니다 (systemctl --user start gemini-remote)")

type computerUseSettings struct {
	Enabled  bool `json:"enabled"`
	FastMode bool `json:"fast_mode"`
	Live     struct {
		HasKey bool `json:"has_key"`
	} `json:"live"`
}

func (s *BridgeServer) daemonComputerUse(ctx context.Context) (computerUseSettings, error) {
	var st computerUseSettings
	sock := strings.TrimSpace(s.daemonSocketPath)
	if sock == "" {
		return st, errDaemonDown
	}
	ctx, cancel := context.WithTimeout(ctx, bridgeDefaultDaemonSubTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/v1/computer-use", nil)
	if err != nil {
		return st, err
	}
	resp, err := s.getDaemonHTTPClient(sock).Do(req)
	if err != nil {
		return st, errDaemonDown
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return st, errDaemonDown
	}
	return st, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&st)
}

// pickComputerUse는 이 부탁을 빠른 모드로 보낼지 정한다. 설정은 사용자의 것이라 여기서 켜지 않는다.
func (s *BridgeServer) pickComputerUse(ctx context.Context, mode string, args bridgeRunArgs) (fast bool, err error) {
	switch mode {
	case computerUseAuto, computerUseFast, computerUseNormal:
	default:
		return false, fmt.Errorf("computer_use 값은 auto, fast, normal 중 하나여야 합니다: %q", mode)
	}
	st, err := s.daemonComputerUse(ctx)
	if err != nil {
		return false, err
	}
	if !st.Enabled {
		return false, errors.New("컴퓨터 사용이 꺼져 있습니다. 사용자에게 Gemini 앱의 설정 > 컴퓨터 사용에서 켜 달라고 하세요")
	}
	ready := st.FastMode && st.Live.HasKey
	// 빠른 모드는 앞의 대화도, 파일도, 모델 고르기도 없다.
	onlyNormal := strings.TrimSpace(args.ConversationID) != "" || len(args.FilePaths) > 0 ||
		strings.TrimSpace(args.Model) != "" || strings.TrimSpace(args.ThinkingLevel) != ""
	switch {
	case mode == computerUseNormal:
		return false, nil
	case mode == computerUseAuto:
		return ready && !onlyNormal, nil
	case !ready:
		return false, errors.New("빠른 모드가 꺼져 있거나 API 키가 없습니다. 사용자에게 설정 > 컴퓨터 사용에서 켜 달라고 하거나 computer_use를 normal로 부르세요")
	case onlyNormal:
		return false, errors.New("빠른 모드는 conversation_id, file_paths, model, thinking_level을 쓸 수 없습니다. 빼고 부르거나 computer_use를 normal로 부르세요")
	}
	return true, nil
}

func withComputerUseMention(prompt string) string {
	if strings.Contains(strings.ToLower(prompt), strings.ToLower(computerUseMention)) {
		return prompt
	}
	return computerUseMention + " " + prompt
}

// streamFastComputerUse는 데몬의 빠른 모드를 StreamQuery와 같은 모양으로 쓴다.
// ctx가 끝나면 연결이 닫히고, 데몬도 하던 조작을 멈춘다.
func (s *BridgeServer) streamFastComputerUse(ctx context.Context, params proto.ChatQueryParams, onChunk func(proto.ChatStreamChunk) error) (*proto.ChatStreamChunk, error) {
	body, err := json.Marshal(proto.ChatQueryParams{Text: params.Text, FastComputerUse: true})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix/v1/chat/stream", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.getDaemonHTTPClient(strings.TrimSpace(s.daemonSocketPath)).Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errDaemonDown
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("빠른 모드를 시작하지 못했습니다 (%d): %s", resp.StatusCode, bytes.TrimSpace(raw))
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 16*1024), bridgeMaxStreamedTextBytes)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		if name, ok := strings.CutPrefix(line, "event:"); ok {
			event = strings.TrimSpace(name)
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		if event == "error" {
			var msg struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal([]byte(data), &msg)
			return nil, errors.New(msg.Error)
		}
		var ch proto.ChatStreamChunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return nil, fmt.Errorf("빠른 모드 응답 해석 실패: %w", err)
		}
		if event == "done" {
			return &ch, nil
		}
		if err := onChunk(ch); err != nil {
			return nil, err
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("빠른 모드가 끝났다는 말 없이 연결이 끊겼습니다")
}
