package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"math"
)

type gauge struct {
	Percent int
	Alert   bool
}

func (s *trayState) gauge(now int64) gauge {
	scope := s.Options.Scope
	if scope == "split" || scope == "platforms" {
		scope = ""
	}
	f, _ := s.totals(now, scope)
	pct := -1
	if f.N > 0 {
		pct = int(math.Round(f.Sum / float64(f.N)))
	}
	return gauge{pct, s.cardFlag || s.weekFlag() || s.Message != ""}
}

// Render at 3x with a transparent background. AppKit supplies the color
// for normal, selected, light and dark menu bars using a template image.
func (g gauge) icon() string {
	const n = 54
	im := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			a := 0
			for sy := 0; sy < 3; sy++ {
				for sx := 0; sx < 3; sx++ {
					dx := (float64(3*x+sx)+.5)/9 - 8.35
					dy := (float64(3*y+sy)+.5)/9 - 8.35
					r := math.Hypot(dx, dy)
					angle := math.Atan2(dx, -dy) / (2 * math.Pi)
					if angle < 0 {
						angle++
					}
					alpha := 0
					if r >= 4.92 && r <= 7.35 {
						alpha = 76
						if g.Percent < 0 || angle*100 < float64(g.Percent) {
							alpha = 255
						}
					}
					if math.Abs(dx-dy) < 1.62 && dx+dy >= 4.9 && dx+dy < 15.4 {
						alpha = 255
					}
					if g.Alert {
						dot := math.Hypot(dx-6.65, dy+5.6)
						if dot <= 3.05 {
							alpha = 0
						}
						if dot <= 1.95 {
							alpha = 255
						}
					}
					a += alpha
				}
			}
			im.SetNRGBA(x, y, color.NRGBA{A: uint8(a / 9)})
		}
	}
	var b bytes.Buffer
	if png.Encode(&b, im) != nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}
