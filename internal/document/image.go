package document

import (
	"errors"
	"io"
)

// Point is in the displayed coordinate system of the page.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Image describes one occurrence. Bounds are in page coordinates, while
// Width and Height describe the pixels of the exported image. Path is set
// only by a file exporter. An unavailable occurrence retains its Error.
type Image struct {
	ID          string  `json:"id"`
	MediaType   string  `json:"media_type,omitempty"`
	Width       int     `json:"width,omitempty"`
	Height      int     `json:"height,omitempty"`
	Bounds      *Box    `json:"bounds,omitempty"`
	SourceOrder int     `json:"source_order,omitempty"`
	Path        string  `json:"path,omitempty"`
	Error       string  `json:"error,omitempty"`
	Polygon     []Point `json:"-"`
	open        func() (io.ReadCloser, error)
}

func NewImage(id, mediaType string, width, height int, open func() (io.ReadCloser, error)) Image {
	return Image{ID: id, MediaType: mediaType, Width: width, Height: height, open: open}
}

// WithImageOpener returns the same occurrence with a different content reader.
func WithImageOpener(i Image, open func() (io.ReadCloser, error)) Image {
	i.open = open
	return i
}

// Open returns an independent reader of a usable image file. The caller
// closes the reader. Reopening an occurrence never reopens the source path.
func (i Image) Open() (io.ReadCloser, error) {
	if i.Error != "" {
		return nil, errors.New(i.Error)
	}
	if i.open == nil {
		return nil, errors.New("image content is unavailable")
	}
	return i.open()
}
