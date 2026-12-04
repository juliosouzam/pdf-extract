package pdflayout

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/markdown"
)

func TestBuildPreservesSourceSpans(t *testing.T) {
	spans := []document.Span{
		testSpan("normal", "Texto", 40, 80, 12, false),
		testSpan("rotated", "Margem", 200, 120, 10, false),
	}
	spans[1].Angle = 90
	doc := document.Document{Pages: []document.Page{{Number: 1, Width: 600, Height: 800, Spans: spans}}}
	want := append([]document.Span(nil), spans...)
	if err := Build(&doc, Options{Columns: "1", KeepRunning: true}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(doc.Pages[0].Spans, want) {
		t.Fatalf("Build mutated source spans:\n got %#v\nwant %#v", doc.Pages[0].Spans, want)
	}
}

func testSpan(id, text string, x, y, size float64, bold bool) document.Span {
	return document.Span{
		ID:   id,
		Text: text,
		Box: document.Box{
			X:      x,
			Y:      y,
			Width:  float64(len([]rune(text))) * size * .5,
			Height: size,
		},
		Baseline: y + size*.8,
		FontSize: size,
		Bold:     bold,
		MCID:     -1,
	}
}

func TestHeadingParagraphAndList(t *testing.T) {
	doc := document.Document{
		Pages: []document.Page{{Number: 1, Width: 600, Height: 800, Spans: []document.Span{
			testSpan("1", "Relatório", 50, 40, 24, true),
			testSpan("2", "Introdução", 50, 85, 16, true),
			testSpan("3", "Este texto começa nesta linha e", 50, 120, 12, false),
			testSpan("4", "continua na seguinte, com informação.", 50, 135, 12, false),
			testSpan("5", "• Primeiro item", 50, 180, 12, false),
			testSpan("6", "• Segundo item", 50, 196, 12, false),
		}}},
	}
	if err := Build(&doc, Options{Columns: "1"}); err != nil {
		t.Fatal(err)
	}
	got := markdown.Render(&doc, markdown.Options{})
	for _, want := range []string{"# Relatório", "## Introdução", "Este texto começa nesta linha e continua na seguinte, com informação.", "- Primeiro item\n- Segundo item"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
}

func TestColumnOrder(t *testing.T) {
	spans := make([]document.Span, 0, 7)
	spans = append(spans, testSpan("t", "Duas colunas de leitura", 40, 20, 22, true))
	for i, txt := range []string{"Primeiro texto à esquerda.", "Segundo trecho à esquerda.", "Terceiro texto à esquerda."} {
		spans = append(spans, testSpan(txt, txt, 40, 100+float64(i)*16, 10, false))
	}
	for i, txt := range []string{"Primeiro texto à direita.", "Segundo trecho à direita.", "Terceiro texto à direita."} {
		spans = append(spans, testSpan(txt, txt, 330, 100+float64(i)*16, 10, false))
	}
	doc := document.Document{
		Pages: []document.Page{{Number: 1, Width: 600, Height: 800, Spans: spans}},
	}
	if err := Build(&doc, Options{Columns: "auto"}); err != nil {
		t.Fatal(err)
	}
	got := markdown.Render(&doc, markdown.Options{})
	if strings.Index(
		got,
		"Terceiro texto à esquerda.",
	) > strings.Index(
		got,
		"Primeiro texto à direita.",
	) {
		t.Fatalf("interleaved columns:\n%s", got)
	}
}

func TestBoldColumnHeadingsAreNotTable(t *testing.T) {
	rows := make([]row, 0, 4)
	for i, pair := range [][2]string{{"Coluna esquerda", "Coluna direita"}, {"O primeiro texto continua.", "Este trecho fica à direita."}, {"A leitura tem uma ordem.", "O conteúdo segue na coluna."}, {"Termina a coluna esquerda.", "Termina a coluna direita."}} {
		rows = append(
			rows,
			row{
				baseline: 100 + float64(i)*15,
				lines: []*line{
					composeTestLine(
						[]document.Span{testSpan("l", pair[0], 40, 100+float64(i)*15, 12, i == 0)},
					),
					composeTestLine(
						[]document.Span{
							testSpan("r", pair[1], 330, 100+float64(i)*15, 12, i == 0),
						},
					),
				},
			},
		)
	}
	if _, n := (Options{}).detectTable(rows); n != 0 {
		t.Fatal("column paragraphs were mistaken for a table")
	}
}

func TestTableAndRunningHeader(t *testing.T) {
	doc := document.Document{}
	for page := 1; page <= 2; page++ {
		spans := []document.Span{
			testSpan("hdr", "Empresa | Relatório", 40, 20, 9, false),
			testSpan(
				"body",
				"O relatório apresenta dados organizados por categoria e valor.",
				40,
				120,
				12,
				false,
			),
		}
		for i, row := range [][]string{{"Categoria", "Valor"}, {"Receitas", "15000"}, {"Despesas", "8000"}} {
			for c, txt := range row {
				spans = append(
					spans,
					testSpan(txt, txt, 40+float64(c)*250, 180+float64(i)*18, 12, i == 0),
				)
			}
		}
		doc.Pages = append(
			doc.Pages,
			document.Page{Number: page, Width: 600, Height: 800, Spans: spans},
		)
	}
	if err := Build(&doc, Options{Tables: true}); err != nil {
		t.Fatal(err)
	}
	got := markdown.Render(&doc, markdown.Options{})
	if strings.Contains(got, "Empresa") {
		t.Fatalf("running header retained:\n%s", got)
	}
	if !strings.Contains(got, "| Categoria | Valor |\n| --- | --- |\n| Receitas | 15000 |") {
		t.Fatalf("table missing:\n%s", got)
	}
	if len(doc.Pages[0].Spans) != 8 {
		t.Fatal("original spans must be retained")
	}
}

func TestInsertedSpaceFromGeometry(t *testing.T) {
	a := testSpan("a", "ola", 10, 10, 12, false)
	b := testSpan("b", "mundo", a.Box.X+a.Box.Width+4, 10, 12, false)
	l := composeTestLine([]document.Span{a, b})
	if l.text != "ola mundo" {
		t.Fatal(l.text)
	}
}

func TestComposeLinePreservesStyleAtWordGaps(t *testing.T) {
	a := testSpan("a", " A", 10, 100, 10, true)
	b := testSpan("b", "B", maxX(a.Box)+5, 100, 10, true)
	c := testSpan("c", "Ç", maxX(b.Box), 100, 10, false)
	c.Italic = true
	d := testSpan("d", "\u00a0D ", maxX(c.Box), 100, 10, false)
	l := composeTestLine([]document.Span{a, b, c, d})
	want := []document.Inline{
		{Text: "A", Bold: true}, {Text: " "}, {Text: "B", Bold: true},
		{Text: "Ç", Italic: true}, {Text: " D"},
	}
	if l.text != "A BÇ D" || !slices.Equal(l.inlines, want) {
		t.Fatalf("text = %q, inlines = %+v", l.text, l.inlines)
	}
}

func TestBuildPreservesSpanOrderAcrossCompactedRows(t *testing.T) {
	spans := []document.Span{
		testSpan("first", "A", 10, 100, 10, false),
		testSpan("duplicate", "A", 10, 100, 10, false),
		testSpan("gap", "B", 200, 100, 10, false),
		testSpan("next", "C", 10, 120, 10, false),
		testSpan("later", "D", 10, 160, 10, false),
	}
	doc := document.Document{
		Pages: []document.Page{{Number: 1, Width: 600, Height: 800, Spans: spans}},
	}
	if err := Build(&doc, Options{Columns: "1", KeepRunning: true, Tables: false}); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, block := range doc.Pages[0].Blocks {
		ids = append(ids, block.SpanIDs...)
	}
	want := []string{"first", "gap", "next", "later"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("span IDs = %v, want %v", ids, want)
	}
	if got := markdown.Render(&doc, markdown.Options{}); got != "A\n\nB\n\nC\n\nD\n" {
		t.Fatalf("Markdown = %q", got)
	}
}

func composeTestLine(spans []document.Span) *line {
	return composeLine(spanRefs(spans))
}

func spanRefs(spans []document.Span) []spanRef {
	refs := make([]spanRef, 0, len(spans))
	for i := range spans {
		refs = append(refs, spanRef{span: &spans[i], box: spans[i].Box, baseline: spans[i].Baseline})
	}
	return refs
}
func TestStreamingHeadingSizesUseMaximumBeforeRounding(t *testing.T) {
	doc := document.Document{Pages: []document.Page{
		{Spans: []document.Span{{FontSize: 10, Text: "body text"}, {FontSize: 11.45, Text: "a"}}},
		{Spans: []document.Span{{FontSize: 11.53, Text: "b"}}},
	}}
	stats := NewStats()
	for i := range doc.Pages {
		stats.Add(&doc.Pages[i])
	}
	got := stats.Finalize()
	if got.Body != 10 || len(got.HeadingSizes) != 1 || got.HeadingSizes[0] != 11.5 {
		t.Fatalf("unexpected document typography: %+v", got)
	}
}
