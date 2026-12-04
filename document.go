// Package pdfextract loads native documents into ordered pages. Load takes a
// bounded snapshot and keeps images readable after source removal. LoadStream
// reads pages from an open file and scopes image access to the current page.
package pdfextract

import (
	"encoding/json"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

// ErrEncrypted identifies a PDF requiring Standard Security Handler authentication.
var ErrEncrypted = pdfraw.ErrEncrypted

// ErrPasswordRequired identifies an encrypted PDF loaded without a password.
var ErrPasswordRequired = pdfraw.ErrPasswordRequired

// ErrPasswordIncorrect identifies a password that does not authenticate the PDF.
var ErrPasswordIncorrect = pdfraw.ErrPasswordIncorrect

// ErrPermissionDenied identifies a user password that lacks extraction permission.
var ErrPermissionDenied = pdfraw.ErrPermissionDenied

// ErrUnsupportedCipher identifies an encrypted PDF cipher unsupported by the reader.
var ErrUnsupportedCipher = pdfraw.ErrUnsupportedCipher

// Image is one occurrence on a page. Open returns a new reader each time.
type Image = document.Image

type Box = document.Box
type Span = document.Span
type Block = document.Block

// PageType classifies the composition of a page. The zero value is encoded as
// null for a blank page or one whose composition could not be determined.
type PageType string

const (
	PageText    PageType = "Text"
	PageMixed   PageType = "mixed"
	PageScanned PageType = "scanned"
)

func (t PageType) MarshalJSON() ([]byte, error) {
	if t == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(t))
}

// PageMetadata records how the page was separated and classified. Coverage
// uses the union of visible areas. A nil percentage means it was not measurable.
type PageMetadata struct {
	Type         PageType `json:"type"`
	OCRStatus    string   `json:"ocr_status"`
	Reason       string   `json:"reason,omitempty"`
	Pagination   string   `json:"pagination"`
	Width        float64  `json:"width,omitempty"`
	Height       float64  `json:"height,omitempty"`
	Unit         string   `json:"unit,omitempty"`
	Rotation     int      `json:"rotation,omitempty"`
	TextAreaPct  *float64 `json:"text_area_pct,omitempty"`
	ImageAreaPct *float64 `json:"image_area_pct,omitempty"`
	BlankNative  bool     `json:"blank_native,omitempty"`
	Partial      bool     `json:"partial,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	Spans        []Span   `json:"spans,omitempty"`
	Blocks       []Block  `json:"blocks,omitempty"`
}

// Page contains only its own native Markdown. Images is empty when the page
// has no image occurrences. Number is one-based.
type Page struct {
	Number   int          `json:"number"`
	Markdown string       `json:"markdown"`
	Images   []Image      `json:"images"`
	NeedsOCR bool         `json:"needs_ocr"`
	Metadata PageMetadata `json:"metadata"`
}

// Document contains every page in document order, including empty pages.
type Document struct {
	Source        string   `json:"source"`
	Format        string   `json:"format"`
	FormatVersion string   `json:"format_version"`
	Pages         []Page   `json:"pages"`
	Warnings      []string `json:"warnings,omitempty"`
}
