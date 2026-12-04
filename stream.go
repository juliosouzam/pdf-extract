package pdfextract

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/docx"
	"github.com/juliosouzam/pdf-extract/internal/pageclass"
	"github.com/juliosouzam/pdf-extract/internal/pdfmd"
)

type pageCursor interface {
	Next() (document.Page, error)
	Close() error
}

// StreamInfo identifies the input and public page contract used by a stream.
type StreamInfo struct {
	Source        string
	Format        string
	FormatVersion string
}

// PageStream reads the pages of one document in source order. It must not be
// copied. Call Close when stopping before Next returns an error.
type PageStream struct {
	mu         sync.Mutex
	source     *os.File
	cursor     pageCursor
	info       StreamInfo
	classifier pageclass.Classifier
	images     *streamImages
	terminal   error
	temporary  string
}

// LoadStream opens a PDF, DOCX, PNG or JPEG for reading one page at a time.
// The source contents must remain stable while the stream is open.
func LoadStream(path string) (*PageStream, error) {
	return Options{}.LoadStream(path)
}

// LoadStream opens a document for page-by-page extraction with these options.
func (o Options) LoadStream(path string) (*PageStream, error) {
	o, err := o.normalized()
	if err != nil {
		return nil, err
	}
	f, size, err := openDocumentFile(path, o.MaxBytes)
	if err != nil {
		return nil, err
	}
	return o.openPageStream(filepath.Base(path), f, size, "")
}

// LoadStreamReader copies a bounded reader to a private temporary file and
// returns a page stream over that stable random-access source. The caller
// retains ownership of r, which is never closed by this function or stream.
func LoadStreamReader(name string, r io.Reader) (*PageStream, error) {
	return Options{}.LoadStreamReader(name, r)
}

// LoadStreamReader copies a bounded reader using these options and opens it
// for page-by-page extraction. The temporary file is removed on every failure,
// EOF, or Close call.
func (o Options) LoadStreamReader(name string, r io.Reader) (*PageStream, error) {
	o, err := o.normalized()
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errors.New("nil document reader")
	}
	name = streamName(name)
	file, err := os.CreateTemp("", "pdf-extract-stream-")
	if err != nil {
		return nil, fmt.Errorf("create stream temporary file: %w", err)
	}
	tempPath := file.Name()
	n, err := io.Copy(file, io.LimitReader(r, o.MaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("ler %s: %w", name, errors.Join(err, closeStreamSource(file, tempPath)))
	}
	if n > o.MaxBytes {
		err := fmt.Errorf("%s exceeds size limit of %d bytes", name, o.MaxBytes)
		return nil, errors.Join(err, closeStreamSource(file, tempPath))
	}
	return o.openPageStream(name, file, n, tempPath)
}

func streamName(name string) string {
	if name == "" {
		return "stream"
	}
	return filepath.Base(name)
}

func (o Options) openPageStream(name string, file *os.File, size int64, temporary string) (*PageStream, error) {
	src := io.NewSectionReader(file, 0, size)
	cursor, format, err := o.openCursor(src, size)
	if err != nil {
		return nil, fmt.Errorf("extrair %s: %w", name, errors.Join(err, closeStreamSource(file, temporary)))
	}
	return &PageStream{
		source: file, cursor: cursor, temporary: temporary,
		info: StreamInfo{Source: name, Format: format, FormatVersion: _documentFormatVersion},
	}, nil
}

// Info reports the metadata identified when the stream was opened.
func (s *PageStream) Info() StreamInfo {
	return s.info
}

func closeStreamSource(file *os.File, temporary string) error {
	err := file.Close()
	if temporary != "" {
		err = errors.Join(err, os.Remove(temporary))
	}
	return err
}

func (o Options) openCursor(src io.ReaderAt, size int64) (pageCursor, string, error) {
	var head [8]byte
	if _, err := src.ReadAt(head[:min(int64(len(head)), size)], 0); err != nil {
		return nil, "", fmt.Errorf("read document header: %w", err)
	}
	format, err := detectFormat(head[:min(int64(len(head)), size)])
	if err != nil {
		return nil, "", err
	}
	switch format {
	case "docx":
		cursor, err := docx.OpenStream(src, size, o.MaxDecodedBytes)
		return cursor, format, err
	case "png", "jpeg":
		return &rasterCursor{src: src, size: size, maxDecoded: o.MaxDecodedBytes}, format, nil
	default:
		cursor, err := pdfmd.OpenStream(src, size, o.pdfOptions())
		return cursor, format, err
	}
}

// Next ends access to the preceding page's images and returns the next page.
// It returns io.EOF at the end or an extraction error. Both close the stream.
// After an explicit early Close, Next returns fs.ErrClosed.
func (s *PageStream) Next() (Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cursor == nil {
		if s.terminal != nil {
			return Page{}, s.terminal
		}
		return Page{}, fs.ErrClosed
	}
	if err := s.releaseImages(); err != nil {
		return Page{}, s.finish(err)
	}
	raw, err := s.cursor.Next()
	if err != nil {
		return Page{}, s.finish(err)
	}
	page := extractedPage(&raw, &s.classifier)
	if len(page.Images) != 0 {
		s.images, page.Images = bindStreamImages(page.Images)
	}
	return page, nil
}

// Close releases the source and invalidates the current page's image readers.
// It is safe to call Close more than once.
func (s *PageStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.close()
}

func (s *PageStream) finish(err error) error {
	closeErr := s.close()
	if err == io.EOF {
		if closeErr != nil {
			err = closeErr
		}
	} else if closeErr != nil {
		err = errors.Join(err, closeErr)
	}
	if err != io.EOF {
		err = fmt.Errorf("extrair %s: %w", s.info.Source, err)
	}
	s.terminal = err
	return err
}

func (s *PageStream) close() error {
	if s.cursor == nil {
		return nil
	}
	err := errors.Join(s.releaseImages(), s.cursor.Close(), closeStreamSource(s.source, s.temporary))
	s.temporary = ""
	s.cursor = nil
	s.source = nil
	s.classifier = pageclass.Classifier{}
	return err
}

func (s *PageStream) releaseImages() error {
	if s.images == nil {
		return nil
	}
	err := s.images.expire()
	s.images = nil
	return err
}

type rasterCursor struct {
	src              io.ReaderAt
	size, maxDecoded int64
}

func (r *rasterCursor) Next() (document.Page, error) {
	if r.src == nil {
		return document.Page{}, io.EOF
	}
	page, _, err := rasterPage(r.src, r.size, r.maxDecoded)
	r.src = nil
	if err != nil {
		return document.Page{}, fmt.Errorf("ler imagem: %w", err)
	}
	return page, err
}

func (r *rasterCursor) Close() error {
	r.src = nil
	return nil
}
