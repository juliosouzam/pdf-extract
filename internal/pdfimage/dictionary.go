package pdfimage

import (
	"errors"
	"fmt"
	"image/color"
	"math"

	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

func (e *Exporter) integer(v pdfraw.Value, lo, hi int) (int, error) {
	v, err := e.doc.Resolve(v)
	if err != nil {
		return 0, err
	}
	n, ok := v.(float64)
	if !ok || n != math.Trunc(n) || !(n >= float64(lo) && n <= float64(hi)) {
		return 0, fmt.Errorf("PDF image integer outside %d..%d", lo, hi)
	}
	return int(n), nil
}

func (e *Exporter) dimensions(st *pdfraw.Stream) (int, int, error) {
	w, err := e.integer(st.Dict["Width"], 1, maxAxis)
	if err != nil {
		return 0, 0, err
	}
	h, err := e.integer(st.Dict["Height"], 1, maxAxis)
	if err != nil {
		return 0, 0, err
	}
	if int64(w)*int64(h) > maxPixels {
		return 0, 0, fmt.Errorf("%w: PDF image dimensions", pdfraw.ErrLimit)
	}
	return w, h, nil
}

func (e *Exporter) numbers(v pdfraw.Value, count int) ([]float64, error) {
	value, err := e.doc.Resolve(v)
	if err != nil {
		return nil, err
	}
	arr, ok := value.(pdfraw.Array)
	if !ok || len(arr) != count {
		return nil, errors.New("invalid PDF image numeric array length")
	}
	out := make([]float64, count)
	for i, v := range arr {
		value, err := e.doc.Resolve(v)
		if err != nil {
			return nil, err
		}
		n, ok := value.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, errors.New("invalid PDF image numeric array value")
		}
		out[i] = n
	}
	return out, nil
}

func (e *Exporter) spec(st *pdfraw.Stream, res pdfraw.Dict, maskKind string) (rasterSpec, error) {
	var s rasterSpec
	var err error
	s.stream = st
	if st.Dict["F"] != nil {
		return s, errors.New("external PDF image stream")
	}
	s.width, s.height, err = e.dimensions(st)
	if err != nil {
		return s, err
	}
	isMask, err := e.doc.Resolve(st.Dict["ImageMask"])
	if err != nil {
		return s, err
	}
	if (isMask == true || pdfraw.AsName(isMask) == "true" || isMask == pdfraw.Keyword("true")) && maskKind != "stencil" {
		return s, errors.New("PDF stencil requires the graphics state's paint colour")
	}
	s.bits = 1
	if maskKind != "stencil" || st.Dict["BitsPerComponent"] != nil {
		s.bits, err = e.integer(st.Dict["BitsPerComponent"], 1, 16)
		if err != nil {
			return s, err
		}
	}
	switch s.bits {
	case 1, 2, 4, 8, 16:
	default:
		return s, errors.New("unsupported PDF sample bit depth")
	}
	space := st.Dict["ColorSpace"]
	if space == nil && maskKind != "" {
		space = pdfraw.Name("DeviceGray")
	}
	s.components, s.palette, err = e.colourSpace(space, res, 0)
	if err != nil {
		return s, err
	}
	if s.palette != nil && s.bits > 8 {
		return s, errors.New("indexed PDF image exceeds 8 bits per component")
	}
	if st.Dict["Decode"] != nil {
		s.decode, err = e.numbers(st.Dict["Decode"], 2*s.components)
		if err != nil {
			return s, err
		}
	}
	if err = e.filters(st.Dict["Filter"]); err != nil {
		return s, err
	}
	return s, nil
}

