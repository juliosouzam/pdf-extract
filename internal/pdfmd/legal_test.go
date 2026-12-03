package pdfmd

import (
	"math"
	"strings"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/markdown"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func TestSyntheticBodyAndMarginalAuthentication(t *testing.T) {
	doc, err := extractTestFile(testfixture.MarginalPDF(t), Options{Columns: "auto", KeepRunning: true, Tables: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Pages) != 1 {
		t.Fatalf("pages = %d", len(doc.Pages))
	}
	page := doc.Pages[0]
	var body, margin strings.Builder
	for _, block := range page.Blocks {
		if block.Type == "rotated-text" {
			margin.WriteString(block.Text)
			margin.WriteByte(' ')
			continue
		}
		if block.Type == "heading" && strings.HasPrefix(block.Text, "Processo ") {
			t.Fatalf("process identifier classified as heading: %q", block.Text)
		}
		body.WriteString(block.Text)
		body.WriteByte(' ')
	}
	bodyText := body.String()
	previous := 0
	for _, phrase := range []string{
		"SENTENÇA DE EXEMPLO",
		"Processo 000123-45.2026.8.26.0001",
		"Vistos os dados do exemplo.",
		"O pedido de demonstração foi aceito.",
	} {
		at := strings.Index(bodyText[previous:], phrase)
		if at < 0 {
			t.Fatalf("body phrase missing or out of order: %q in %q", phrase, bodyText)
		}
		previous += at + len(phrase)
	}
	if !strings.Contains(margin.String(), "Autenticação de exemplo") ||
		!strings.Contains(margin.String(), "DEMO-7K9") || strings.Contains(bodyText, "DEMO-7K9") {
		t.Fatalf("marginal authentication was not isolated: margin=%q body=%q", margin.String(), bodyText)
	}
	if strings.Contains(strings.Join(page.Warnings, " "), "inferred two columns") {
		t.Fatal("synthetic form-like page inferred two columns")
	}
	angles := make(map[string]float64, len(page.Spans))
	for _, span := range page.Spans {
		if _, exists := angles[span.ID]; span.ID == "" || exists {
			t.Fatalf("invalid span ID %q", span.ID)
		}
		angles[span.ID] = span.Angle
	}
	for _, block := range page.Blocks {
		for _, id := range block.SpanIDs {
			angle, ok := angles[id]
			if !ok || (math.Abs(angle) > .5) != (block.Type == "rotated-text") {
				t.Fatalf("unexpected span %q in block %q", id, block.Text)
			}
		}
	}
	if !strings.Contains(markdown.Render(doc, markdown.Options{}), "SENTENÇA DE EXEMPLO") {
		t.Fatalf("Markdown omitted body")
	}
}
