package markdown

import (
	"strings"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

func TestEscapeAndStyles(t *testing.T) {
	doc := document.Document{
		Pages: []document.Page{
			{
				Number: 3,
				Blocks: []document.Block{
					{
						Type: "paragraph",
						Inlines: []document.Inline{
							{Text: "Texto "},
							{Text: "forte", Bold: true},
							{Text: " e "},
							{Text: "itálico", Italic: true},
							{Text: " <tag> [x] _a_ | b"},
						},
					},
				},
			},
		},
	}
	got := Render(&doc, Options{PageMarkers: true})
	for _, want := range []string{"<!-- page: 3 -->", "**forte**", "*itálico*", "&lt;tag&gt;", "\\[x\\]", "\\_a\\_", "\\|"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
}

func TestLiteralHTMLEntities(t *testing.T) {
	if got := escape("&copy; &lt; <x>"); got != "&amp;copy; &amp;lt; &lt;x&gt;" {
		t.Fatalf("literal entities changed: %s", got)
	}
}

func TestRenderPageIsolatesPageMarkdown(t *testing.T) {
	doc := document.Document{
		Pages: []document.Page{
			{Number: 1, Blocks: []document.Block{{Type: "heading", Level: 1, Text: "Primeira"}}},
			{Number: 2, Blocks: []document.Block{{Type: "paragraph", Text: "Segunda"}}},
		},
	}
	if got, want := RenderPage(&doc.Pages[0]), "# Primeira\n"; got != want {
		t.Fatalf("first page = %q, want %q", got, want)
	}
	if got, want := RenderPage(&doc.Pages[1]), "Segunda\n"; got != want {
		t.Fatalf("second page = %q, want %q", got, want)
	}
	if got := RenderPage(&document.Page{}); got != "" {
		t.Fatalf("empty page = %q, want empty string", got)
	}
	if got := Render(&doc, Options{}); !strings.Contains(got, "# Primeira") || !strings.Contains(got, "Segunda") {
		t.Fatalf("document render lost page content: %q", got)
	}
}
