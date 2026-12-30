package desktop

import (
	"image"
	"image/color"
	"testing"
)

func fillPattern(img *image.RGBA) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.RGBA{R: uint8((x * 7) % 256), G: uint8((y * 11) % 256), B: uint8((x + y) % 256), A: 255}
			img.SetRGBA(x, y, c)
		}
	}
}

func TestAllowedMaskZOrderAndCoverage(t *testing.T) {
	origin := Rect{0, 0, 96, 64}
	windows := []ZWindow{
		{Handle: 2, Allowed: false, Rect: Rect{32, 16, 40, 24}},
		{Handle: 1, Allowed: true, Rect: Rect{8, 8, 48, 32}},
		{Handle: 3, Allowed: false, Rect: Rect{0, 0, 96, 64}},
	}
	mask := AllowedMask(96, 64, origin, windows)
	at := func(x, y int) bool { return mask[y*96+x] }
	if !at(10, 10) {
		t.Fatal("allowed window pixel must be visible")
	}
	if at(40, 24) {
		t.Fatal("overlay region must be masked even inside allowed window")
	}
	if at(90, 60) {
		t.Fatal("desktop background must be masked")
	}
	stats := countMask(mask)
	if stats.AllowedPixels == 0 || stats.AllowedPixels >= stats.TotalPixels {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestMaskMosaicDestroysMaskedDetailAndKeepsAllowedPixels(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 96, 64))
	fillPattern(img)
	origin := Rect{0, 0, 96, 64}
	windows := []ZWindow{
		{Handle: 2, Allowed: false, Rect: Rect{32, 16, 40, 24}},
		{Handle: 1, Allowed: true, Rect: Rect{8, 8, 48, 32}},
		{Handle: 3, Allowed: false, Rect: Rect{0, 0, 96, 64}},
	}
	allowed := AllowedMask(96, 64, origin, windows)
	masked, stats := MaskMosaic(img, allowed, 16)
	if stats.MaskedPixels+stats.AllowedPixels != 96*64 {
		t.Fatalf("stats mismatch: %+v", stats)
	}
	for y := 0; y < 64; y++ {
		for x := 0; x < 96; x++ {
			so := img.PixOffset(x, y)
			mo := masked.PixOffset(x, y)
			if allowed[y*96+x] {
				if masked.Pix[mo] != img.Pix[so] || masked.Pix[mo+1] != img.Pix[so+1] || masked.Pix[mo+2] != img.Pix[so+2] {
					t.Fatalf("allowed pixel changed at %d,%d", x, y)
				}
			}
		}
	}
	for by := 0; by < 64; by += 16 {
		for bx := 0; bx < 96; bx += 16 {
			var first [3]byte
			seen := false
			for y := by; y < by+16 && y < 64; y++ {
				for x := bx; x < bx+16 && x < 96; x++ {
					if allowed[y*96+x] {
						continue
					}
					o := masked.PixOffset(x, y)
					cur := [3]byte{masked.Pix[o], masked.Pix[o+1], masked.Pix[o+2]}
					if !seen {
						first = cur
						seen = true
					} else if cur != first {
						t.Fatalf("masked block (%d,%d) not uniform: %v vs %v", bx, by, cur, first)
					}
				}
			}
		}
	}
	changed := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] != masked.Pix[i] || img.Pix[i+1] != masked.Pix[i+1] || img.Pix[i+2] != masked.Pix[i+2] {
			changed++
		}
	}
	if changed == 0 {
		t.Fatal("mosaic must alter masked pixels")
	}
}

func TestCropAllowedAndDownscale(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 96, 64))
	fillPattern(img)
	origin := Rect{0, 0, 96, 64}
	windows := []ZWindow{
		{Handle: 2, Allowed: false, Rect: Rect{32, 16, 40, 24}},
		{Handle: 1, Allowed: true, Rect: Rect{8, 8, 48, 32}},
	}
	allowed := AllowedMask(96, 64, origin, windows)
	bounds := AllowedBounds(96, 64, allowed)
	if bounds != (Rect{8, 8, 48, 32}) {
		t.Fatalf("bounds: %+v", bounds)
	}
	cropped, err := CropAllowed(img, allowed, bounds)
	if err != nil {
		t.Fatal(err)
	}
	if cropped.Bounds().Dx() != 48 || cropped.Bounds().Dy() != 32 {
		t.Fatalf("crop dims: %v", cropped.Bounds())
	}
	o := cropped.PixOffset(32-8, 16-8)
	if cropped.Pix[o] != 0 || cropped.Pix[o+1] != 0 || cropped.Pix[o+2] != 0 || cropped.Pix[o+3] != 255 {
		t.Fatalf("masked pixel inside crop must be black: %v", cropped.Pix[o:o+4])
	}
	small := Downscale(img, 48)
	if small.Bounds().Dx() != 48 || small.Bounds().Dy() != 32 {
		t.Fatalf("downscale dims: %v", small.Bounds())
	}
	empty := AllowedBounds(96, 64, make([]bool, 96*64))
	if !empty.Empty() {
		t.Fatal("empty mask bounds must be empty")
	}
}
