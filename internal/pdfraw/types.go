// Package pdfraw reads PDF objects without executing embedded actions or JavaScript.
// It deliberately has no renderer, OCR engine, or third-party dependencies.
package pdfraw

import (
	"errors"
	"fmt"
	"math"
)

type Value = any
type Name string
type Keyword string
type Ref struct{ Num, Gen int }
type Array []Value
type Dict map[string]Value

// Stream describes an encoded PDF stream. File-backed payloads are loaded by
// a decoder and are never attached to the descriptor.
type Stream struct {
	Dict                Dict
	Data                []byte
	load                func() ([]byte, error)
	offset, encodedSize int
}

func (s *Stream) bytes() ([]byte, error) {
	if s.load != nil {
		return s.load()
	}
	return s.Data, nil
}

type Options struct {
	MaxBytes        int64  // Maximum encoded file size; default 64 MiB.
	MaxDecodedBytes int64  // Total cached decoded bytes; default 128 MiB.
	MaxObjects      int    // Maximum xref entries and page nodes; default 200,000.
	Password        string // PDF Standard Security Handler password.
}

var (
	ErrEncrypted         = errors.New("encrypted PDF")
	ErrPasswordRequired  = errors.New("password required")
	ErrPasswordIncorrect = errors.New("incorrect password")
	ErrPermissionDenied  = errors.New("user permissions do not allow content extraction")
	ErrUnsupportedCipher = errors.New("unsupported encryption handler or cipher")
	ErrUnsupportedFilter = errors.New("unsupported PDF stream filter")
	ErrLimit             = errors.New("PDF resource limit exceeded")
)

func AsDict(v Value) Dict {
	switch x := v.(type) {
	case Dict:
		return x
	case *Stream:
		return x.Dict
	default:
		return nil
	}
}

func AsArray(v Value) Array {
	a, _ := v.(Array)
	return a
}

func AsName(v Value) string {
	n, _ := v.(Name)
	return string(n)
}

func AsFloat(v Value) float64 {
	n, _ := v.(float64)
	return n
}

func (o Options) normalized() (Options, error) {
	if o.MaxBytes < 0 || o.MaxDecodedBytes < 0 || o.MaxObjects < 0 {
		return o, errors.New("PDF limits must not be negative")
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 64 << 20
	}
	if o.MaxDecodedBytes == 0 {
		o.MaxDecodedBytes = 128 << 20
	}
	if o.MaxObjects == 0 {
		o.MaxObjects = 200000
	}
	// Bound integer arithmetic before converting sizes to int on any platform.
	if o.MaxBytes > 1<<31 || o.MaxDecodedBytes > 1<<31 || o.MaxObjects > 10000000 {
		return o, errors.New("PDF limits too large (maximum 2 GiB and 10 million objects)")
	}
	return o, nil
}

func integer(v Value) (int, error) {
	x, ok := v.(float64)
	if !ok || math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x || x < -2147483648 ||
		x > 2147483647 {
		return 0, fmt.Errorf("expected a PDF integer, got %v", v)
	}
	return int(x), nil
}

// Page holds effective inherited page attributes. Boxes use PDF user coordinates
// (normally bottom-left origin). Contents remains a reference/array/stream.
type Page struct {
	Number    int
	Dict      Dict
	Resources Dict
	MediaBox  [4]float64
	CropBox   [4]float64
	Rotate    int
	Contents  Value
}
