// Package pdfmd extracts native PDF text and visible image occurrences.
// It never invokes OCR or decodes image pixels during extraction.
package pdfmd

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfimage"
	"github.com/juliosouzam/pdf-extract/internal/pdflayout"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
	"github.com/juliosouzam/pdf-extract/internal/pdftext"
)

type Options struct {
	Columns         string
	KeepRunning     bool
	Tables          bool
	MaxBytes        int64
	MaxDecodedBytes int64
	Password        string
}

func (o Options) normalized() (Options, error) {
	if o.Columns == "" {
		o.Columns = "auto"
	}
	if o.Columns != "auto" && o.Columns != "1" && o.Columns != "2" {
		return o, errors.New("columns must be auto, 1 or 2")
	}
	if o.MaxBytes < 0 || o.MaxDecodedBytes < 0 {
		return o, errors.New("PDF limits must not be negative")
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 128 << 20
	}
	if o.MaxDecodedBytes == 0 {
		o.MaxDecodedBytes = 256 << 20
	}
	if o.MaxBytes > 2<<30 || o.MaxDecodedBytes > 2<<30 {
		return o, errors.New("PDF limits must be at most 2 GiB")
	}
	return o, nil
}

func ExtractBytes(data []byte, name string, opts Options) (*document.Document, error) {
	if data == nil {
		return nil, errors.New("PDF input must not be nil")
	}
	options, err := opts.normalized()
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > options.MaxBytes {
		return nil, fmt.Errorf("PDF exceeds configured byte limit of %d", options.MaxBytes)
	}
	raw, err := pdfraw.OpenBytes(data, pdfraw.Options{MaxBytes: options.MaxBytes, MaxDecodedBytes: options.MaxDecodedBytes, Password: options.Password})
	if err != nil {
		return nil, fmt.Errorf("ler PDF: %w", err)
	}
	pageTree, err := raw.Pages()
	if err != nil {
		return nil, fmt.Errorf("ler árvore de páginas: %w", err)
	}
	exporter := pdfimage.NewExporter(raw)
	pages, err := pdftext.ExtractNativeWithExporter(raw, pageTree, exporter)
	if err != nil {
		return nil, fmt.Errorf("extrair texto nativo: %w", err)
	}
	doc := &document.Document{Source: filepath.Base(name), FormatVersion: "native-pdf-layout/2", Pages: pages}
	if err := pdflayout.Build(doc, pdflayout.Options{Columns: options.Columns, KeepRunning: options.KeepRunning, Tables: options.Tables}); err != nil {
		return nil, err
	}
	return doc, nil
}
