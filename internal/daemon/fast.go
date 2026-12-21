package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"

	"github.com/sam/gemini-remote-linux/internal/config"
	"github.com/sam/gemini-remote-linux/internal/cua"
	"github.com/sam/gemini-remote-linux/internal/live"
	"github.com/sam/gemini-remote-linux/internal/robin"
)

// RunFastComputerUse는 부탁 하나를 실시간 API로 처리한다. 문지기와 화면 알림은 보통 때와 같은 것을 쓴다.
func (d *Daemon) RunFastComputerUse(ctx context.Context, prompt string, onText func(all string) error) (string, error) {
	set := d.cfg.GetComputerUse()
	if !set.Enabled || !set.FastMode {
		return "", errors.New("빠른 모드가 꺼져 있습니다. 설정 > 컴퓨터 사용에서 켜 주세요")
	}
	var id [8]byte
	_, _ = rand.Read(id[:])
	sid := "fast-" + hex.EncodeToString(id[:])
	defer func() {
		// 여기서 문지기의 EndTurn 도 불려 "한 번 허용"이 사라진다.
		d.recordToolEvent(robin.ToolExecEvent{SessionID: sid, ToolName: "fast_mode", Phase: "turn_completed"})
	}()
	return d.live.Run(ctx, d.executor, sid, prompt, d.fastMode(set), live.Hooks{
		Text: onText,
		Used: func() { d.notifyStatusChanged("computer_use") }, // 바뀐 사용량을 화면에 알린다
		Tool: func(name string, done bool, err error) {
			ev := robin.ToolExecEvent{SessionID: sid, ToolName: name, Phase: "started"}
			switch {
			case done && err != nil:
				ev.Phase, ev.Error = "error", err.Error()
			case done:
				ev.Phase = "finished"
			}
			d.recordToolEvent(ev)
		},
	})
}

// fastMode는 빠른 모드를 어떻게 돌릴지다. 이름을 읽을 도우미가 없는데 생각을 끄면 덜 정확하므로 그때는 계획 모드로 하지 않는다.
func (d *Daemon) fastMode(set config.ComputerUseConfig) live.Mode {
	return live.Mode{Plan: set.FastPlan && cua.NamesReady(), Web: d.ComputerUse().AdvertiseWeb()}
}

// WarmFastComputerUse는 작은 창이 열리면 빠른 모드 연결을 미리 열고, 부탁 없이 닫히면 닫는다.
// 빠른 모드가 꺼져 있으면 열지 않는다.
func (d *Daemon) WarmFastComputerUse(on bool) {
	if !on {
		d.live.Cool()
		return
	}
	if set := d.cfg.GetComputerUse(); set.Enabled && set.FastMode {
		d.live.Warm(d.fastMode(set))
	}
}

// SetLiveKey는 빠른 모드의 API 키를 확인하고 저장한다. 빈 문자열이면 지운다.
func (d *Daemon) SetLiveKey(ctx context.Context, key string) error {
	var err error
	if key == "" {
		err = d.live.ClearKey()
	} else {
		err = d.live.SetKey(ctx, key)
	}
	if err == nil {
		d.notifyStatusChanged("computer_use")
	}
	return err
}

// SetChromeKey는 크롬 조종의 열쇠를 저장한다. 빈 문자열이면 지운다.
func (d *Daemon) SetChromeKey(key string) error {
	var err error
	if key == "" {
		err = d.chrome.ClearKey()
	} else {
		err = d.chrome.SetKey(key)
	}
	if err != nil {
		return err
	}
	if set := d.cfg.GetComputerUse(); set.Enabled && set.Chrome && d.chrome.Need() == "" {
		go d.chrome.Prepare()
	}
	d.notifyStatusChanged("computer_use")
	return nil
}
