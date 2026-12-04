package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pdfextract "github.com/juliosouzam/pdf-extract"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func TestExtractPathAndStdin(t *testing.T) {
	for _, format := range []string{"pdf", "docx", "png", "jpeg"} {
		t.Run(format, func(t *testing.T) {
			path := cliSourceFixture(t, format)
			data := readTestOutput(t, path)
			dir := t.TempDir()
			fileLayout := filepath.Join(dir, "file", "out.json")
			stdinLayout := filepath.Join(dir, "stdin", "out.json")
			var fileOut, fileErr, stdinOut, stdinErr bytes.Buffer
			if err := runExtract([]string{"-input", path, "-layout-json", fileLayout}, nil, &fileOut, &fileErr); err != nil {
				t.Fatal(err)
			}
			if err := runExtract([]string{"-input", "-", "-layout-json", stdinLayout}, bytes.NewReader(data), &stdinOut, &stdinErr); err != nil {
				t.Fatal(err)
			}
			if fileOut.String() != stdinOut.String() || fileErr.String() != stdinErr.String() {
				t.Fatal("Markdown or diagnostics differed between file and stdin")
			}
			fileJSON := readTestOutput(t, fileLayout)
			stdinJSON := readTestOutput(t, stdinLayout)
			var doc pdfextract.Document
			if err := json.Unmarshal(stdinJSON, &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Source != "stdin" || doc.Format != format || len(doc.Pages) == 0 {
				t.Fatalf("unexpected layout metadata: source=%q format=%q pages=%d", doc.Source, doc.Format, len(doc.Pages))
			}
			name, err := json.Marshal(filepath.Base(path))
			if err != nil {
				t.Fatal(err)
			}
			fileJSON = bytes.Replace(fileJSON, append([]byte(`"source": `), name...), []byte(`"source": "stdin"`), 1)
			if !bytes.Equal(stdinJSON, fileJSON) {
				t.Fatal("layout differed between file and stdin")
			}
			for _, page := range doc.Pages {
				for _, img := range page.Images {
					if img.Error != "" {
						continue
					}
					file := readTestOutput(t, filepath.Join(filepath.Dir(fileLayout), img.Path))
					stdin := readTestOutput(t, filepath.Join(filepath.Dir(stdinLayout), img.Path))
					if len(file) == 0 || !bytes.Equal(file, stdin) {
						t.Fatalf("sidecar %q differed", img.Path)
					}
				}
			}
		})
	}
}

func TestExtractLateSelectionError(t *testing.T) {
	src := testfixture.PDF(t, "01-relatorio-nativo.pdf")
	dir := t.TempDir()
	layout, markdown := filepath.Join(dir, "out.json"), filepath.Join(dir, "out.md")
	for _, path := range []string{layout, markdown} {
		if err := os.WriteFile(path, []byte("previous"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"-input", src, "-pages", "1,3", "-layout-json", layout}
	var out bytes.Buffer
	err := runExtract(args, nil, &out, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "fora do documento") {
		t.Fatalf("expected a late range error, got %v", err)
	}
	if !strings.Contains(out.String(), "Extração de PDFs nativos") || strings.Contains(out.String(), "Caracteres e conteúdo literal") {
		t.Fatalf("unexpected partial stdout: %q", out.String())
	}
	out.Reset()
	err = runExtract(append(args, "-output", markdown), nil, &out, io.Discard)
	if err == nil || out.Len() != 0 {
		t.Fatalf("staged output: stdout=%q, err=%v", &out, err)
	}
	for _, path := range []string{layout, markdown} {
		if got := string(readTestOutput(t, path)); got != "previous" {
			t.Fatalf("%s was replaced on failure", path)
		}
	}
	if files, err := filepath.Glob(filepath.Join(dir, ".ocr-extract-*")); err != nil || len(files) != 0 {
		t.Fatalf("temporary outputs not removed: %v, %v", files, err)
	}
}

func TestExtractStdinCannotOverwriteRedirectedFile(t *testing.T) {
	path := testfixture.PDF(t, "01-relatorio-nativo.pdf")
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	destination := filepath.Join(t.TempDir(), "alias")
	if err := os.Link(path, destination); err != nil {
		t.Fatal(err)
	}
	err = runExtract([]string{"-input", "-", "-output", destination}, file, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "mesmo arquivo") {
		t.Fatalf("redirected stdin collision: %v", err)
	}
	if _, err := file.Read(make([]byte, 1)); err != nil {
		t.Fatalf("stdin was closed: %v", err)
	}
}

func TestLayoutWriterMatchesOriginalJSON(t *testing.T) {
	doc := pdfextract.Document{
		Source: "<&>\u2028\u2029", Format: "pdf", FormatVersion: "document-pages/1",
		Pages: []pdfextract.Page{
			{Number: 1, Markdown: "<>&", Images: []pdfextract.Image{}},
			{Number: 2, Markdown: "ação", Metadata: pdfextract.PageMetadata{Width: 123.5}},
		},
	}
	expected, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	stats := pdfextract.StreamInfo{Source: doc.Source, Format: doc.Format, FormatVersion: doc.FormatVersion}
	w, err := newLayoutWriter(&got, stats)
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range doc.Pages {
		if err := w.writePage(page); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.finish(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), append(expected, '\n')) {
		t.Fatalf("JSON differs\ngot:\n%s\nwant:\n%s", got.String(), expected)
	}
}

func TestMarkdownPageBoundary(t *testing.T) {
	var out bytes.Buffer
	w := markdownOutput{dst: &out}
	if err := w.writePage(pdfextract.Page{Number: 1, Markdown: "first\n\n"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "first\n" {
		t.Fatalf("first page was not visible with its newline: %q", out.String())
	}
	for _, page := range []pdfextract.Page{{Number: 2}, {Number: 3, Markdown: "third"}, {Number: 4}} {
		if err := w.writePage(page); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.finish(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "first\n\n\nthird\n" {
		t.Fatalf("Markdown page spacing differs: %q", got)
	}
	w = markdownOutput{dst: rejectingMarkdownWriter{}}
	if err := w.writePage(pdfextract.Page{Number: 1, Markdown: "first"}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short stdout write: %v", err)
	}
}

type rejectingMarkdownWriter struct{}

func (rejectingMarkdownWriter) Write([]byte) (int, error) {
	return 0, nil
}

func cliSourceFixture(t *testing.T, format string) string {
	t.Helper()
	if format == "pdf" {
		return testfixture.PDF(t, "06-somente-imagem.pdf")
	}
	path := filepath.Join(t.TempDir(), "fixture."+format)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	switch format {
	case "docx":
		z := zip.NewWriter(f)
		parts := map[string]string{
			"_rels/.rels":         `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="m" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
			"[Content_Types].xml": `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
			"word/document.xml":   `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>Primeira</w:t><w:br w:type="page"/><w:t>Segunda</w:t></w:r></w:p></w:body></w:document>`,
		}
		for name, content := range parts {
			w, err := z.Create(name)
			if err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, content); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
		}
		err = z.Close()
	case "png":
		err = png.Encode(f, image.NewGray(image.Rect(0, 0, 2, 2)))
	case "jpeg":
		err = jpeg.Encode(f, image.NewGray(image.Rect(0, 0, 2, 2)), nil)
	}
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

func readTestOutput(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
