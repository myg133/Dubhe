package desktop

import (
	"errors"
	"image"
)

type ZWindow struct {
	Handle  uint64
	Allowed bool
	Rect    Rect
}

type MaskStats struct {
	AllowedPixels int
	MaskedPixels  int
	TotalPixels   int
}

func (s MaskStats) MaskedRatio() float64 {
	if s.TotalPixels <= 0 {
		return 0
	}
	return float64(s.MaskedPixels) / float64(s.TotalPixels)
}

func AllowedMask(width, height int, origin Rect, windows []ZWindow) []bool {
	mask := make([]bool, width*height)
	assigned := make([]bool, width*height)
	for _, w := range windows {
		r := w.Rect.Intersect(origin)
		if r.Empty() {
			continue
		}
		x0 := r.X - origin.X
		y0 := r.Y - origin.Y
		for y := 0; y < r.H; y++ {
			row := (y0 + y) * width
			for x := 0; x < r.W; x++ {
				idx := row + x0 + x
				if assigned[idx] {
					continue
				}
				assigned[idx] = true
				if w.Allowed {
					mask[idx] = true
				}
			}
		}
	}
	return mask
}

func MaskMosaic(img *image.RGBA, allowed []bool, block int) (*image.RGBA, MaskStats) {
	b := img.Bounds()
	width := b.Dx()
	height := b.Dy()
	if block < MinMaskStrength {
		block = MinMaskStrength
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	copy(out.Pix, img.Pix)
	for by := 0; by < height; by += block {
		yEnd := minInt(by+block, height)
		for bx := 0; bx < width; bx += block {
			mosaicBlock(img, out, allowed, width, bx, by, minInt(bx+block, width), yEnd)
		}
	}
	stats := countMask(allowed)
	return out, stats
}

func mosaicBlock(img, out *image.RGBA, allowed []bool, width, x0, y0, x1, y1 int) {
	masked, sumR, sumG, sumB := 0, 0, 0, 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if allowed[y*width+x] {
				continue
			}
			off := y*out.Stride + x*4
			sumR += int(img.Pix[off])
			sumG += int(img.Pix[off+1])
			sumB += int(img.Pix[off+2])
			masked++
		}
	}
	if masked == 0 {
		return
	}
	avgR, avgG, avgB := uint8(sumR/masked), uint8(sumG/masked), uint8(sumB/masked)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if allowed[y*width+x] {
				continue
			}
			off := y*out.Stride + x*4
			out.Pix[off] = avgR
			out.Pix[off+1] = avgG
			out.Pix[off+2] = avgB
			out.Pix[off+3] = 255
		}
	}
}

func AllowedBounds(width, height int, allowed []bool) Rect {
	minX, minY := width, height
	maxX, maxY := -1, -1
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if !allowed[y*width+x] {
				continue
			}
			if x < minX {
				minX = x
			}
			if y < minY {
				minY = y
			}
			if x > maxX {
				maxX = x
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if maxX < minX || maxY < minY {
		return Rect{}
	}
	return Rect{X: minX, Y: minY, W: maxX - minX + 1, H: maxY - minY + 1}
}

func CropAllowed(img *image.RGBA, allowed []bool, bounds Rect) (*image.RGBA, error) {
	if bounds.Empty() {
		return nil, errors.New("no allowed pixels")
	}
	width := img.Bounds().Dx()
	out := image.NewRGBA(image.Rect(0, 0, bounds.W, bounds.H))
	for y := 0; y < bounds.H; y++ {
		for x := 0; x < bounds.W; x++ {
			srcIdx := (bounds.Y+y)*width + bounds.X + x
			off := y*out.Stride + x*4
			if allowed[srcIdx] {
				srcOff := (bounds.Y+y)*img.Stride + (bounds.X+x)*4
				copy(out.Pix[off:off+4], img.Pix[srcOff:srcOff+4])
			} else {
				out.Pix[off+3] = 255
			}
		}
	}
	return out, nil
}

func Downscale(img *image.RGBA, maxDim int) *image.RGBA {
	b := img.Bounds()
	width, height := b.Dx(), b.Dy()
	if maxDim <= 0 || (width <= maxDim && height <= maxDim) {
		return img
	}
	scale := float64(maxDim) / float64(maxInt(width, height))
	newW := maxInt(1, int(float64(width)*scale))
	newH := maxInt(1, int(float64(height)*scale))
	out := image.NewRGBA(image.Rect(0, 0, newW, newH))
	for y := 0; y < newH; y++ {
		sy := y * height / newH
		for x := 0; x < newW; x++ {
			sx := x * width / newW
			src := (b.Min.Y+sy)*img.Stride + (b.Min.X+sx)*4
			dst := y*out.Stride + x*4
			copy(out.Pix[dst:dst+4], img.Pix[src:src+4])
		}
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
