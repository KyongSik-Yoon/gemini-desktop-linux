package cua

import (
	"math"
	"testing"
)

func TestShotCoordinatesReachTheSamePixel(t *testing.T) {
	on := `"dpmsStatus":true`
	mons := []byte(`[{"name":"A","x":4096,"y":360,"width":4096,"height":2304,"scale":2,"focused":true,` + on + `},
		{"name":"B","x":1536,"y":0,"width":3840,"height":2160,"scale":1.5,` + on + `},
		{"name":"C","x":0,"y":0,"width":100,"height":100,"scale":1,"dpmsStatus":false}]`)
	scr, err := parseScreen(mons, []byte(`[]`))
	if err != nil || len(scr.Displays) != 2 {
		t.Fatalf("켜진 모니터 2대여야 함: %v %+v", err, scr)
	}
	if scr.pick(0) != 0 || scr.pick(2) != 1 || scr.pick(9) != 0 {
		t.Fatal("모니터 고르기가 다름")
	}
	for i, d := range scr.Displays {
		shot := scr.shotOf(i)
		for _, p := range [][2]float64{{0, 0}, {999, 999}, {500, 250}, {-5, 2000}} {
			nx, ny := shot.ToDesktop(p[0], p[1])
			// norm_to_abs 와 같은 식
			gotX := float64(scr.minX) + math.RoundToEven(nx/999*float64(scr.width-1))
			gotY := float64(scr.minY) + math.RoundToEven(ny/999*float64(scr.height-1))
			in := func(v float64) float64 { return max(0, min(999, v)) / 999 }
			wantX, wantY := float64(d.X)+in(p[0])*float64(d.W-1), float64(d.Y)+in(p[1])*float64(d.H-1)
			if math.Abs(gotX-wantX) > 0.51 || math.Abs(gotY-wantY) > 0.51 {
				t.Fatalf("%s %v: (%v,%v) 기대 (%v,%v)", d.Name, p, gotX, gotY, wantX, wantY)
			}
		}
	}
}
