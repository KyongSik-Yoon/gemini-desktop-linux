package cua

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"time"
)

// 모델에 보내는 사진의 폭이 이보다 크게 남으면 정수배로 줄인다.
const maxShotWidth = 3840

var errBadPPM = errors.New("화면 사진(PPM) 형식이 예상과 다릅니다")

// captureFastJPEG는 압축하지 않은 화면을 받아 바로 JPEG로 만든다.
// 큰 화면에서 PNG로 찍고 다시 푸는 데 걸리던 시간(모니터 2대에서 2.6초)을 없앤다.
// grimArgs로 찍을 모니터를 고를 수 있다.
func captureFastJPEG(ctx context.Context, grimArgs ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := screenCommand(cctx, "grim", append(grimArgs, "-t", "ppm", "-")...).Output()
	if err != nil {
		return nil, err
	}
	img, err := shrinkPPM(raw, maxShotWidth)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// shrinkPPM은 P6 사진을 읽으면서 폭이 maxWidth의 두 배 이상이면 칸 평균으로 줄인다.
func shrinkPPM(raw []byte, maxWidth int) (*image.RGBA, error) {
	var w, h, depth int
	if n, err := fmt.Sscanf(string(raw[:min(len(raw), 64)]), "P6\n%d %d\n%d\n", &w, &h, &depth); n != 3 || err != nil {
		return nil, errBadPPM
	}
	head := len(fmt.Sprintf("P6\n%d %d\n%d\n", w, h, depth))
	if w <= 0 || h <= 0 || depth != 255 || len(raw)-head != w*h*3 {
		return nil, errBadPPM
	}
	pix := raw[head:]
	k := max(1, w/maxWidth)
	dst := image.NewRGBA(image.Rect(0, 0, max(1, w/k), max(1, h/k)))
	k = min(k, h)
	area := k * k
	for y := 0; y < dst.Rect.Dy(); y++ {
		row := dst.Pix[y*dst.Stride:]
		for x := 0; x < dst.Rect.Dx(); x++ {
			var r, g, b int
			for dy := 0; dy < k; dy++ {
				i := ((y*k+dy)*w + x*k) * 3
				for dx := 0; dx < k; dx++ {
					r, g, b = r+int(pix[i]), g+int(pix[i+1]), b+int(pix[i+2])
					i += 3
				}
			}
			p := row[x*4 : x*4+4]
			p[0], p[1], p[2], p[3] = uint8(r/area), uint8(g/area), uint8(b/area), 255
		}
	}
	return dst, nil
}
