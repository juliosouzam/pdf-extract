package pdfextract

import (
	"errors"
	"io"
	"io/fs"
	"sync"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

// streamImages owns only one page's image sources and readers. Expiration
// clears both, including through any copies the caller kept of an Image.
type streamImages struct {
	mu      sync.Mutex
	images  []Image
	readers map[*streamImageReader]struct{}
}

func bindStreamImages(images []Image) (*streamImages, []Image) {
	scope := &streamImages{images: images, readers: make(map[*streamImageReader]struct{})}
	bound := make([]Image, len(images))
	for i, img := range images {
		bound[i] = document.WithImageOpener(img, func() (io.ReadCloser, error) {
			return scope.open(i)
		})
	}
	return scope, bound
}

func (s *streamImages) open(index int) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.images == nil {
		return nil, fs.ErrClosed
	}
	src, err := s.images[index].Open()
	if err != nil {
		return nil, err
	}
	r := &streamImageReader{scope: s, src: src}
	s.readers[r] = struct{}{}
	return r, nil
}

func (s *streamImages) expire() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for r := range s.readers {
		if err := r.close(); err != nil {
			errs = append(errs, err)
		}
	}
	s.readers = nil
	s.images = nil
	return errors.Join(errs...)
}

type streamImageReader struct {
	scope *streamImages
	src   io.ReadCloser
}

func (r *streamImageReader) Read(p []byte) (int, error) {
	r.scope.mu.Lock()
	defer r.scope.mu.Unlock()
	if r.src == nil {
		return 0, fs.ErrClosed
	}
	return r.src.Read(p)
}

func (r *streamImageReader) Close() error {
	r.scope.mu.Lock()
	defer r.scope.mu.Unlock()
	return r.close()
}

func (r *streamImageReader) close() error {
	if r.src == nil {
		return nil
	}
	err := r.src.Close()
	r.src = nil
	delete(r.scope.readers, r)
	return err
}
