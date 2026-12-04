package main

import (
	"fmt"
	"io"
	"strings"

	pdfextract "github.com/juliosouzam/pdf-extract"
)

// markdownOutput writes each page with a final newline. Extra trailing
// newlines become separators only if more text follows.
type markdownOutput struct {
	dst     io.Writer
	markers bool
	written int64
	pending int
	ended   bool
}

func (w *markdownOutput) writePage(page pdfextract.Page) error {
	if w.markers {
		if err := w.text(fmt.Sprintf("<!-- page: %d -->\n\n", page.Number)); err != nil {
			return err
		}
	}
	if page.NeedsOCR {
		if err := w.text(fmt.Sprintf("> Página %d — OCR necessário.\n\n", page.Number)); err != nil {
			return err
		}
	} else if page.Metadata.OCRStatus == "review" {
		if err := w.text(fmt.Sprintf("> Página %d — revisão visual recomendada.\n\n", page.Number)); err != nil {
			return err
		}
	}
	if page.Markdown != "" {
		if err := w.text(page.Markdown); err != nil {
			return err
		}
		w.pending++
		if !strings.HasSuffix(page.Markdown, "\n") {
			w.pending++
		}
	}
	if !w.ended && w.written > 0 && w.pending > 0 {
		w.pending--
		w.ended = true
		return w.write("\n")
	}
	return nil
}

func (w *markdownOutput) text(text string) error {
	body := strings.TrimRight(text, "\n")
	if body != "" {
		if w.pending > 0 {
			if err := w.write(strings.Repeat("\n", w.pending)); err != nil {
				return err
			}
		}
		w.pending = 0
		w.ended = false
		if err := w.write(body); err != nil {
			return err
		}
	}
	w.pending += len(text) - len(body)
	return nil
}

func (w *markdownOutput) finish() error {
	if w.written == 0 {
		return w.write("\n")
	}
	return nil
}

func (w *markdownOutput) write(text string) error {
	n, err := io.WriteString(w.dst, text)
	w.written += int64(n)
	if err == nil && n != len(text) {
		return io.ErrShortWrite
	}
	return err
}
