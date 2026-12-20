package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/sam/gemini-remote-linux/internal/cua"
)

// computerUseChanged는 컴퓨터 사용 상태를 화면에 알리고, 조작이나 허락 질문이 시작되면 작은 창을 띄운다.
// 휴대폰이나 다른 AI가 시킨 일이라 앱 창이 닫혀 있어도 묻고 멈출 수 있어야 한다.
func (d *Daemon) computerUseChanged() {
	d.notifyStatusChanged("computer_use")
	st := d.ComputerUse().State()
	busy := st.Active || st.Pending != nil
	if was := d.screenBusy.Swap(busy); busy && !was && d.showQuickBar != nil {
		go d.showQuickBar()
	}
}

// launchQuickBar는 작은 창 프로그램을 띄운다. 이미 떠 있으면 그 프로그램이 스스로 바로 끝난다.
// 띄우지 못해도 데스크톱 알림과 앱 창이 있으므로 조용히 넘어간다.
func launchQuickBar() {
	bin, err := exec.LookPath("gemini-ui")
	if self, selfErr := os.Executable(); selfErr == nil {
		if beside := filepath.Join(filepath.Dir(self), "gemini-ui"); isFile(beside) {
			bin, err = beside, nil
		}
	}
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	args := []string{bin, "--ask-watch"}
	// 데몬을 다시 켤 때 함께 꺼지지 않도록 따로 된 서비스로 띄운다.
	// 작은 창에서 연 앱 창은 작은 창이 끝나도 남아야 한다(KillMode).
	if _, err := exec.LookPath("systemd-run"); err == nil {
		args = append([]string{"systemd-run", "--user", "--collect", "--quiet", "--unit=gemini-quick", "--property=KillMode=process", "--"}, args...)
		_ = cua.SessionCommand(ctx, args[0], args[1:]...).Run()
		return
	}
	cmd := cua.SessionCommand(context.Background(), args[0], args[1:]...)
	if cmd.Start() == nil {
		_ = cmd.Wait()
	}
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
