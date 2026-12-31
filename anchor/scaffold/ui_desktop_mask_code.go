package scaffold

const uiDesktopMaskGo = `package anchor

import (
	"errors"
	"image"
)

type DesktopZWindow struct {
	Handle  uint64
	Allowed bool
	Rect    DesktopRect
}

type DesktopMaskStats struct {
	AllowedPixels int
	MaskedPixels  int
	TotalPixels   int
}

func (s DesktopMaskStats) MaskedRatio() float64 {
	if s.TotalPixels <= 0 {
		return 0
	}
	return float64(s.MaskedPixels) / float64(s.TotalPixels)
}

func desktopAllowedMask(width, height int, origin DesktopRect, windows []DesktopZWindow) []bool {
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

func desktopMaskMosaic(img *image.RGBA, allowed []bool, block int) (*image.RGBA, DesktopMaskStats) {
	b := img.Bounds()
	width := b.Dx()
	height := b.Dy()
	if block < DesktopMinMaskStrength {
		block = DesktopMinMaskStrength
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	copy(out.Pix, img.Pix)
	for by := 0; by < height; by += block {
		yEnd := desktopMinInt(by+block, height)
		for bx := 0; bx < width; bx += block {
			desktopMosaicBlock(img, out, allowed, width, bx, by, desktopMinInt(bx+block, width), yEnd)
		}
	}
	stats := desktopCountMask(allowed)
	return out, stats
}

func desktopMosaicBlock(img, out *image.RGBA, allowed []bool, width, x0, y0, x1, y1 int) {
	masked, sumR, sumG, sumB := 0, 0, 0, 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if allowed[y*width+x] {
				continue
			}
			off := y*img.Stride + x*4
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

func desktopAllowedBounds(width, height int, allowed []bool) DesktopRect {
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
		return DesktopRect{}
	}
	return DesktopRect{X: minX, Y: minY, W: maxX - minX + 1, H: maxY - minY + 1}
}

func desktopCropAllowed(img *image.RGBA, allowed []bool, bounds DesktopRect) (*image.RGBA, error) {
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

func desktopDownscale(img *image.RGBA, maxDim int) *image.RGBA {
	b := img.Bounds()
	width, height := b.Dx(), b.Dy()
	if maxDim <= 0 || (width <= maxDim && height <= maxDim) {
		return img
	}
	scale := float64(maxDim) / float64(desktopMaxInt(width, height))
	newW := desktopMaxInt(1, int(float64(width)*scale))
	newH := desktopMaxInt(1, int(float64(height)*scale))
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

func desktopMinInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func desktopMaxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func desktopCountMask(allowed []bool) DesktopMaskStats {
	stats := DesktopMaskStats{TotalPixels: len(allowed)}
	for _, ok := range allowed {
		if ok {
			stats.AllowedPixels++
		} else {
			stats.MaskedPixels++
		}
	}
	return stats
}

func desktopDisplayMask(width, height int, origin DesktopRect, displays []DesktopRect) []bool {
	mask := make([]bool, width*height)
	for _, d := range displays {
		r := d.Intersect(origin)
		if r.Empty() {
			continue
		}
		x0 := r.X - origin.X
		y0 := r.Y - origin.Y
		for y := 0; y < r.H; y++ {
			row := (y0 + y) * width
			for x := 0; x < r.W; x++ {
				mask[row+x0+x] = true
			}
		}
	}
	return mask
}

func desktopAndMask(a, b []bool) []bool {
	out := make([]bool, len(a))
	for i := range a {
		out[i] = a[i] && i < len(b) && b[i]
	}
	return out
}

func desktopRectIntersectsAny(r DesktopRect, list []DesktopRect) bool {
	for _, item := range list {
		if !r.Intersect(item).Empty() {
			return true
		}
	}
	return false
}
`

const uiDesktopArgsGo = `package anchor

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

type desktopWindowListArgs struct {
	Limit int {{BT}}json:"limit,omitempty"{{BT}}
}

type desktopProcessListArgs struct {
	Limit int {{BT}}json:"limit,omitempty"{{BT}}
}

type desktopScreenshotArgs struct {
	WindowID string {{BT}}json:"window_id,omitempty"{{BT}}
	Display  int    {{BT}}json:"display,omitempty"{{BT}}
	Format   string {{BT}}json:"format,omitempty"{{BT}}
	Scale    int    {{BT}}json:"scale,omitempty"{{BT}}
}

func desktopDecodeStrictArgs(raw map[string]any, out any) error {
	if raw == nil {
		raw = map[string]any{}
	}
	buf, err := json.Marshal(raw)
	if err != nil {
		return desktopErr(DesktopReasonInvalidParams, "arguments are not JSON encodable")
	}
	dec := json.NewDecoder(bytes.NewReader(buf))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return desktopErr(DesktopReasonInvalidParams, DesktopTruncateTitle(err.Error(), 160))
	}
	return nil
}

func desktopParseWindowListArgs(raw map[string]any) (desktopWindowListArgs, error) {
	var a desktopWindowListArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return a, err
	}
	if a.Limit < 0 {
		return a, desktopErr(DesktopReasonInvalidParams, "limit must be >= 0")
	}
	return a, nil
}

func desktopParseProcessListArgs(raw map[string]any) (desktopProcessListArgs, error) {
	var a desktopProcessListArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return a, err
	}
	if a.Limit < 0 {
		return a, desktopErr(DesktopReasonInvalidParams, "limit must be >= 0")
	}
	return a, nil
}

func desktopParseScreenshotArgs(raw map[string]any) (desktopScreenshotArgs, error) {
	var a desktopScreenshotArgs
	if err := desktopDecodeStrictArgs(raw, &a); err != nil {
		return a, err
	}
	if a.WindowID != "" {
		if _, err := DesktopParseWindowID(a.WindowID); err != nil {
			return a, desktopErr(DesktopReasonInvalidParams, err.Error())
		}
	}
	if a.Display < 0 || a.Display > 16 {
		return a, desktopErr(DesktopReasonInvalidParams, "display must be 1..16")
	}
	if a.Scale == 0 {
		a.Scale = 1
	}
	if a.Scale < 1 || a.Scale > 4 {
		return a, desktopErr(DesktopReasonInvalidParams, "scale must be 1..4")
	}
	if a.Format == "" {
		a.Format = "png"
	}
	if !strings.EqualFold(a.Format, "png") {
		return a, desktopErr(DesktopReasonInvalidParams, "format must be png")
	}
	a.Format = "png"
	return a, nil
}

var desktopErrNoWindow = errors.New("window not found")
`
