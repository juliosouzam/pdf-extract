package pdfimage

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

func TestDecodePackedRowsWithPadding(t *testing.T) {
	// Five four-bit samples occupy three bytes per row. The final nibble is
	// padding and must not become a sixth sample or bleed into the next row.
	spec := rasterSpec{width: 5, height: 2, bits: 4, components: 1}
	data := []byte{0x01, 0x23, 0x40, 0xfe, 0xdc, 0xa0}
	img, err := spec.decodePixels(data, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []uint8{0, 17, 34, 51, 68, 255, 238, 221, 204, 170}
	for i, value := range want {
		got := img.Pix[i*4]
		if got != value || img.Pix[i*4+1] != value || img.Pix[i*4+2] != value || img.Pix[i*4+3] != 255 {
			t.Fatalf("pixel %d = %v, want gray %d", i, img.Pix[i*4:i*4+4], value)
		}
	}
}

func TestDecodeCMYKIntermediateAndRGB(t *testing.T) {
	cmyk := rasterSpec{width: 1, height: 1, bits: 8, components: 4}
	img, err := cmyk.decodePixels([]byte{128, 64, 32, 16}, false)
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, a := img.At(0, 0).RGBA()
	expectedR, expectedG, expectedB := color.CMYKToRGB(128, 64, 32, 16)
	if uint8(r>>8) != expectedR || uint8(g>>8) != expectedG || uint8(b>>8) != expectedB || a != 0xffff {
		t.Fatalf("CMYK = %#x %#x %#x %#x, want %#x %#x %#x %#x", r, g, b, a, uint32(expectedR)<<8, uint32(expectedG)<<8, uint32(expectedB)<<8, 0xffff)
	}
	rgb := rasterSpec{width: 1, height: 1, bits: 8, components: 3}
	img, err = rgb.decodePixels([]byte{12, 34, 56}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.NRGBAAt(0, 0); got != (color.NRGBA{R: 12, G: 34, B: 56, A: 255}) {
		t.Fatalf("RGB = %+v", got)
	}
}

func TestDecodeIndexedPaletteAppliesInvertedDecode(t *testing.T) {
	spec := rasterSpec{
		width: 4, height: 1, bits: 2, components: 1,
		palette: []color.NRGBA{
			{R: 10, A: 255}, {G: 20, A: 255}, {B: 30, A: 255}, {R: 40, G: 50, B: 60, A: 255},
		},
		decode: []float64{1, 0},
	}
	img, err := spec.decodePixels([]byte{0x1b}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []color.NRGBA{spec.palette[1], spec.palette[1], spec.palette[0], spec.palette[0]}
	for x, expected := range want {
		if got := img.NRGBAAt(x, 0); got != expected {
			t.Fatalf("pixel %d = %+v, want %+v", x, got, expected)
		}
	}
}

func TestDecodeColorKeyClearsRGBAndAlpha(t *testing.T) {
	spec := rasterSpec{width: 2, height: 1, bits: 8, components: 1, colorKey: []int{0, 0}}
	img, err := spec.decodePixels([]byte{0, 255}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.NRGBAAt(0, 0); got != (color.NRGBA{}) {
		t.Fatalf("keyed pixel = %+v, want transparent zero", got)
	}
	if got := img.NRGBAAt(1, 0); got != (color.NRGBA{R: 255, G: 255, B: 255, A: 255}) {
		t.Fatalf("opaque pixel = %+v", got)
	}
}

func TestDecodeJPEGRGBAppliesAllThreeDecodePairs(t *testing.T) {
	source := image.NewRGBA(image.Rect(0, 0, 2, 1))
	source.SetRGBA(0, 0, color.RGBA{R: 240, G: 20, B: 10, A: 255})
	source.SetRGBA(1, 0, color.RGBA{R: 20, G: 220, B: 40, A: 255})
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, source, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	spec := rasterSpec{width: 2, height: 1, bits: 8, components: 3, decode: []float64{1, 0, 1, 0, 1, 0}}
	img, err := spec.decodePixels(encoded.Bytes(), true)
	if err != nil {
		t.Fatal(err)
	}
	first, second := img.NRGBAAt(0, 0), img.NRGBAAt(1, 0)
	if first.R < 120 || first.G < 120 || first.B < 220 || first.R == first.G || first.G == first.B {
		t.Fatalf("first JPEG pixel = %+v, expected all channels inverted", first)
	}
	if second.R > 130 || second.G > 140 || second.B < 170 || second.R == second.G || second.G == second.B {
		t.Fatalf("second JPEG pixel = %+v, expected all channels inverted", second)
	}
}

func TestDecodeJPEGRGBRejectsCMYKDictionary(t *testing.T) {
	source := image.NewCMYK(image.Rect(0, 0, 1, 1))
	source.Set(0, 0, color.CMYK{C: 80, M: 40, Y: 20, K: 30})
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, source, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	spec := rasterSpec{width: 1, height: 1, bits: 8, components: 4}
	if _, err := spec.decodePixels(encoded.Bytes(), true); err == nil {
		t.Fatal("accepted an RGB JPEG as a CMYK PDF image")
	}
}

func TestDecodePixelsRejectsWrongSampleLength(t *testing.T) {
	spec := rasterSpec{width: 3, height: 2, bits: 8, components: 3}
	if _, err := spec.decodePixels(make([]byte, 17), false); err == nil {
		t.Fatal("accepted truncated RGB samples")
	}
}
