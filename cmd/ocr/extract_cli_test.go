package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pdfextract "github.com/juliosouzam/pdf-extract"
	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func TestExtractReportsRequiredOCRAndPreservesMarkdown(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := runExtract([]string{
		"-input", testfixture.PDF(t, "06-somente-imagem.pdf"),
	}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("default extract: %v", err)
	}
	if !strings.Contains(stdout.String(), "OCR necessário") {
		t.Fatalf("Markdown lacks OCR notice: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "OCR necessário nas páginas [1]") {
		t.Fatalf("stderr lacks page list: %q", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	err = runExtract([]string{
		"-input", testfixture.PDF(t, "06-somente-imagem.pdf"),
		"-require-complete",
	}, nil, &stdout, &stderr)
	if !errors.Is(err, errPartialExtraction) {
		t.Fatalf("require-complete error = %v", err)
	}
	if stdout.Len() == 0 {
		t.Fatal("require-complete discarded recovered Markdown")
	}
}

func TestReadPasswordFileRemovesOneFinalLineBreak(t *testing.T) {
	path := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(path, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readPasswordFile(path)
	if err != nil || got != "secret" {
		t.Fatalf("password = %q, err=%v", got, err)
	}
	if err := os.WriteFile(path, []byte("secret\n\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = readPasswordFile(path)
	if err != nil || got != "secret\n" {
		t.Fatalf("preserved password newline = %q, err=%v", got, err)
	}
}

func TestExtractWithLocalPasswordFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "credential")
	if err := os.WriteFile(f, []byte("test-owner\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	src := testfixture.EncryptedPDF(t, "restricted-r3.pdf")
	var stdout, stderr bytes.Buffer
	if err := run([]string{"extract", "-input", src, "-password-file", f}, nil, &stdout, &stderr); err != nil || !strings.Contains(stdout.String(), "Permission sample") {
		t.Fatalf("output = %q, err = %v", stdout.String(), err)
	}
	if err := run([]string{"extract", "-input", src, "-password-file", f, "-output", f}, nil, &stdout, &stderr); err == nil {
		t.Fatal("accepted the credential file as output")
	}
	if data, err := os.ReadFile(f); err != nil || string(data) != "test-owner\r\n" {
		t.Fatal("credential file changed")
	}
}

func TestExportJSONFailsWithoutReplacingPreviousJSON(t *testing.T) {
	dir := t.TempDir()
	layout := filepath.Join(dir, "document.json")
	previous := []byte("previous JSON\n")
	if err := os.WriteFile(layout, previous, 0600); err != nil {
		t.Fatal(err)
	}
	assetDir := filepath.Join(dir, "document.images")
	if err := os.WriteFile(assetDir, []byte("directory collision"), 0600); err != nil {
		t.Fatal(err)
	}
	input := testfixture.PDF(t, "06-somente-imagem.pdf")
	if err := runExtract([]string{"-input", input, "-layout-json", layout}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("asset directory collision was accepted")
	}
	got, err := os.ReadFile(layout)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(previous) {
		t.Fatalf("previous JSON changed: %q", got)
	}
}

func TestExportJSONKeepsImageReadFailuresInJSON(t *testing.T) {
	dir := t.TempDir()
	layout := filepath.Join(dir, "document.json")
	page := pdfextract.Page{Number: 1, Images: []pdfextract.Image{
		document.NewImage("broken", "image/png", 1, 1, func() (io.ReadCloser, error) {
			return nil, errors.New("decoder failed")
		}),
	}}
	if err := exportPageImages(imageDirectory(layout), &page, make(map[string]string)); err != nil {
		t.Fatalf("read failure should be recoverable: %v", err)
	}
	if page.Images[0].Error != "decoder failed" || !page.Metadata.Partial {
		t.Fatalf("image failure not recorded: %+v", page)
	}
	var raw bytes.Buffer
	encoder, err := newLayoutWriter(&raw, pdfextract.StreamInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if err := encoder.writePage(page); err != nil {
		t.Fatal(err)
	}
	if err := encoder.finish(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw.String(), "decoder failed") {
		t.Fatalf("JSON lacks decoder error: %s", raw.String())
	}
}

func TestExtractJSONPublishesImageSidecar(t *testing.T) {
	dir := t.TempDir()
	layout := filepath.Join(dir, "document.json")
	markdown := filepath.Join(dir, "document.md")
	var stdout, stderr bytes.Buffer
	err := runExtract([]string{
		"-input", testfixture.PDF(t, "06-somente-imagem.pdf"),
		"-layout-json", layout,
		"-output", markdown,
		"-require-complete",
	}, nil, &stdout, &stderr)
	if !errors.Is(err, errPartialExtraction) {
		t.Fatalf("JSON extract: %v", err)
	}
	if out := string(readTestOutput(t, markdown)); stdout.Len() != 0 || !strings.Contains(out, "OCR necessário") {
		t.Fatalf("unexpected Markdown output: file=%q stdout=%q", out, &stdout)
	}
	raw, err := os.ReadFile(layout)
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Pages []struct {
			Images []struct {
				Path string `json:"path"`
			} `json:"images"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	if len(value.Pages) != 1 || len(value.Pages[0].Images) == 0 {
		t.Fatalf("JSON pages/images = %+v", value)
	}
	path := filepath.Join(dir, value.Pages[0].Images[0].Path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("sidecar %q: %v", path, err)
	}
	if len(data) == 0 {
		t.Fatal("sidecar image is empty")
	}
}

func TestExtractPagesPreservesSourceOrder(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := runExtract([]string{
		"-input", testfixture.PDF(t, "01-relatorio-nativo.pdf"),
		"-pages", "2",
	}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("page selection: %v", err)
	}
	if strings.Contains(stdout.String(), "Extração de PDFs nativos") {
		t.Fatal("page 1 leaked into selected output")
	}
	if !strings.Contains(stdout.String(), "Caracteres e conteúdo literal") {
		t.Fatal("selected page missing from output")
	}
}
