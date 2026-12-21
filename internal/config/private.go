package config

import (
	"os"
	"path/filepath"
)

// WritePrivate는 열쇠처럼 나만 볼 파일을 권한 0600으로 저장한다. 쓰다 끊겨도 옛 파일이 남는다.
func WritePrivate(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".private-*") // 권한 0600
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
