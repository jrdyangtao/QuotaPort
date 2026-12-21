package main

import "structs"

// These are the by-value AppKit arguments passed to objc_msgSend. On Apple
// Silicon CGRect is a homogeneous aggregate of four doubles (d0 through d3).
// purego 0.11.3 treats {X, Y float64; Size size} as an indirect argument,
// shifting the style mask or WKWebViewConfiguration into the wrong register.
type rect struct {
	_          structs.HostLayout
	X, Y, W, H float64
}

type size struct {
	_    structs.HostLayout
	W, H float64
}

func initialFrame() rect { return rect{W: 1170, H: 744} }

// WebKit measures its natural content in points. Leave space for the
// popover arrow and window margins below the active display's menu bar.
const (
	panelWidth  = 380
	quotaHeight = 600
)

func panelHeight(measured int, available float64) int {
	height := quotaHeight
	if measured >= 200 {
		height = measured
	}
	if available >= 240 && available <= 32768 {
		return min(height, int(available)-36)
	}
	return min(height, quotaHeight)
}
