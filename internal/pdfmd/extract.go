// Package pdfmd extracts native PDF text and visible image occurrences.
// It never invokes OCR or decodes image pixels during extraction.
package pdfmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"path/filepath"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfimage"
	"github.com/juliosouzam/pdf-extract/internal/pdflayout"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
	"github.com/juliosouzam/pdf-extract/internal/pdftext"
)

// Stream extracts PDF pages in source order. Its methods must be called serially.
type Stream struct {
	raw     *pdfraw.Document
	options Options
	next    func() (document.Page, error, bool)
	stop    func()
}

// OpenStream opens a PDF from a bounded random-access source. Page extraction
// and document-wide layout preparation start on the first call to Next.
func OpenStream(src io.ReaderAt, size int64, opts Options) (*Stream, error) {
	options, err := opts.normalized()
	if err != nil {
		return nil, err
	}
	raw, err := pdfraw.OpenReaderAt(src, size, pdfraw.Options{
		MaxBytes: options.MaxBytes, MaxDecodedBytes: options.MaxDecodedBytes, Password: options.Password,
	})
	if err != nil {
		return nil, fmt.Errorf("ler PDF: %w", err)
	}
	options.Password = ""
	return &Stream{raw: raw, options: options}, nil
}

func (s *Stream) Next() (document.Page, error) {
	if s.raw == nil {
		return document.Page{}, fs.ErrClosed
	}
	if s.next == nil {
		s.next, s.stop = iter.Pull2(s.streamPages)
	}
	page, err, ok := s.next()
	if !ok {
		return document.Page{}, io.EOF
	}
	return page, err
}

func (s *Stream) Close() error {
	if s.stop != nil {
		s.stop()
		s.next, s.stop = nil, nil
	}
	s.raw = nil
	return nil
}

func (s *Stream) streamPages(yield func(document.Page, error) bool) {
	opts := pdflayout.Options{Columns: s.options.Columns, KeepRunning: s.options.KeepRunning, Tables: s.options.Tables}
	exporter := pdfimage.NewExporter(s.raw)
	stats, err := s.prepareLayout(opts, exporter)
	if err != nil {
		yield(document.Page{}, err)
		return
	}
	var scratch []document.Span
	err = s.raw.WalkPages(func(descriptor pdfraw.Page) error {
		page, nextScratch, err := pdftext.ExtractNativePage(s.raw, descriptor, exporter, scratch)
		scratch = nextScratch
		if err != nil {
			return fmt.Errorf("extrair página %d: %w", descriptor.Number, err)
		}
		pdflayout.BuildPage(&page, opts, stats)
		if !yield(page, nil) {
			return fs.ErrClosed
		}
		s.raw.ResetPageCache()
		return nil
	})
	if err != nil && err != fs.ErrClosed {
		yield(document.Page{}, fmt.Errorf("percorrer páginas PDF: %w", err))
	}
}

func (s *Stream) prepareLayout(opts pdflayout.Options, exporter *pdfimage.Exporter) (pdflayout.LayoutStats, error) {
	acc := pdflayout.NewStats()
	if err := s.scanPages(exporter, acc.Add); err != nil {
		return pdflayout.LayoutStats{}, fmt.Errorf("preparar stream PDF: %w", err)
	}
	stats := acc.Finalize()
	if !opts.KeepRunning {
		running := pdflayout.NewRunningStats(stats.Body)
		if err := s.scanPages(exporter, func(page *document.Page) { running.Add(page, opts) }); err != nil {
			return pdflayout.LayoutStats{}, fmt.Errorf("preparar cabeçalhos do stream PDF: %w", err)
		}
		stats.RepeatedLines = running.Finalize()
	}
	return stats, nil
}

func (s *Stream) scanPages(exporter *pdfimage.Exporter, visit func(*document.Page)) error {
	var scratch []document.Span
	return s.raw.WalkPages(func(descriptor pdfraw.Page) error {
		page, nextScratch, err := pdftext.ExtractNativePage(s.raw, descriptor, exporter, scratch)
		scratch = nextScratch
		if err != nil {
			return fmt.Errorf("extrair página %d: %w", descriptor.Number, err)
		}
		visit(&page)
		s.raw.ResetPageCache()
		return nil
	})
}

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
