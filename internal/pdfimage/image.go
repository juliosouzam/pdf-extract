// Package pdfimage opens visible PDF image occurrences as independently
// readable, colour-preserving PNGs. Pixel data is materialized on demand.
package pdfimage

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"sync"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

const (
	maxPixels = 24_000_000
	maxAxis   = 12000
)

// Exporter owns access to the PDF object's lazy caches. Extraction indexes
// the descriptors sequentially; independent callers may then open images in
// any order. Only one pixel conversion runs per document at a time.
type Exporter struct {
	doc *pdfraw.Document
	mu  sync.Mutex
}

func NewExporter(doc *pdfraw.Document) *Exporter { return &Exporter{doc: doc} }

type asset struct {
	source rasterSpec
	mask   *rasterSpec
	hard   bool
	matte  *color.NRGBA
}

// Image inspects the image dictionary and placement without decoding its
// pixels. Keep an entry with a reason even for unsupported representations.
func (e *Exporter) Image(stream *pdfraw.Stream, res pdfraw.Dict, id string, matrix [6]float64, visible []document.Point) document.Image {
	item := document.NewImage(id, "image/png", 0, 0, nil)
	if stream == nil || e == nil || e.doc == nil {
		item.Error = "missing PDF image stream"
		return item
	}
	w, h, err := e.dimensions(stream)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	pos, err := newPlacement(w, h, matrix, visible)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	item.Width, item.Height = pos.width, pos.height
	a, err := e.asset(stream, res)
	if err != nil {
		item.Error = err.Error()
		return item
	}
	return document.NewImage(id, item.MediaType, pos.width, pos.height, func() (io.ReadCloser, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.open(a, pos)
	})
}

func (e *Exporter) asset(stream *pdfraw.Stream, res pdfraw.Dict) (asset, error) {
	src, err := e.spec(stream, res, "")
	if err != nil {
		return asset{}, err
	}
	a := asset{source: src}
	soft, err := e.doc.Resolve(stream.Dict["SMask"])
	if err != nil {
		return asset{}, err
	}
	var mask *pdfraw.Stream
	switch {
	case soft != nil && pdfraw.AsName(soft) != "None":
		var ok bool
		mask, ok = soft.(*pdfraw.Stream)
		if !ok {
			return asset{}, errors.New("invalid PDF soft mask")
		}
	default:
		v, err := e.doc.Resolve(stream.Dict["Mask"])
		if err != nil {
			return asset{}, err
		}
		switch m := v.(type) {
		case nil:
			return a, nil
		case pdfraw.Array:
			if len(m) != 2*src.components {
				return asset{}, errors.New("invalid PDF colour-key mask")
			}
			for i, value := range m {
				n, err := e.integer(value, 0, (1<<src.bits)-1)
				if err != nil || i%2 == 1 && n < a.source.colorKey[i-1] {
					return asset{}, errors.New("invalid PDF colour-key range")
				}
				a.source.colorKey = append(a.source.colorKey, n)
			}
			return a, nil
		case *pdfraw.Stream:
			mask, a.hard = m, true
		default:
			return asset{}, errors.New("invalid PDF mask")
		}
	}
	kind := "soft"
	if a.hard {
		kind = "stencil"
	}
	if mask == stream || mask.Dict["Mask"] != nil || mask.Dict["SMask"] != nil {
		return asset{}, errors.New("nested PDF image masks are unsupported")
	}
	alpha, err := e.spec(mask, res, kind)
	if err != nil {
		return asset{}, fmt.Errorf("PDF image mask: %w", err)
	}
	if alpha.components != 1 || alpha.palette != nil || a.hard && alpha.bits != 1 {
		return asset{}, errors.New("invalid PDF image mask components")
	}
	a.mask = &alpha
	if mask.Dict["Matte"] != nil {
		if src.palette != nil || src.components == 4 {
			return asset{}, errors.New("PDF matte in this colour space is unsupported")
		}
		values, err := e.numbers(mask.Dict["Matte"], src.components)
		if err != nil {
			return asset{}, err
		}
		for _, v := range values {
			if v < 0 || v > 1 {
				return asset{}, errors.New("invalid PDF matte component")
			}
		}
		r := uint8(math.Round(values[0] * 255))
		matte := color.NRGBA{R: r, G: r, B: r, A: 255}
		if src.components == 3 {
			matte.G = uint8(math.Round(values[1] * 255))
			matte.B = uint8(math.Round(values[2] * 255))
		}
		a.matte = &matte
	}
	return a, nil
}

func (e *Exporter) open(a asset, pos placement) (io.ReadCloser, error) {
	// Account for a full colour surface, decoded samples/JPEG buffers and
	// the transformed output before allocating them. Mask dimensions are
	// independent of the image dimensions.
	working := a.source.workingBytes() + int64(pos.width)*int64(pos.height)*4
	if a.mask != nil {
		working += a.mask.workingBytes()
	}
	budget := e.doc.RemainingDecodedBytes()
	if working >= budget {
		return nil, fmt.Errorf("%w: image pixels exceed decoded byte budget", pdfraw.ErrLimit)
	}
	img, err := e.decode(a.source)
	if err != nil {
		return nil, err
	}
	if a.mask != nil {
		mask, err := e.decode(*a.mask)
		if err != nil {
			return nil, fmt.Errorf("PDF image mask: %w", err)
		}
		setAlpha(img, mask, a.hard, a.matte)
	}
	view, err := pos.render(img)
	if err != nil {
		return nil, err
	}
	out := boundedBuffer{remaining: budget - working}
	if err := png.Encode(&out, view); err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(out.buf.Bytes())), nil
}

func (s rasterSpec) workingBytes() int64 {
	pixels := int64(s.width) * int64(s.height)
	stride := (int64(s.width)*int64(s.components*s.bits) + 7) / 8
	return 4*pixels + max(stride*int64(s.height), 4*pixels)
}

func (e *Exporter) decode(s rasterSpec) (*image.NRGBA, error) {
	data, jpegData, err := e.doc.DecodeImageData(s.stream)
	if err != nil {
		return nil, err
	}
	return s.decodePixels(data, jpegData)
}

type boundedBuffer struct {
	buf       bytes.Buffer
	remaining int64
}

func (w *boundedBuffer) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		return 0, fmt.Errorf("%w: encoded PNG exceeds available byte budget", pdfraw.ErrLimit)
	}
	n, err := w.buf.Write(data)
	w.remaining -= int64(n)
	return n, err
}

func setAlpha(dst, mask *image.NRGBA, hard bool, matte *color.NRGBA) {
	w, h := dst.Bounds().Dx(), dst.Bounds().Dy()
	mw, mh := mask.Bounds().Dx(), mask.Bounds().Dy()
	for y := range h {
		my := (2*y + 1) * mh / (2 * h)
		for x := range w {
			mx := (2*x + 1) * mw / (2 * w)
			alpha := mask.Pix[my*mask.Stride+4*mx]
			if hard {
				alpha = 255 - alpha
			}
			p := dst.Pix[y*dst.Stride+4*x:][:4]
			if alpha == 0 {
				clear(p)
				continue
			}
			if matte != nil && alpha != 255 {
				p[0] = unmatte(p[0], matte.R, alpha)
				p[1] = unmatte(p[1], matte.G, alpha)
				p[2] = unmatte(p[2], matte.B, alpha)
			}
			p[3] = alpha
		}
	}
}

func unmatte(c, background, alpha byte) byte {
	v := int(c)*255 - int(background)*(255-int(alpha))
	return uint8(min(255, max(0, (v+int(alpha)/2)/int(alpha))))
}
