package pdfextract

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/docx"
	"github.com/juliosouzam/pdf-extract/internal/markdown"
	"github.com/juliosouzam/pdf-extract/internal/pageclass"
	"github.com/juliosouzam/pdf-extract/internal/pdfmd"
)

const _documentFormatVersion = "document-pages/1"

// Options configures native layout and resource ceilings. The zero value uses
// automatic columns, tables and running headers, a 128 MiB input limit and
// a 256 MiB limit for expanded content.
type Options struct {
	Columns         string
	OmitRunning     bool
	DisableTables   bool
	MaxBytes        int64
	MaxDecodedBytes int64
	Password        string `json:"-"` // Raw legacy PDF password bytes; R3 uses at most 32.
}

// Load reads a PDF, DOCX, PNG or JPEG identified by its contents.
func Load(path string) (*Document, error) {
	return Options{}.Load(path)
}

// Load reads the entire document using these options.
func (o Options) Load(path string) (*Document, error) {
	o, err := o.normalized()
	if err != nil {
		return nil, err
	}
	data, err := readSnapshot(path, o.MaxBytes)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	format, err := detectFormat(data)
	if err != nil {
		return nil, err
	}
	var raw *document.Document
	switch format {
	case "docx":
		raw, err = docx.Extract(bytes.NewReader(data), int64(len(data)), name, o.MaxDecodedBytes)
	case "png", "jpeg":
		var page document.Page
		page, format, err = rasterPage(bytes.NewReader(data), int64(len(data)), o.MaxDecodedBytes)
		raw = &document.Document{Source: name, Pages: []document.Page{page}}
	default:
		raw, err = pdfmd.ExtractBytes(data, name, o.pdfOptions())
	}
	if err != nil {
		return nil, fmt.Errorf("extrair %s: %w", name, err)
	}
	d := &Document{Source: name, Format: format, FormatVersion: _documentFormatVersion, Warnings: raw.Warnings, Pages: make([]Page, len(raw.Pages))}
	var classifier pageclass.Classifier
	for i := range raw.Pages {
		d.Pages[i] = extractedPage(&raw.Pages[i], &classifier)
	}
	return d, nil
}

func (o Options) normalized() (Options, error) {
	if o.MaxBytes == 0 {
		o.MaxBytes = 128 << 20
	}
	if o.MaxDecodedBytes == 0 {
		o.MaxDecodedBytes = 256 << 20
	}
	if o.MaxBytes < 1 || o.MaxBytes > 2<<30 || o.MaxDecodedBytes < 1 || o.MaxDecodedBytes > 2<<30 {
		return o, errors.New("document byte limits must be positive and at most 2 GiB")
	}
	if o.Columns != "" && o.Columns != "auto" && o.Columns != "1" && o.Columns != "2" {
		return o, errors.New("columns must be auto, 1 or 2")
	}
	return o, nil
}

func (o Options) pdfOptions() pdfmd.Options {
	return pdfmd.Options{
		Columns: o.Columns, KeepRunning: !o.OmitRunning, Tables: !o.DisableTables,
		MaxBytes: o.MaxBytes, MaxDecodedBytes: o.MaxDecodedBytes, Password: o.Password,
	}
}

func detectFormat(data []byte) (string, error) {
	switch {
	case bytes.HasPrefix(data, []byte("PK\x03\x04")), bytes.HasPrefix(data, []byte("PK\x05\x06")):
		return "docx", nil
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "png", nil
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "jpeg", nil
	case bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")):
		return "", errors.New("contêiner OLE (.doc binário ou Office criptografado) sem suporte")
	default:
		return "pdf", nil
	}
}

func openDocumentFile(path string, limit int64) (*os.File, int64, error) {
	// Check the path before Open so a named pipe cannot block the loader.
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("not a regular document: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	info, err = f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	size := info.Size()
	if !info.Mode().IsRegular() || size < 0 || size > limit || int64(int(size)) != size || int(size) < 0 {
		_ = f.Close()
		return nil, 0, fmt.Errorf("document exceeds size limit or is not a regular file: %s", path)
	}
	return f, size, nil
}

func readSnapshot(path string, limit int64) ([]byte, error) {
	f, size, err := openDocumentFile(path, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, int(size))
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, fmt.Errorf("read document: %w", err)
	}
	var extra [1]byte
	if n, err := f.Read(extra[:]); n != 0 || err != io.EOF {
		if err != nil && err != io.EOF {
			return nil, err
		}
		return nil, errors.New("document size changed while loading")
	}
	return data, nil
}

func rasterPage(src io.ReaderAt, size, maxDecoded int64) (document.Page, string, error) {
	cfg, format, err := image.DecodeConfig(io.NewSectionReader(src, 0, size))
	if err != nil {
		return document.Page{}, "", err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 12000 || cfg.Height > 12000 {
		return document.Page{}, "", errors.New("image dimensions exceed limits")
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if pixels > 24_000_000 || pixels > maxDecoded/8 {
		return document.Page{}, "", errors.New("image exceeds decoded byte limit")
	}
	// Validate the raster before reporting a successful extraction.
	if _, _, err := image.Decode(io.NewSectionReader(src, 0, size)); err != nil {
		return document.Page{}, "", err
	}
	im := document.NewImage("p1-i1", "image/"+format, cfg.Width, cfg.Height, func() (io.ReadCloser, error) {
		return io.NopCloser(io.NewSectionReader(src, 0, size)), nil
	})
	im.Bounds = &document.Box{Width: float64(cfg.Width), Height: float64(cfg.Height)}
	im.SourceOrder = 1
	p := document.Page{Number: 1, Width: im.Bounds.Width, Height: im.Bounds.Height, Pagination: "raster", Images: []document.Image{im}}
	return p, format, nil
}

func extractedPage(p *document.Page, classifier *pageclass.Classifier) Page {
	result := classifier.Classify(p)
	unit := ""
	switch p.Pagination {
	case "pdf":
		unit = "pt"
	case "raster":
		unit = "px"
	}
	images := p.Images
	if images == nil {
		images = []Image{}
	}
	partial := p.Partial || result.OCRStatus != "none"
	for _, img := range images {
		if img.Error != "" {
			partial = true
			break
		}
	}
	return Page{
		Number: p.Number, Markdown: markdown.RenderPage(p), Images: images, NeedsOCR: result.OCRStatus == "required",
		Metadata: PageMetadata{
			Type: PageType(result.Type), OCRStatus: result.OCRStatus, Reason: result.Reason,
			Pagination: p.Pagination, Width: p.Width, Height: p.Height, Unit: unit, Rotation: p.Rotation,
			TextAreaPct: result.TextAreaPct, ImageAreaPct: result.ImageAreaPct, BlankNative: p.BlankNative,
			Partial: partial, Warnings: p.Warnings, Spans: p.Spans, Blocks: p.Blocks,
		},
	}
}
