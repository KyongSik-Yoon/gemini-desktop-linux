package cua

import "context"

// Display는 모니터 하나다. 좌표는 데스크톱 전체 기준의 논리 픽셀이다.
type Display struct {
	Name       string
	X, Y, W, H int
	Focused    bool
}

// Shot은 모니터 하나를 찍은 사진과, 그 사진의 좌표를 데스크톱 좌표로 바꾸는 정보다.
// 모니터를 모두 한 장에 담으면 글씨가 작아져 실시간 모델이 옆 버튼을 누른다(실측 10번 중 2번).
type Shot struct {
	Image []byte
	Mime  string
	// Display는 1부터 센 모니터 번호다. 나눌 수 없는 환경이면 전체 화면이고 Displays가 1이다.
	Display, Displays int

	x0, y0, dx, dy float64
}

// ToDesktop은 사진 안의 0..999 좌표를 다른 도구가 쓰는 데스크톱 전체의 0..999 좌표로 바꾼다.
func (s *Shot) ToDesktop(x, y float64) (float64, float64) {
	x, y = max(0, min(999, x)), max(0, min(999, y))
	return s.x0 + x*s.dx, s.y0 + y*s.dy
}

// pick은 찍을 모니터를 고른다. n이 0이거나 없는 번호면 지금 쓰는 모니터다.
func (s *Screen) pick(n int) int {
	if n >= 1 && n <= len(s.Displays) {
		return n - 1
	}
	for i, d := range s.Displays {
		if d.Focused {
			return i
		}
	}
	return 0
}

func (s *Screen) shotOf(i int) *Shot {
	d := s.Displays[i]
	spanX, spanY := float64(max(1, s.width-1)), float64(max(1, s.height-1))
	return &Shot{
		Display: i + 1, Displays: len(s.Displays),
		x0: float64(d.X-s.minX) / spanX * 999, dx: float64(max(1, d.W-1)) / spanX,
		y0: float64(d.Y-s.minY) / spanY * 999, dy: float64(max(1, d.H-1)) / spanY,
	}
}

// CaptureDisplay는 모니터 하나를 찍는다. display가 0이면 지금 쓰는 모니터다.
func CaptureDisplay(ctx context.Context, display int) (*Shot, error) {
	if scr, err := ReadScreen(ctx); err == nil && len(scr.Displays) > 0 {
		i := scr.pick(display)
		if img, err := captureFastJPEG(ctx, "-o", scr.Displays[i].Name); err == nil {
			shot := scr.shotOf(i)
			shot.Image, shot.Mime = img, "image/jpeg"
			return shot, nil
		}
	}
	img, mime, err := CaptureScreenshotBytes(ctx, "")
	if err != nil {
		return nil, err
	}
	return &Shot{Image: img, Mime: mime, Display: 1, Displays: 1, dx: 1, dy: 1}, nil
}
