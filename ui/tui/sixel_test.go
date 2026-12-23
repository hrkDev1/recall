package main

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestEncodeSixel(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 20, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 20; x++ {
			img.Set(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}
	seq, w, h, ok := encodeSixel(img, 100, 60)
	if !ok || w != 20 || h != 12 {
		t.Fatalf("unexpected encodeSixel result: ok=%v w=%d h=%d", ok, w, h)
	}
	if !strings.HasPrefix(seq, "\x1bPq") || !strings.HasSuffix(seq, "\x1b\\") {
		t.Fatalf("invalid sixel framing: %q", seq[:min(20, len(seq))])
	}
}
