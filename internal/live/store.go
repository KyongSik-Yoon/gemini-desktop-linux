package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sam/gemini-remote-linux/internal/computeruse"
	"github.com/sam/gemini-remote-linux/internal/config"
)

// 100만 토큰당 달러. gemini-live-1 유료 요금이며 2026-12-19 에 확인했다.
// 계획 모드의 gemini-4-live 도 같은 값이다(2026-12-21 확인).
// https://aistudio.google.com/docs/pricing#gemini-live-1
const (
	usdTextIn   = 0.75
	usdAudioIn  = 3.00
	usdImageIn  = 1.00
	usdTextOut  = 4.50 // 생각 토큰 포함
	usdAudioOut = 12.00
)

// Usage는 종류별 토큰 수다.
type Usage struct {
	TextIn   int64 `json:"text_in"`
	AudioIn  int64 `json:"audio_in"`
	ImageIn  int64 `json:"image_in"`
	TextOut  int64 `json:"text_out"`
	AudioOut int64 `json:"audio_out"`
}

func (u *Usage) add(v Usage) {
	u.TextIn += v.TextIn
	u.AudioIn += v.AudioIn
	u.ImageIn += v.ImageIn
	u.TextOut += v.TextOut
	u.AudioOut += v.AudioOut
}

// USD는 공개 요금으로 어림한 금액이다.
func (u Usage) USD() float64 {
	return (float64(u.TextIn)*usdTextIn + float64(u.AudioIn)*usdAudioIn + float64(u.ImageIn)*usdImageIn +
		float64(u.TextOut)*usdTextOut + float64(u.AudioOut)*usdAudioOut) / 1e6
}

type monthUsage struct {
	Month  string `json:"month"`
	Runs   int    `json:"runs"`
	Tokens Usage  `json:"tokens"`
}

// 사용자에게 보여 줄 오류다. 서버가 준 글이나 키는 담지 않는다.
var (
	ErrNoKey     = errors.New("빠른 모드에 쓸 API 키가 없습니다. 설정 > 컴퓨터 사용에서 넣어 주세요")
	ErrBadKey    = errors.New("API 키가 맞지 않습니다. 설정 > 컴퓨터 사용에서 다시 넣어 주세요")
	ErrNoCredit  = errors.New("크레딧이 떨어졌습니다. 설정 > 컴퓨터 사용의 '남은 크레딧 보기'에서 확인해 주세요")
	ErrRateLimit = errors.New("지금은 빠른 모드를 너무 많이 썼습니다. 잠시 뒤 다시 하거나 빠른 모드를 꺼 주세요")
)

// Store는 API 키와 이번 달 사용량을 기억한다. 키는 밖으로 돌려주지 않는다.
type Store struct {
	dir      string
	checkURL string // 키를 확인할 주소
	now      func() time.Time

	mu    sync.Mutex
	key   string
	usage monthUsage
	warm  *warmConn // 작은 창이 열릴 때 미리 연 연결
}

const keyCheckURL = "https://generativelanguage.googleapis.com/v1beta/models/" + model

// NewStore는 설정 폴더에 저장된 키와 사용량을 읽는다.
func NewStore() *Store {
	dir, err := config.ConfigDir()
	if err != nil {
		dir = ""
	}
	return openStore(dir, keyCheckURL, time.Now)
}

func openStore(dir, checkURL string, now func() time.Time) *Store {
	s := &Store{dir: dir, checkURL: checkURL, now: now}
	if raw, err := os.ReadFile(s.keyPath()); err == nil {
		s.key = strings.TrimSpace(string(raw))
	}
	if raw, err := os.ReadFile(s.usagePath()); err == nil {
		_ = json.Unmarshal(raw, &s.usage)
	}
	return s
}

func (s *Store) keyPath() string   { return filepath.Join(s.dir, "live-api-key") }
func (s *Store) usagePath() string { return filepath.Join(s.dir, "live-usage.json") }

func (s *Store) currentKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key
}

// Info는 설정 화면에 보여 줄 내용이다.
func (s *Store) Info() computeruse.LiveInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := computeruse.LiveInfo{HasKey: s.key != ""}
	if s.usage.Month == s.now().Format("2006-01") {
		info.Runs, info.USD = s.usage.Runs, s.usage.Tokens.USD()
	}
	return info
}

// SetKey는 키가 정말 쓸 수 있는지 확인한 뒤 저장한다.
func (s *Store) SetKey(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	if len(key) < 20 || len(key) > 512 || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ErrBadKey
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.checkURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("x-goog-api-key", key)
	resp, err := httpClient.Do(req)
	if err != nil {
		return errors.New("API 키를 확인하지 못했습니다. 인터넷 연결을 보고 다시 해 주세요")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return explain(&statusError{code: resp.StatusCode, body: string(body)})
	}
	if err := writePrivate(s.keyPath(), []byte(key+"\n")); err != nil {
		return fmt.Errorf("API 키를 저장하지 못했습니다: %w", err)
	}
	s.mu.Lock()
	s.key = key
	s.mu.Unlock()
	s.Cool() // 옛 키로 연 연결은 쓰지 않는다
	return nil
}

// ClearKey는 저장한 키를 지운다.
func (s *Store) ClearKey() error {
	if err := os.Remove(s.keyPath()); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("API 키를 지우지 못했습니다: %w", err)
	}
	s.mu.Lock()
	s.key = ""
	s.mu.Unlock()
	s.Cool()
	return nil
}

// record는 작업 하나의 사용량을 이번 달 합계에 더한다.
func (s *Store) record(u Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if month := s.now().Format("2006-01"); s.usage.Month != month {
		s.usage = monthUsage{Month: month}
	}
	s.usage.Runs++
	s.usage.Tokens.add(u)
	raw, err := json.Marshal(s.usage)
	if err == nil {
		err = writePrivate(s.usagePath(), raw)
	}
	if err != nil {
		fmt.Printf("[live] 사용량 저장 실패: %v\n", err)
	}
}

func writePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".live-*") // 권한 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
