package pdfimage

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func fixtureExporter(t *testing.T, budget int64) *Exporter {
	t.Helper()
	raw, err := pdfraw.Open(testfixture.PDF(t, "06-somente-imagem.pdf"), pdfraw.Options{MaxDecodedBytes: budget})
	if err != nil {
		t.Fatal(err)
	}
	return NewExporter(raw)
}

func sampleStream(w, h int, space string, data []byte) *pdfraw.Stream {
	return &pdfraw.Stream{Dict: pdfraw.Dict{"Width": float64(w), "Height": float64(h), "BitsPerComponent": 8.0, "ColorSpace": pdfraw.Name(space)}, Data: data}
}

func fullImage(e *Exporter, st *pdfraw.Stream, res pdfraw.Dict) document.Image {
	return e.Image(st, res, "p1-i1", [6]float64{10, 0, 0, 10, 0, 0}, []document.Point{{}, {X: 10}, {X: 10, Y: 10}, {Y: 10}})
}

func readPNG(t *testing.T, item document.Image) image.Image {
	t.Helper()
	r, err := item.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	im, err := png.Decode(r)
	if err != nil {
		t.Fatal(err)
	}
	return im
}

func TestSoftMaskExportsStraightAlphaAndColour(t *testing.T) {
	e := fixtureExporter(t, 1<<20)
	source := sampleStream(2, 1, "DeviceRGB", []byte{255, 101, 35, 12, 34, 56})
	mask := sampleStream(2, 1, "DeviceGray", []byte{128, 0})
	source.Dict["SMask"] = mask
	img := readPNG(t, fullImage(e, source, nil))
	sourcePixel := color.NRGBAModel.Convert(img.At(0, 0)).(color.NRGBA)
	if sourcePixel.A != 128 || sourcePixel.R != 255 || sourcePixel.G != 101 || sourcePixel.B != 35 {
		t.Fatalf("visible pixel %v", sourcePixel)
	}
	if got := color.NRGBAModel.Convert(img.At(1, 0)).(color.NRGBA); got != (color.NRGBA{}) {
		t.Fatalf("transparent pixel %v", got)
	}
}

func TestNamedIndexedSpaceAndPaletteStream(t *testing.T) {
	e := fixtureExporter(t, 1<<20)
	st := sampleStream(2, 1, "Palette", []byte{0x40})
	st.Dict["BitsPerComponent"] = 1.0
	palette := &pdfraw.Stream{Dict: pdfraw.Dict{}, Data: []byte{1, 2, 3, 40, 50, 60}}
	res := pdfraw.Dict{"ColorSpace": pdfraw.Dict{"Palette": pdfraw.Array{pdfraw.Name("Indexed"), pdfraw.Name("DeviceRGB"), 1.0, palette}}}
	img := readPNG(t, fullImage(e, st, res))
	for x, want := range []color.NRGBA{{R: 1, G: 2, B: 3, A: 255}, {R: 40, G: 50, B: 60, A: 255}} {
		if got := color.NRGBAModel.Convert(img.At(x, 0)).(color.NRGBA); got != want {
			t.Fatalf("pixel %d = %v want %v", x, got, want)
		}
	}
}

func TestUnavailableImageAndConfiguredPixelBudget(t *testing.T) {
	e := fixtureExporter(t, 1<<20)
	source := sampleStream(16, 16, "DeviceRGB", nil)
	source.Dict["Filter"] = pdfraw.Name("JPXDecode")
	item := fullImage(e, source, nil)
	if item.Error == "" || item.Width != 16 {
		t.Fatal(item)
	}
	if _, err := item.Open(); err == nil {
		t.Fatal("unsupported source opened")
	}
	// Bits are safely bounded already; the workspace must still respect the caller's smaller budget.
	source = sampleStream(512, 512, "DeviceGray", bytes.Repeat([]byte{1}, 512*512))
	item = fullImage(e, source, nil)
	if r, err := item.Open(); err == nil {
		_ = r.Close()
		t.Fatal("image exceeded configured byte budget")
	}
}

func TestExporterReadsBundledImage(t *testing.T) {
	e := fixtureExporter(t, 8<<20)
	pages, err := e.doc.Pages()
	if err != nil {
		t.Fatal(err)
	}
	value, err := e.doc.Resolve(pages[0].Resources["XObject"])
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range pdfraw.AsDict(value) {
		object, err := e.doc.Resolve(value)
		if err != nil {
			t.Fatal(err)
		}
		if st, ok := object.(*pdfraw.Stream); ok && pdfraw.AsName(st.Dict["Subtype"]) == "Image" {
			r, err := fullImage(e, st, pages[0].Resources).Open()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()
			if n, err := io.Copy(io.Discard, r); err != nil || n < 16 {
				t.Fatalf("PNG bytes %d, error %v", n, err)
			}
			return
		}
	}
	t.Fatal("fixture image missing")
}
