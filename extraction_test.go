package pdfextract_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pdfextract "github.com/juliosouzam/pdf-extract"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func TestLoadExposesOneMarkdownValuePerPDFPage(t *testing.T) {
	doc := loadFixture(t, testfixture.PDF(t, "01-relatorio-nativo.pdf"))
	if len(doc.Pages) != 2 {
		t.Fatalf("pages = %d, want 2", len(doc.Pages))
	}
	for i, page := range doc.Pages {
		if page.Number != i+1 {
			t.Fatalf("page %d has number %d", i, page.Number)
		}
		if strings.TrimSpace(page.Markdown) == "" {
			t.Fatalf("page %d has no Markdown", page.Number)
		}
		if strings.Contains(page.Markdown, "<!-- page:") {
			t.Fatalf("page %d contains a document-level marker", page.Number)
		}
	}
	if !strings.Contains(doc.Pages[0].Markdown, "Extração de PDFs nativos") {
		t.Fatalf("first page Markdown = %q", doc.Pages[0].Markdown)
	}
	if strings.Contains(doc.Pages[0].Markdown, "Caracteres e conteúdo literal") {
		t.Fatal("second-page content leaked into first page Markdown")
	}
}

func TestOptionsLoadPreservesPageSelectionAndMetadata(t *testing.T) {
	path := testfixture.PDF(t, "01-relatorio-nativo.pdf")
	doc, err := (pdfextract.Options{Columns: "1", OmitRunning: true, DisableTables: true}).Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Pages) != 2 || doc.Pages[0].Metadata.Pagination != "pdf" {
		t.Fatalf("document = %+v", doc)
	}
	if doc.Pages[0].Metadata.Type == "" {
		t.Fatal("native page did not receive a type")
	}
}

func TestImageOnlyPDFReportsOCRAndKeepsImageReadable(t *testing.T) {
	path := testfixture.PDF(t, "06-somente-imagem.pdf")
	doc := loadFixture(t, path)
	if len(doc.Pages) != 1 {
		t.Fatalf("pages = %d, want 1", len(doc.Pages))
	}
	page := doc.Pages[0]
	if !page.NeedsOCR || page.Metadata.OCRStatus != "required" || string(page.Metadata.Type) != "scanned" {
		t.Fatalf("metadata = %+v, needs_ocr = %v", page.Metadata, page.NeedsOCR)
	}
	if page.Markdown != "" {
		t.Fatalf("image-only Markdown = %q", page.Markdown)
	}
	if len(page.Images) == 0 {
		t.Fatal("image-only page has no image occurrence")
	}
	for _, imageRef := range page.Images {
		if imageRef.ID == "" || imageRef.MediaType == "" {
			t.Fatalf("incomplete image reference = %+v", imageRef)
		}
		reader, err := imageRef.Open()
		if err != nil {
			t.Fatalf("open image %s: %v", imageRef.ID, err)
		}
		data, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || len(data) < 16 {
			t.Fatalf("image %s: read=%v close=%v bytes=%d", imageRef.ID, readErr, closeErr, len(data))
		}
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			t.Fatalf("image %s is not independently decodable: %v", imageRef.ID, err)
		}
	}
}

func TestLoadedImagesRemainReadableAfterSourceRemovalAndConcurrentReopen(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "image.pdf")
	input, err := os.ReadFile(testfixture.PDF(t, "06-somente-imagem.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, input, 0600); err != nil {
		t.Fatal(err)
	}
	doc := loadFixture(t, source)
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if len(doc.Pages) != 1 || len(doc.Pages[0].Images) == 0 {
		t.Fatal("loaded document lost image after source removal")
	}
	want, err := readImage(doc.Pages[0].Images[0])
	if err != nil {
		t.Fatal(err)
	}
	const readers = 8
	results := make([][]byte, readers)
	errs := make([]error, readers)
	var group sync.WaitGroup
	for i := range readers {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			results[index], errs[index] = readImage(doc.Pages[0].Images[0])
		}(i)
	}
	group.Wait()
	for i := range results {
		if errs[i] != nil || !bytes.Equal(results[i], want) {
			t.Fatalf("concurrent reopen %d: err=%v equal=%v", i, errs[i], bytes.Equal(results[i], want))
		}
	}
}

