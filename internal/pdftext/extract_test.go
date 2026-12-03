package pdftext

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func writeTestPDF(t *testing.T, font, contents string, extra ...string) string {
	t.Helper()
	return writeTestPDFWithAttrs(t, "", font, contents, extra...)
}
func writeTestPDFWithAttrs(t *testing.T, attrs, font, contents string, extra ...string) string {
	t.Helper()
	objs := make([]string, 0, 5+len(extra))
	objs = append(objs,
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 600 800] "+
			"/Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R "+attrs+" >>",
		font,
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(contents), contents),
	)
	objs = append(objs, extra...)
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	offsets := make([]int, 1, 1+len(objs))
	for i, obj := range objs {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets[1:] {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(
		&b,
		"trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(objs)+1,
		xref,
	)
	path := filepath.Join(t.TempDir(), "test.pdf")
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func extractTest(t *testing.T, path string) []document.Page {
	t.Helper()
	d, err := pdfraw.Open(path, pdfraw.Options{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := Extract(d)
	if err != nil {
		t.Fatal(err)
	}
	return pages
}
func allText(pages []document.Page) string {
	var b strings.Builder
	for _, p := range pages {
		for _, s := range p.Spans {
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

func TestWinAnsiAndPositionedTJ(t *testing.T) {
	path := writeTestPDF(
		t,
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		"BT /F1 10 Tf 1 0 0 1 72 700 Tm [(a) -250 (b)] TJ 0 -20 Td (a\347\343o) Tj ET",
	)
	p := extractTest(t, path)
	if got := allText(p); got != "abação" {
		t.Fatalf("text=%q", got)
	}
	s := p[0].Spans
	if math.Abs(s[0].Box.X-72) > 1e-9 || math.Abs(s[1].Box.X-(72+5.56+2.5)) > 1e-9 {
		t.Fatalf("unexpected positions: %+v %+v", s[0], s[1])
	}
	if s[0].Baseline != 100 || s[2].Baseline != 120 {
		t.Fatalf("baselines %.2f %.2f", s[0].Baseline, s[2].Baseline)
	}
	if len(p[0].Warnings) != 0 {
		t.Fatal(p[0].Warnings)
	}
}

func TestCompositeToUnicodeLigaturesAndSurrogates(t *testing.T) {
	cmapText := "1 begincodespacerange <0000> <ffff> endcodespacerange 3 beginbfchar <0001> <00710075> <0002> <d83dde00> <0003> <00e7> endbfchar"
	font := "<< /Type /Font /Subtype /Type0 /BaseFont /ABCDEF+TestFont /Encoding /Identity-H /DescendantFonts [<< /Subtype /CIDFontType2 /DW 1000 /W [1 [600 700 800]] >>] /ToUnicode 6 0 R >>"
	path := writeTestPDF(
		t,
		font,
		"BT /F1 10 Tf 1 0 0 1 72 700 Tm <000100020003> Tj ET",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(cmapText), cmapText),
	)
	p := extractTest(t, path)
	if got := allText(p); got != "qu😀ç" {
		t.Fatalf("text=%q", got)
	}
	s := p[0].Spans
	if len(s) != 3 || s[1].Box.X != 78 || s[2].Box.X != 85 {
		t.Fatalf("bad widths/spans: %+v", s)
	}
}

func TestCompositeWithoutUnicodeDoesNotGuessCID(t *testing.T) {
	path := writeTestPDF(
		t,
		"<< /Type /Font /Subtype /Type0 /BaseFont /NoUnicode /Encoding /Identity-H /DescendantFonts [<< /Subtype /CIDFontType2 >>] >>",
		"BT /F1 12 Tf <0041> Tj ET",
	)
	p := extractTest(t, path)
	if got := allText(p); got != "�" {
		t.Fatalf("CID was guessed as unicode: %q", got)
	}
	if len(p[0].Warnings) == 0 {
		t.Fatal("missing mapping warning")
	}
}

func TestFinishedPagesOwnTheirSpans(t *testing.T) {
	work := make([]document.Span, 2, 16)
	work[0].Text, work[1].Text = "one", "two"
	first, work := finishPageSpans(work, true)
	if len(first) != 2 || cap(first) != len(first) || cap(work) == 0 {
		t.Fatal("page retained workspace capacity or failed to return scratch")
	}
	work = append(work, document.Span{Text: "next"})
	second, _ := finishPageSpans(work, false)
	if first[0].Text != "one" || second[0].Text != "next" {
		t.Fatal("later page modified a previously returned span")
	}
	empty, _ := finishPageSpans(nil, false)
	if empty == nil || len(empty) != 0 {
		t.Fatal("blank page must preserve an empty span slice")
	}
}

func TestOversizedSpanWorkspaceIsReleased(t *testing.T) {
	work := make([]document.Span, 32769)
	full, scratch := finishPageSpans(work, true)
	if &full[0] != &work[0] || scratch != nil {
		t.Fatal("large full page should take ownership of its workspace")
	}
	sparse, scratch := finishPageSpans(work[:1], true)
	if cap(sparse) != 1 || &sparse[0] == &work[0] || scratch != nil {
		t.Fatal("sparse page retained an oversized workspace")
	}
}

func TestActualTextAndMarkedID(t *testing.T) {
	path := writeTestPDF(
		t,
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"BT /F1 12 Tf 72 700 Td /Span << /MCID 2 /ActualText <feff00660069006e0061006c> >> BDC (xx) Tj EMC ET",
	)
	p := extractTest(t, path)
	if got := allText(p); got != "final" {
		t.Fatalf("ActualText=%q", got)
	}
	if len(p[0].Spans) != 1 || p[0].Spans[0].MCID != 2 {
		t.Fatal(p[0].Spans)
	}
}

func TestActualTextClearsOnlyReplacedUnmappedGlyphs(t *testing.T) {
	const font = "<< /Type /Font /Subtype /Type0 /BaseFont /NoUnicode /Encoding /Identity-H " +
		"/DescendantFonts [<< /Subtype /CIDFontType2 >>] >>"
	const marked = "/Span << /ActualText (outer) >> BDC <0041> Tj " +
		"/Span << /ActualText (inner) >> BDC <00420043> Tj EMC EMC"
	for _, tt := range []struct {
		name         string
		before       string
		wantText     string
		wantUnmapped bool
	}{
		{name: "all glyphs replaced", wantText: "outer"},
		{name: "earlier unmapped glyph", before: "<0044> Tj ", wantText: "�outer", wantUnmapped: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := writeTestPDF(t, font, "BT /F1 12 Tf 72 700 Td "+tt.before+marked+" ET")
			pages := extractTest(t, path)
			if got := allText(pages); got != tt.wantText || pages[0].UnmappedText != tt.wantUnmapped {
				t.Fatalf("text = %q, unmapped = %v", got, pages[0].UnmappedText)
			}
		})
	}
}

func TestTextOutsideRectangularClipIsExcluded(t *testing.T) {
	path := writeTestPDF(
		t,
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"q 0 0 20 100 re W n BT /F1 10 Tf 1 0 0 1 50 50 Tm (outside) Tj ET Q",
	)
	pages := extractTest(t, path)
	if len(pages) != 1 || len(pages[0].Spans) != 0 {
		t.Fatalf("text outside clip was retained: %+v", pages)
	}
}

func TestGlyphClipFastPathMatchesPolygonAtShortEdgesAndContact(t *testing.T) {
	clip := []document.Point{{X: 0, Y: 0}, {X: .25, Y: 0}, {X: .25, Y: .25}, {X: 0, Y: .25}}
	e := extractor{}
	e.state.clipInitialized = true
	e.state.clip = clip
	e.cacheClipRect()
	for _, box := range []document.Box{
		{X: .5, Y: .1, Width: .1, Height: .1},
		{X: .25, Y: .1, Width: .1, Height: .1},
		{X: .1, Y: .1, Width: .05, Height: .05},
	} {
		polygon := []document.Point{{X: box.X, Y: box.Y}, {X: box.X + box.Width, Y: box.Y}, {X: box.X + box.Width, Y: box.Y + box.Height}, {X: box.X, Y: box.Y + box.Height}}
		want := len(clipConvexPolygon(polygon, clip)) == 0
		if got := e.glyphOutsideClip(box.X, box.Y, box.X+box.Width, box.Y+box.Height); got != want {
			t.Fatalf("box %+v: fast=%t polygon=%t", box, got, want)
		}
	}
}

func TestGlyphClipUncertainPreservesText(t *testing.T) {
	e := extractor{}
	e.state.clipInitialized = true
	e.state.clipUncertain = true
	e.state.clip = []document.Point{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1}}
	if e.glyphOutsideClip(100, 100, 101, 101) {
		t.Fatal("uncertain clip excluded text without proof")
	}
}

func TestTextStateQuotesAndTransforms(t *testing.T) {
	path := writeTestPDF(
		t,
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>",
		"q 2 0 0 2 10 20 cm BT /F1 10 Tf 12 TL 1 0 0 1 20 100 Tm (a) Tj (b) ' 2 1 (c c) \" ET Q",
	)
	p := extractTest(t, path)
	s := p[0].Spans
	if got := allText(p); got != "abc c" {
		t.Fatalf("text=%q", got)
	}
	if s[0].Box.X != 50 || s[0].FontSize != 20 || s[0].Baseline != 580 || s[1].Baseline != 604 ||
		s[2].Baseline != 628 {
		t.Fatalf("unexpected state/transforms: %+v", s)
	}
	// charSpace 1, wordSpace 2 in unscaled text space, then CTM scale 2.
	if s[3].Box.X-s[2].Box.X != 14 || s[4].Box.X-s[3].Box.X != 18 {
		t.Fatalf("spacing=%v %v", s[3].Box.X-s[2].Box.X, s[4].Box.X-s[3].Box.X)
	}
}

func TestExternalFixturesUnicodeFormsAndRotation(t *testing.T) {
	tests := []struct {
		file, contains string
		occurrences    int
	}{
		{
			file:        "03-unicode-embedded.pdf",
			contains:    "Ação, educação, coração e informações.",
			occurrences: 1,
		},
		{file: "04-form-xobject.pdf", contains: "Texto dentro de um Form XObject", occurrences: 2},
		{
			file:        "05-pagina-rotacionada.pdf",
			contains:    "A orientação de leitura deve acompanhar a página.",
			occurrences: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			path := testfixture.PDF(t, tt.file)
			p := extractTest(t, path)
			if allText(p) == "" {
				t.Fatal("no text extracted")
			}
			if strings.Contains(allText(p), "�") {
				t.Fatalf("unmapped Unicode in fixture: %q", allText(p))
			}
			if tt.file == "05-pagina-rotacionada.pdf" {
				for _, s := range p[0].Spans {
					if math.Abs(s.Angle) > .5 {
						t.Fatalf("compensated page should be horizontal, angle=%v", s.Angle)
					}
				}
			}
			if n := strings.Count(allText(p), tt.contains); n != tt.occurrences {
				t.Fatalf(
					"expected %d occurrences of %q, got %d in %q",
					tt.occurrences,
					tt.contains,
					n,
					allText(p),
				)
			}
		})
	}
}

func TestCropBoxClippingWithRotationAndUserUnit(t *testing.T) {
	path := writeTestPDFWithAttrs(
		t,
		"/CropBox [10 20 210 320] /Rotate 90 /UserUnit 2",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>",
		"BT /F1 10 Tf 1 0 0 1 0 100 Tm (ABCDE) Tj 1 0 0 1 300 100 Tm (zz) Tj 3 Tr 1 0 0 1 50 100 Tm (I) Tj ET",
	)
	pages := extractTest(t, path)
	p := pages[0]
	if p.Width != 600 || p.Height != 400 {
		t.Fatalf("scaled/rotated page size=%vx%v", p.Width, p.Height)
	}
	if got := allText(pages); got != "BCDEI" {
		t.Fatalf("cropping or invisible-text handling: %q", got)
	}
	if p.Spans[0].Box.Y >= 0 || p.Spans[0].Box.Y+p.Spans[0].Box.Height <= 0 {
		t.Fatalf("partially visible glyph should be retained: %+v", p.Spans[0])
	}
	count := 0
	for _, w := range p.Warnings {
		if strings.Contains(w, "CropBox") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one aggregate CropBox warning: %v", p.Warnings)
	}
}
