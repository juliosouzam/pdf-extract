package pdfimage

import (
	"image"
	"image/color"
	"math"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

func TestNewPlacementSupportsOrthogonalTransforms(t *testing.T) {
	cases := []struct {
		name   string
		matrix [6]float64
		width  int
		height int
	}{
		{"identity", [6]float64{4, 0, 0, 3, 0, 0}, 4, 3},
		{"quarter-clockwise", [6]float64{0, 3, -4, 0, 4, 0}, 3, 4},
		{"half-turn", [6]float64{-4, 0, 0, -3, 4, 3}, 4, 3},
		{"quarter-counter-clockwise", [6]float64{0, -3, 4, 0, 0, 3}, 3, 4},
		{"horizontal-flip", [6]float64{-4, 0, 0, 3, 4, 0}, 4, 3},
		{"vertical-flip", [6]float64{4, 0, 0, -3, 0, 3}, 4, 3},
		{"quarter-with-horizontal-flip", [6]float64{0, 3, 4, 0, 0, 0}, 3, 4},
		{"quarter-with-vertical-flip", [6]float64{0, -3, -4, 0, 4, 3}, 3, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := newPlacement(4, 3, tc.matrix, nil)
			if err != nil {
				t.Fatal(err)
			}
			if p.width != tc.width || p.height != tc.height {
				t.Fatalf("dimensions %dx%d, want %dx%d", p.width, p.height, tc.width, tc.height)
			}
			out, err := p.render(testImage(4, 3))
			if err != nil {
				t.Fatal(err)
			}
			if out.Bounds().Dx() != tc.width || out.Bounds().Dy() != tc.height {
				t.Fatalf("render bounds %v", out.Bounds())
			}
		})
	}
}

func TestPlacementFractionalCropMatchesRenderedDimensions(t *testing.T) {
	visible := []document.Point{{X: .25, Y: .5}, {X: 3.75, Y: .5}, {X: 3.75, Y: 2.5}, {X: .25, Y: 2.5}}
	p, err := newPlacement(4, 3, [6]float64{4, 0, 0, 3, 0, 0}, visible)
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.render(testImage(4, 3))
	if err != nil {
		t.Fatal(err)
	}
	if p.width != out.Bounds().Dx() || p.height != out.Bounds().Dy() || p.width != 4 || p.height != 2 {
		t.Fatalf("placement %dx%d, output %v", p.width, p.height, out.Bounds())
	}
}

func TestPlacementPolygonClearsAllHiddenChannels(t *testing.T) {
	visible := []document.Point{{X: 0, Y: 0}, {X: 4, Y: 0}, {X: 0, Y: 3}}
	p, err := newPlacement(4, 3, [6]float64{4, 0, 0, 3, 0, 0}, visible)
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.render(testImage(4, 3))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, a := out.At(out.Bounds().Max.X-1, out.Bounds().Max.Y-1).RGBA()
	if r != 0 || g != 0 || b != 0 || a != 0 {
		t.Fatalf("hidden pixel channels = %d,%d,%d,%d", r, g, b, a)
	}
}

func TestPlacementRendersArbitraryRotationAndClonesPolygon(t *testing.T) {
	angle := math.Pi / 4
	rotated, err := newPlacement(4, 4, [6]float64{math.Cos(angle), math.Sin(angle), -math.Sin(angle), math.Cos(angle), 0, 0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := rotated.render(testImage(4, 4))
	if err != nil || out.Bounds().Dx() != 6 || out.Bounds().Dy() != 6 {
		t.Fatalf("rotated output %v, %v", out, err)
	}
	if _, _, _, a := out.At(0, 0).RGBA(); a != 0 {
		t.Fatal("outside rotated footprint must be transparent")
	}
	visible := []document.Point{{X: 0, Y: 0}, {X: 4, Y: 0}, {X: 4, Y: 3}}
	p, err := newPlacement(4, 3, [6]float64{4, 0, 0, 3, 0, 0}, visible)
	if err != nil {
		t.Fatal(err)
	}
	visible[0].X = 99
	if p.visible[0].X == 99 {
		t.Fatal("placement retained caller polygon")
	}
}

func testImage(width, height int) image.Image {
	out := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			out.SetNRGBA(x, y, color.NRGBA{R: uint8(10 + x), G: uint8(20 + y), B: 30, A: 255})
		}
	}
	return out
}
