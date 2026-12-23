package main

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"strings"

	"golang.org/x/image/draw"
)

func supportsSixel() bool {
	if os.Getenv("CTX_NO_SIXEL") == "1" {
		return false
	}
	term := strings.ToLower(os.Getenv("TERM"))
	return strings.Contains(term, "foot") ||
		strings.Contains(term, "sixel") ||
		strings.Contains(term, "mlterm")
}

// encodeSixel converts src into a Sixel DCS sequence scaled to fit within
// maxPxW x maxPxH pixels using a fast 64-color (4x4x4 RGB) quantized palette.
func encodeSixel(src image.Image, maxPxW, maxPxH int) (string, int, int, bool) {
	b := src.Bounds()
	imgW, imgH := b.Dx(), b.Dy()
	if imgW <= 0 || imgH <= 0 || maxPxW <= 0 || maxPxH <= 0 {
		return "", 0, 0, false
	}

	w, h := imgW, imgH
	if w > maxPxW {
		h = h * maxPxW / w
		w = maxPxW
	}
	if h > maxPxH {
		w = w * maxPxH / h
		h = maxPxH
	}
	if w < 6 {
		w = 6
	}
	if h < 6 {
		h = 6
	}

	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("\x1bPq\"1;1;%d;%d", w, h))

	// 4x4x4 RGB palette (64 colors, indices 0..63)
	used := make([]bool, 64)
	indices := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := dst.At(x, y).RGBA()
			ri := uint8((r >> 8) / 64) // 0..3
			gi := uint8((g >> 8) / 64) // 0..3
			bi := uint8((bl >> 8) / 64) // 0..3
			idx := (ri << 4) | (gi << 2) | bi
			indices[y*w+x] = idx
			used[idx] = true
		}
	}

	for idx := 0; idx < 64; idx++ {
		if !used[idx] {
			continue
		}
		ri := (idx >> 4) & 3
		gi := (idx >> 2) & 3
		bi := idx & 3
		// Map 0..3 -> 0, 33, 66, 100 (Sixel RGB uses 0..100 scale)
		r100 := ri * 33
		g100 := gi * 33
		b100 := bi * 33
		if ri == 3 {
			r100 = 100
		}
		if gi == 3 {
			g100 = 100
		}
		if bi == 3 {
			b100 = 100
		}
		sb.WriteString(fmt.Sprintf("#%d;2;%d;%d;%d", idx, r100, g100, b100))
	}

	rowBuf := make([]byte, w)
	for bandY := 0; bandY < h; bandY += 6 {
		firstColor := true
		for idx := 0; idx < 64; idx++ {
			if !used[idx] {
				continue
			}
			hasPixel := false
			target := uint8(idx)
			for x := 0; x < w; x++ {
				var mask byte
				for dy := 0; dy < 6 && bandY+dy < h; dy++ {
					if indices[(bandY+dy)*w+x] == target {
						mask |= 1 << uint(dy)
					}
				}
				if mask != 0 {
					hasPixel = true
				}
				rowBuf[x] = mask + 63
			}
			if !hasPixel {
				continue
			}
			if !firstColor {
				sb.WriteByte('$')
			}
			firstColor = false
			sb.WriteString(fmt.Sprintf("#%d", idx))
			writeSixelRLE(&sb, rowBuf)
		}
		if bandY+6 < h {
			sb.WriteByte('-')
		}
	}

	sb.WriteString("\x1b\\")
	return sb.String(), w, h, true
}

func writeSixelRLE(sb *strings.Builder, row []byte) {
	i := 0
	n := len(row)
	for i < n {
		c := row[i]
		j := i + 1
		for j < n && row[j] == c {
			j++
		}
		count := j - i
		if count >= 4 {
			sb.WriteString(fmt.Sprintf("!%d%c", count, c))
		} else {
			for k := 0; k < count; k++ {
				sb.WriteByte(c)
			}
		}
		i = j
	}
}

func renderSixelFile(path string, maxPxW, maxPxH int) (string, int, int, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, 0, false
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return "", 0, 0, false
	}
	b := src.Bounds()
	seq, _, _, ok := encodeSixel(src, maxPxW, maxPxH)
	if !ok {
		return "", 0, 0, false
	}
	return seq, b.Dx(), b.Dy(), true
}

func renderSixelBytes(raw []byte, maxPxW, maxPxH int) (string, int, int, bool) {
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, false
	}
	b := src.Bounds()
	seq, _, _, ok := encodeSixel(src, maxPxW, maxPxH)
	if !ok {
		return "", 0, 0, false
	}
	return seq, b.Dx(), b.Dy(), true
}