func (e *Exporter) filters(v pdfraw.Value) error {
	v, err := e.doc.Resolve(v)
	if err != nil || v == nil {
		return err
	}
	arr, ok := v.(pdfraw.Array)
	if !ok {
		arr = pdfraw.Array{v}
	}
	if len(arr) > 16 {
		return fmt.Errorf("%w: image filter chain", pdfraw.ErrLimit)
	}
	for i, entry := range arr {
		value, err := e.doc.Resolve(entry)
		if err != nil {
			return err
		}
		name := pdfraw.AsName(value)
		switch name {
		case "DCTDecode", "DCT":
			if i != len(arr)-1 {
				return errors.New("PDF JPEG must be the terminal image filter")
			}
		case "FlateDecode", "Fl", "ASCII85Decode", "A85", "ASCIIHexDecode", "AHx", "RunLengthDecode", "RL", "CCITTFaxDecode", "CCF", "JBIG2Decode":
		default:
			return fmt.Errorf("%w: PDF image /%s", pdfraw.ErrUnsupportedFilter, name)
		}
	}
	return nil
}

func (e *Exporter) colourSpace(v pdfraw.Value, res pdfraw.Dict, depth int) (int, []color.NRGBA, error) {
	if depth > 8 {
		return 0, nil, errors.New("PDF colour space nesting exceeds limit")
	}
	v, err := e.doc.Resolve(v)
	if err != nil {
		return 0, nil, err
	}
	if name, ok := v.(pdfraw.Name); ok {
		switch name {
		case "DeviceGray", "G":
			return 1, nil, nil
		case "DeviceRGB", "RGB":
			return 3, nil, nil
		case "DeviceCMYK", "CMYK":
			return 4, nil, nil
		}
		colors, err := e.doc.Resolve(res["ColorSpace"])
		if err != nil {
			return 0, nil, err
		}
		if named := pdfraw.AsDict(colors)[string(name)]; named != nil {
			return e.colourSpace(named, res, depth+1)
		}
		return 0, nil, fmt.Errorf("unsupported PDF colour space /%s", name)
	}
	arr := pdfraw.AsArray(v)
	if len(arr) < 2 {
		return 0, nil, errors.New("missing or invalid PDF image colour space")
	}
	family := pdfraw.AsName(arr[0])
	switch family {
	case "ICCBased":
		value, err := e.doc.Resolve(arr[1])
		if err != nil {
			return 0, nil, err
		}
		profile, ok := value.(*pdfraw.Stream)
		if !ok {
			return 0, nil, errors.New("invalid PDF ICC profile")
		}
		n, err := e.integer(profile.Dict["N"], 1, 4)
		if err != nil || n == 2 {
			return 0, nil, errors.New("unsupported PDF ICC components")
		}
		if alternate := profile.Dict["Alternate"]; alternate != nil {
			count, palette, err := e.colourSpace(alternate, res, depth+1)
			if err != nil || count != n || palette != nil {
				return 0, nil, errors.New("unsupported PDF ICC alternate colour space")
			}
		}
		return n, nil, nil
	case "Indexed", "I":
		if len(arr) != 4 {
			return 0, nil, errors.New("invalid PDF indexed colour space")
		}
		n, palette, err := e.colourSpace(arr[1], res, depth+1)
		if err != nil {
			return 0, nil, err
		}
		if palette != nil {
			return 0, nil, errors.New("nested PDF indexed colour spaces")
		}
		last, err := e.integer(arr[2], 0, 255)
		if err != nil {
			return 0, nil, err
		}
		v, err := e.doc.Resolve(arr[3])
		if err != nil {
			return 0, nil, err
		}
		data, _ := v.([]byte)
		if st, ok := v.(*pdfraw.Stream); ok {
			data, err = e.doc.Decode(st)
			if err != nil {
				return 0, nil, err
			}
		}
		if len(data) < (last+1)*n {
			return 0, nil, errors.New("truncated PDF colour palette")
		}
		palette = make([]color.NRGBA, last+1)
		for i := range palette {
			c := data[i*n:][:n]
			r, g, b := c[0], c[0], c[0]
			switch n {
			case 3:
				r, g, b = c[0], c[1], c[2]
			case 4:
				r, g, b = color.CMYKToRGB(c[0], c[1], c[2], c[3])
			}
			palette[i] = color.NRGBA{R: r, G: g, B: b, A: 255}
		}
		return 1, palette, nil
	default:
		return 0, nil, fmt.Errorf("unsupported PDF image colour space /%s", family)
	}
}