func TestNativeAndMixedPagesHaveIndependentOCRMetadata(t *testing.T) {
	native := loadFixture(t, testfixture.PDF(t, "01-relatorio-nativo.pdf"))
	if native.Pages[0].NeedsOCR {
		t.Fatal("native text page unexpectedly requires OCR")
	}
	inline := loadFixture(t, testfixture.InlinePDF(t))
	if len(inline.Pages) != 1 {
		t.Fatalf("inline pages = %d", len(inline.Pages))
	}
	if inline.Pages[0].Markdown == "" {
		t.Fatal("mixed page lost native Markdown")
	}
	if inline.Pages[0].NeedsOCR || string(inline.Pages[0].Metadata.Type) != "Text" || inline.Pages[0].Metadata.OCRStatus != "none" {
		t.Fatalf("small image page should be Text/none: %+v", inline.Pages[0])
	}
	if inline.Pages[0].Metadata.ImageAreaPct == nil || *inline.Pages[0].Metadata.ImageAreaPct > 30 {
		t.Fatalf("unexpected small image coverage %v", inline.Pages[0].Metadata.ImageAreaPct)
	}
}

func TestPageClassificationThresholdsAndSharedPDFImages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "thresholds.pdf")
	if err := os.WriteFile(path, syntheticThresholdPDF(), 0600); err != nil {
		t.Fatal(err)
	}
	doc := loadFixture(t, path)
	if len(doc.Pages) != 6 {
		t.Fatalf("pages = %d, want 6", len(doc.Pages))
	}
	checks := []struct {
		page       int
		typ, state string
		needs      bool
		imagePct   float64
	}{
		{page: 1, typ: "Text", state: "none", imagePct: 30},
		{page: 2, typ: "mixed", state: "review", imagePct: 90},
		{page: 3, typ: "scanned", state: "required", needs: true, imagePct: 91},
		{page: 5, typ: "Text", state: "none", imagePct: 16},
		{page: 6, typ: "Text", state: "none", imagePct: 16},
	}
	for _, check := range checks {
		page := doc.Pages[check.page-1]
		if string(page.Metadata.Type) != check.typ || page.Metadata.OCRStatus != check.state || page.NeedsOCR != check.needs {
			t.Fatalf("page %d metadata = %+v, needs_ocr = %v", check.page, page.Metadata, page.NeedsOCR)
		}
		if page.Metadata.ImageAreaPct == nil || abs(*page.Metadata.ImageAreaPct-check.imagePct) > 1e-6 {
			t.Fatalf("page %d image coverage = %v, want %.2f", check.page, page.Metadata.ImageAreaPct, check.imagePct)
		}
	}
	if !strings.Contains(doc.Pages[1].Markdown, "Native") || !strings.Contains(doc.Pages[2].Markdown, "Native") {
		t.Fatal("mixed/scanned pages did not preserve native Markdown")
	}
	blank := doc.Pages[3]
	if blank.Metadata.Type != "" || blank.Metadata.OCRStatus != "none" || blank.NeedsOCR || len(blank.Images) != 0 {
		t.Fatalf("blank page metadata = %+v, images = %d", blank.Metadata, len(blank.Images))
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(encoded, []byte(`"type":null`)) {
		t.Fatalf("blank page type was not serialized as null: %s", encoded)
	}
	if len(doc.Pages[4].Images) != 1 || len(doc.Pages[5].Images) != 1 {
		t.Fatal("shared image placements missing")
	}
	first, err := readImage(doc.Pages[4].Images[0])
	if err != nil {
		t.Fatal(err)
	}
	second, err := readImage(doc.Pages[5].Images[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("same source image produced different bytes")
	}
	if doc.Pages[4].Images[0].ID == doc.Pages[5].Images[0].ID {
		t.Fatal("image occurrence IDs are not page-specific")
	}
	if doc.Pages[4].Images[0].Bounds == nil || doc.Pages[5].Images[0].Bounds == nil ||
		*doc.Pages[4].Images[0].Bounds == *doc.Pages[5].Images[0].Bounds {
		t.Fatalf("shared placements did not retain distinct bounds: %+v and %+v", doc.Pages[4].Images[0].Bounds, doc.Pages[5].Images[0].Bounds)
	}
	decoded, _, err := image.Decode(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, a := decoded.At(decoded.Bounds().Min.X, decoded.Bounds().Min.Y).RGBA()
	if r < 0xff00 || g > 0x0100 || b > 0x0100 || a < 0xff00 {
		t.Fatalf("RGB image pixel = %#x %#x %#x %#x", r, g, b, a)
	}
}

func BenchmarkLoadNativeReport(b *testing.B) {
	path := testfixture.PDF(b, "01-relatorio-nativo.pdf")
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := pdfextract.Load(path); err != nil {
			b.Fatal(err)
		}
	}
}

func TestLoadDOCXBreaksAndRetainsEmbeddedImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "breaks.docx")
	writeDOCXFixture(t, path)
	doc := loadFixture(t, path)
	if len(doc.Pages) != 2 {
		t.Fatalf("DOCX pages = %d, want 2", len(doc.Pages))
	}
	if doc.Pages[0].Metadata.Pagination != "docx_breaks" {
		t.Fatalf("pagination = %q", doc.Pages[0].Metadata.Pagination)
	}
	if !strings.Contains(doc.Pages[0].Markdown, "Primeira") || strings.Contains(doc.Pages[0].Markdown, "Segunda") {
		t.Fatalf("first page Markdown = %q", doc.Pages[0].Markdown)
	}
	if !strings.Contains(doc.Pages[1].Markdown, "Segunda") {
		t.Fatalf("second page Markdown = %q", doc.Pages[1].Markdown)
	}
	seenImage := false
	for _, page := range doc.Pages {
		for _, imageRef := range page.Images {
			seenImage = true
			if imageRef.Width != 1 || imageRef.Height != 1 || imageRef.MediaType != "image/png" {
				t.Fatalf("DOCX image = %+v", imageRef)
			}
			if _, err := readImage(imageRef); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !seenImage {
		t.Fatal("DOCX image occurrence missing")
	}
}

func loadFixture(t *testing.T, path string) *pdfextract.Document {
	t.Helper()
	doc, err := pdfextract.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func readImage(imageRef pdfextract.Image) ([]byte, error) {
	reader, err := imageRef.Open()
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil {
		return nil, readErr
	}
	return data, closeErr
}

func writeDOCXFixture(t *testing.T, path string) {
	t.Helper()
	var imageData bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{R: 220, G: 40, B: 30, A: 255})
	if err := png.Encode(&imageData, img); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"[Content_Types].xml":          []byte(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`),
		"_rels/.rels":                  []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="main" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`),
		"word/_rels/document.xml.rels": []byte(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="image" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image.png"/></Relationships>`),
		"word/document.xml":            []byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><w:body><w:p><w:r><w:t>Primeira</w:t><w:drawing><a:blip r:embed="image"/></w:drawing><w:br w:type="page"/><w:t>Segunda</w:t></w:r></w:p></w:body></w:document>`),
		"word/media/image.png":         imageData.Bytes(),
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	for name, data := range files {
		entry, createErr := archive.Create(name)
		if createErr != nil {
			_ = file.Close()
			t.Fatal(createErr)
		}
		if _, writeErr := entry.Write(data); writeErr != nil {
			_ = file.Close()
			t.Fatal(writeErr)
		}
	}
	if err := archive.Close(); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func abs(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

func syntheticThresholdPDF() []byte {
	const (
		catalog = 1
		pages   = 2
		font    = 3
		image   = 4
	)
	content := []string{
		"BT /F1 8 Tf 5 95 Td (Native) Tj ET\nq 100 0 0 30 0 0 cm /Im Do Q\n",
		"BT /F1 8 Tf 5 95 Td (Native) Tj ET\nq 100 0 0 90 0 0 cm /Im Do Q\n",
		"BT /F1 8 Tf 5 95 Td (Native) Tj ET\nq 100 0 0 91 0 0 cm /Im Do Q\n",
		"",
		"BT /F1 8 Tf 5 95 Td (Native) Tj ET\nq 40 0 0 40 0 0 cm /Im Do Q\n",
		"BT /F1 8 Tf 5 95 Td (Native) Tj ET\nq 40 0 0 40 60 60 cm /Im Do Q\n",
	}
	objects := make([][]byte, 0, 4+len(content)*2)
	objects = append(objects,
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte("<< /Type /Pages /Kids [5 0 R 7 0 R 9 0 R 11 0 R 13 0 R 15 0 R] /Count 6 /MediaBox [0 0 100 100] >>"),
		[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"),
		[]byte("<< /Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length 3 >>\nstream\n\xff\x00\x00\nendstream"),
	)
	for index, stream := range content {
		pageObject := 5 + index*2
		streamObject := pageObject + 1
		objects = append(objects,
			[]byte(fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 100 100] /Resources << /Font << /F1 %d 0 R >> /XObject << /Im %d 0 R >> >> /Contents %d 0 R >>", pages, font, image, streamObject)),
			[]byte(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream)),
		)
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for index, object := range objects {
		offsets[index+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n", index+1)
		out.Write(object)
		out.WriteString("\nendobj\n")
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for index := 1; index < len(offsets); index++ {
		fmt.Fprintf(&out, "%010d 00000 n \n", offsets[index])
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, catalog, xref)
	return out.Bytes()
}
