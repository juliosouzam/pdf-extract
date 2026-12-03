package pdftext

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

type captureExporter struct {
	ids        []string
	resources  []pdfraw.Dict
	transforms [][6]float64
	polygons   [][]document.Point
}

func (c *captureExporter) Image(_ *pdfraw.Stream, resources pdfraw.Dict, id string, transform [6]float64, visible []document.Point) document.Image {
	c.ids = append(c.ids, id)
	c.resources = append(c.resources, resources)
	c.transforms = append(c.transforms, transform)
	c.polygons = append(c.polygons, append([]document.Point(nil), visible...))
	return document.NewImage(id, "image/png", 1, 1, func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader([]byte("pixels"))), nil
	})
}

func TestExtractNativeWithExporterKeepsImageOccurrencesAndClipsGeometry(t *testing.T) {
	path := writeImageOccurrencePDF(t, "q 50 0 0 50 10 20 cm /Im Do Q\nq 25 0 0 25 80 80 cm /Im Do Q")
	raw, err := pdfraw.Open(path, pdfraw.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := raw.Pages()
	if err != nil {
		t.Fatal(err)
	}
	exporter := new(captureExporter)
	got, err := ExtractNativeWithExporter(raw, pages, exporter)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Images) != 2 {
		t.Fatalf("pages/images = %d/%d, want 1/2", len(got), len(got[0].Images))
	}
	if exporter.ids[0] != "p1-image-1" || exporter.ids[1] != "p1-image-2" {
		t.Fatalf("unstable image IDs: %v", exporter.ids)
	}
	if exporter.transforms[0] != [6]float64{50, 0, 0, 50, 10, 30} {
		t.Fatalf("first transform = %v", exporter.transforms[0])
	}
	if len(exporter.polygons[1]) < 3 {
		t.Fatalf("clipped polygon has %d points", len(exporter.polygons[1]))
	}
	for _, point := range exporter.polygons[1] {
		if point.X < 0 || point.X > 100 || point.Y < 0 || point.Y > 100 {
			t.Fatalf("polygon point outside crop box: %+v", point)
		}
	}
	if got[0].Images[0].Bounds == nil || got[0].Images[0].Bounds.Width != 50 {
		t.Fatalf("missing visible bounds: %+v", got[0].Images[0].Bounds)
	}
	if _, err := got[0].Images[0].Open(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractNativeWithExporterCapturesInlineImage(t *testing.T) {
	path := writeImageOccurrencePDF(t, "BI /W 1 /H 1 /BPC 8 /CS /G ID \x00 EI")
	raw, err := pdfraw.Open(path, pdfraw.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := raw.Pages()
	if err != nil {
		t.Fatal(err)
	}
	exporter := new(captureExporter)
	got, err := ExtractNativeWithExporter(raw, pages, exporter)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[0].Images) != 1 || exporter.ids[0] != "p1-image-1" {
		t.Fatalf("inline image occurrences = %d, IDs = %v", len(got[0].Images), exporter.ids)
	}
}

func TestExtractNativeWithExporterClipsRectanglePath(t *testing.T) {
	path := writeImageOccurrencePDF(t, "q 0 0 50 100 re W n q 100 0 0 100 0 0 cm /Im Do Q")
	raw, err := pdfraw.Open(path, pdfraw.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := raw.Pages()
	if err != nil {
		t.Fatal(err)
	}
	exporter := new(captureExporter)
	got, err := ExtractNativeWithExporter(raw, pages, exporter)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[0].Images) != 1 || len(exporter.polygons[0]) < 3 {
		t.Fatalf("clipped image = %+v", got[0].Images)
	}
	for _, point := range exporter.polygons[0] {
		if point.X > 50.000001 || point.X < -0.000001 || point.Y < -0.000001 || point.Y > 100.000001 {
			t.Fatalf("rectangle clip leaked point %+v", point)
		}
	}
}

func TestExtractNativeWithExporterReportsArbitraryClip(t *testing.T) {
	path := writeImageOccurrencePDF(t, "q 10 10 m 40 10 l 25 40 20 45 15 45 c 10 40 l W n /Im Do Q")
	raw, err := pdfraw.Open(path, pdfraw.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := raw.Pages()
	if err != nil {
		t.Fatal(err)
	}
	exporter := new(captureExporter)
	got, err := ExtractNativeWithExporter(raw, pages, exporter)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[0].Images) != 1 || got[0].Images[0].Error == "" {
		t.Fatalf("arbitrary clip did not produce an error occurrence: %+v", got[0].Images)
	}
	if len(exporter.ids) != 0 {
		t.Fatalf("arbitrary clip reached pixel exporter: %v", exporter.ids)
	}
}

func TestExtractNativeWithExporterIgnoresImageOutsideCropBox(t *testing.T) {
	path := writeImageOccurrencePDF(t, "q 10 0 0 10 200 200 cm /Im Do Q")
	raw, err := pdfraw.Open(path, pdfraw.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := raw.Pages()
	if err != nil {
		t.Fatal(err)
	}
	exporter := new(captureExporter)
	got, err := ExtractNativeWithExporter(raw, pages, exporter)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[0].Images) != 0 || !got[0].BlankNative {
		t.Fatalf("outside image affected page: images=%d blank=%v", len(got[0].Images), got[0].BlankNative)
	}
}

func writeImageOccurrencePDF(t *testing.T, contents string) string {
	t.Helper()
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /XObject << /Im 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(contents), contents),
		"<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length 1 >>\nstream\n\xff\nendstream",
	}
	var data bytes.Buffer
	data.WriteString("%PDF-1.7\n")
	offsets := make([]int, len(objects)+1)
	for i, object := range objects {
		offsets[i+1] = data.Len()
		fmt.Fprintf(&data, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := data.Len()
	fmt.Fprintf(&data, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&data, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&data, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	path := filepath.Join(t.TempDir(), "images.pdf")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConvexClipFromNearlyVerticalLineOperators(t *testing.T) {
	// The skew is small but quite real in digital filing stamps. On CPUs
	// with fused multiply-add, the cross product at an endpoint can round
	// to either sign. The four distinct corners still form a convex clip.
	pts := []document.Point{{X: 83.8684, Y: 835.905559}, {X: 83.8687, Y: -98.4144}, {X: 94.9087, Y: -98.4144}, {X: 94.9084, Y: 835.905562}}
	if !convexPath(pts) {
		t.Fatal("valid quadrilateral was classified as uncertain")
	}
	path := writeImageOccurrencePDF(t, "q 1 1 m 81 1 l 81 91 l 1 91 l h W n 100 0 0 100 0 0 cm /Im Do Q")
	raw, err := pdfraw.Open(path, pdfraw.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := raw.Pages()
	if err != nil {
		t.Fatal(err)
	}
	export := new(captureExporter)
	result, err := ExtractNativeWithExporter(raw, pages, export)
	if err != nil || len(result) != 1 || len(result[0].Images) != 1 || len(export.ids) != 1 {
		t.Fatalf("clipped image missing: %v", err)
	}
	b := result[0].Images[0].Bounds
	if b == nil || b.Width != 80 || b.Height != 90 {
		t.Fatalf("clip bounds = %+v", b)
	}
}
