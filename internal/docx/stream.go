package docx

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

// Stream reads DOCX pages in source order. Its methods must be called serially.
type Stream struct {
	next func() (document.Page, error, bool)
	stop func()
}

// OpenStream indexes the ZIP package. The first call to Next scans the main
// part to determine page and section boundaries before delivering pages.
func OpenStream(src io.ReaderAt, size, expandedLimit int64) (*Stream, error) {
	p, main, links, err := openPackage(src, size, expandedLimit)
	if err != nil {
		return nil, err
	}
	next, stop := iter.Pull2(func(yield func(document.Page, error) bool) {
		streamPages(p, main, links, expandedLimit, yield)
	})
	return &Stream{next: next, stop: stop}, nil
}

func (s *Stream) Next() (document.Page, error) {
	if s.next == nil {
		return document.Page{}, fs.ErrClosed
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
	return nil
}

func streamPages(p parts, main string, links map[string]relationship, expandedLimit int64, yield func(document.Page, error) bool) {
	limit, mediaLimit := min(expandedLimit, 32<<20), min(expandedLimit, 128<<20)
	index := bodyReader{limit: limit, indexOnly: true}
	if err := readBodyPart(p[main], &index); err != nil {
		yield(document.Page{}, fmt.Errorf("read %s: %w", main, err))
		return
	}
	sections := index.sections
	inheritSectionReferences(p, main, links, sections)
	sectionIndex := 0
	state := linkedState{
		mediaLimit: mediaLimit, remainingText: index.limit, remainingItems: 250000,
		relationships: make(map[string]map[string]relationship),
	}
	stopped := false
	body := bodyReader{parts: p, main: main, links: links, limit: limit, mediaLimit: mediaLimit, skipSections: true}
	body.emit = func(page document.Page, notes []noteRef) error {
		if index.page.Number == 1 && len(sections) == 1 {
			page.Pagination = "docx_logical"
		}
		headers := make(map[string][]supplementParagraph)
		noteCache := make(map[string]map[string][]supplementParagraph)
		state.media = make(map[linkedMediaKey]document.Image)
		if err := augmentPage(p, main, links, &page, sections, &sectionIndex, notes, headers, noteCache, &state); err != nil {
			return err
		}
		state.media = nil
		if !yield(page, nil) {
			stopped = true
			return fs.ErrClosed
		}
		return nil
	}
	if err := readBodyPart(p[main], &body); err != nil && !stopped {
		yield(document.Page{}, fmt.Errorf("read %s: %w", main, err))
	}
}

func readBodyPart(f *zip.File, b *bodyReader) error {
	if f == nil {
		return errors.New("missing DOCX main part")
	}
	if f.UncompressedSize64 > _xmlLimit {
		return fmt.Errorf("DOCX part exceeds size limit: %s", f.Name)
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	// Read to the end to check the ZIP size and checksum. On early stop the
	// page iterator unwinds and closes the part before the source is closed.
	part := &io.LimitedReader{R: r, N: int64(f.UncompressedSize64) + 1}
	if err := b.read(part); err != nil {
		return err
	}
	if part.N != 1 {
		return errors.New("inconsistent expanded size")
	}
	return nil
}
