package pdfmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/markdown"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

type fixtureExpectation struct {
	Pages     int            `json:"pages"`
	Texts     []string       `json:"expected_text_in_order"`
	Kinds     []string       `json:"expected_block_kinds"`
	Counts    map[string]int `json:"expected_occurrences"`
	NoText    []int          `json:"expected_no_text_pages"`
	Furniture []string       `json:"repeated_page_furniture"`
	Table     *struct {
		Header []string   `json:"header"`
		Rows   [][]string `json:"rows"`
	} `json:"expected_table"`
}

func plain(doc *document.Document) string {
	var out strings.Builder
	for _, p := range doc.Pages {
		for _, b := range p.Blocks {
			out.WriteString(b.Text)
			out.WriteString("\n")
			for _, i := range b.Items {
				out.WriteString(i.Text)
				out.WriteString("\n")
			}
			for _, row := range b.Rows {
				for _, c := range row {
					out.WriteString(c.Text)
					out.WriteString("\n")
				}
			}
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

// Expectations are authored from fixture source text, not generated from the
// extractor's output. This checks both text fidelity and reading order.
func TestNativeFixturesEndToEnd(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixtures map[string]fixtureExpectation
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	for name, want := range fixtures {
		t.Run(name, func(t *testing.T) {
			doc, err := extractTestFile(testfixture.PDF(t, name), Options{Columns: "auto", Tables: true})
			if len(want.NoText) > 0 {
				if err != nil {
					t.Fatalf("native extraction should retain image pages, got %v", err)
				}
				for _, page := range doc.Pages {
					if len(page.Images) == 0 {
						t.Fatalf("image page has no image occurrences: %+v", page)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(doc.Pages) != want.Pages {
				t.Fatalf("pages %d != %d", len(doc.Pages), want.Pages)
			}
			text := plain(doc)
			cursor := 0
			for _, phrase := range want.Texts {
				phrase = strings.Join(strings.Fields(phrase), " ")
				index := strings.Index(text[cursor:], phrase)
				if index < 0 {
					t.Fatalf("source text missing or out of order: %q\noutput: %s", phrase, text)
				}
				cursor += index + len(phrase)
			}
			for phrase, n := range want.Counts {
				if got := strings.Count(text, phrase); got != n {
					t.Fatalf("%q occurrences = %d, want %d", phrase, got, n)
				}
			}
			for _, hdr := range want.Furniture {
				if strings.Contains(text, hdr) {
					t.Fatalf("repeated furniture in output: %s", hdr)
				}
			}
			kinds := make(map[string]bool)
			var tableRows [][]document.Cell
			for _, p := range doc.Pages {
				spanIDs := make(map[string]bool, len(p.Spans))
				for _, s := range p.Spans {
					if s.ID == "" || spanIDs[s.ID] {
						t.Fatalf("invalid/duplicate span id %q", s.ID)
					}
					spanIDs[s.ID] = true
					if strings.ContainsRune(s.Text, '\ufffd') {
						t.Fatalf("unexpected replacement text %q", s.Text)
					}
				}
				for _, b := range p.Blocks {
					kinds[b.Type] = true
					if b.Type == "table" {
						tableRows = b.Rows
					}
					for _, id := range b.SpanIDs {
						if !spanIDs[id] {
							t.Fatalf("missing referenced span %s", id)
						}
					}
				}
			}
			for _, kind := range want.Kinds {
				if !kinds[kind] {
					t.Fatalf("missing block kind %s", kind)
				}
			}
			if name == "02-duas-colunas.pdf" && kinds["table"] {
				t.Fatal("columns incorrectly inferred as table")
			}
			if want.Table != nil {
				rows := append([][]string{want.Table.Header}, want.Table.Rows...)
				if len(tableRows) != len(rows) {
					t.Fatalf("table rows %d != %d", len(tableRows), len(rows))
				}
				for i, row := range rows {
					if len(tableRows[i]) != len(row) {
						t.Fatal("table width mismatch")
					}
					for j, cell := range row {
						if tableRows[i][j].Text != cell {
							t.Fatalf("cell %d,%d = %q, want %q", i, j, tableRows[i][j].Text, cell)
						}
					}
				}
			}
			md := markdown.Render(doc, markdown.Options{})
			if name == "01-relatorio-nativo.pdf" {
				for _, s := range []string{"# Extração de PDFs nativos", "## 1. Objetivo", "**trechos em negrito**", "*palavras em itálico*", "- Ler os objetos", "1. Manter as palavras", "a\\_b", "\\[exemplo\\]"} {
					if !strings.Contains(md, s) {
						t.Fatalf("missing Markdown feature %q", s)
					}
				}
			}
		})
	}
}

func TestPageFilterAndKeepRunning(t *testing.T) {
	file := testfixture.PDF(t, "01-relatorio-nativo.pdf")
	doc, err := extractTestFile(file, Options{Columns: "1", KeepRunning: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Pages) != 2 || doc.Pages[0].Number != 1 || doc.Pages[1].Number != 2 {
		t.Fatal("native extraction must retain all page numbers")
	}
	if !strings.Contains(plain(doc), "1. Objetivo") || !strings.Contains(plain(doc), "LABORATÓRIO DE EXTRAÇÃO") {
		t.Fatal("keep-running ignored")
	}
}

func extractTestFile(path string, opts Options) (*document.Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ExtractBytes(data, filepath.Base(path), opts)
}
