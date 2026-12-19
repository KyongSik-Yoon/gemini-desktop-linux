package cua

import (
	"bytes"
	"fmt"
	"image/color"
	"testing"
)

func TestShrinkPPM(t *testing.T) {
	const w, h = 8, 4
	raw := []byte(fmt.Sprintf("P6\n%d %d\n255\n", w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				raw = append(raw, 200, 10, 0)
			} else {
				raw = append(raw, 0, 10, 200)
			}
		}
	}
	for maxWidth, want := range map[int][2]int{8: {8, 4}, 5: {8, 4}, 4: {4, 2}} {
		img, err := shrinkPPM(raw, maxWidth)
		if err != nil {
			t.Fatal(err)
		}
		size := img.Rect.Size()
		if size.X != want[0] || size.Y != want[1] {
			t.Fatalf("maxWidth=%d: 크기 %v, 기대 %v", maxWidth, size, want)
		}
		if l, r := img.RGBAAt(0, 0), img.RGBAAt(size.X-1, size.Y-1); l != (color.RGBA{200, 10, 0, 255}) || r != (color.RGBA{0, 10, 200, 255}) {
			t.Fatalf("maxWidth=%d: 색이 달라짐 %v %v", maxWidth, l, r)
		}
	}
	for _, bad := range [][]byte{nil, []byte("P5\n1 1\n255\nx"), raw[:len(raw)-1], bytes.Repeat([]byte("9"), 80)} {
		if _, err := shrinkPPM(bad, 8); err == nil {
			t.Fatal("깨진 사진은 거절해야 함")
		}
	}
}
