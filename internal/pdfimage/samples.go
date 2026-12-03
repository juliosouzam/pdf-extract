package pdfimage

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"

	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

// rasterSpec contains the already-resolved image dictionary values needed to
// turn one PDF image stream into pixels. The exporter validates dimensions and
// the total pixel budget before calling decodePixels.
type rasterSpec struct {
	stream           *pdfraw.Stream
	width, height    int
	bits, components int
	palette          []color.NRGBA
	decode           []float64
	colorKey         []int
}

// decodePixels validates the encoded sample length and decodes every row into
// an RGBA image. PDF rows are independently padded to a byte boundary. JPEG
// data is decoded through image/jpeg and is required to match the dictionary
// dimensions and eight-bit samples.
func (s rasterSpec) decodePixels(data []byte, jpegData bool) (*image.NRGBA, error) {
	if s.width < 1 || s.height < 1 {
		return nil, errors.New("PDF image dimensions must be positive")
	}
	if s.bits != 1 && s.bits != 2 && s.bits != 4 && s.bits != 8 && s.bits != 16 {
		return nil, fmt.Errorf("unsupported PDF image bits per component %d", s.bits)
	}
	if s.components < 1 || s.components > 4 {
		return nil, fmt.Errorf("unsupported PDF image component count %d", s.components)
	}
	if len(s.decode) != 0 && len(s.decode) != 2*s.components {
		return nil, errors.New("PDF image decode array must contain two values per component")
	}
	if len(s.colorKey) != 0 && len(s.colorKey) != 2*s.components {
		return nil, errors.New("PDF image color key must contain two values per component")
	}
	if jpegData {
		return s.decodeJPEG(data)
	}
	return s.decodeSamples(data)
}

func (s rasterSpec) decodeSamples(data []byte) (*image.NRGBA, error) {
	rowBits := int64(s.width) * int64(s.components) * int64(s.bits)
	rowBytes := (rowBits + 7) / 8
	if rowBytes <= 0 || int64(s.height) > math.MaxInt64/rowBytes {
		return nil, errors.New("PDF image row size overflows")
	}
	want := rowBytes * int64(s.height)
	if want != int64(len(data)) {
		return nil, fmt.Errorf("PDF image sample data has %d bytes, want %d", len(data), want)
	}
	if s.palette != nil && s.components != 1 {
		return nil, errors.New("indexed PDF images must have one sample component")
	}
	out := image.NewNRGBA(image.Rect(0, 0, s.width, s.height))
	for y := 0; y < s.height; y++ {
		row := data[int64(y)*rowBytes : int64(y+1)*rowBytes]
		for x := 0; x < s.width; x++ {
			var raw [4]uint16
			for component := 0; component < s.components; component++ {
				raw[component] = pdfSampleAt(row, (x*s.components+component)*s.bits, s.bits)
			}
			if s.palette != nil {
				index, err := s.paletteIndex(raw[0])
				if err != nil {
					return nil, err
				}
				pixel := s.palette[index]
				if s.matchesColorKey(raw[:]) {
					pixel = color.NRGBA{}
				}
				out.SetNRGBA(x, y, pixel)
				continue
			}
			transparent := s.matchesColorKey(raw[:])
			var values [4]uint8
			for component := 0; component < s.components; component++ {
				decoded := applyPDFDecode(raw[component], s.bits, s.decode, component)
				values[component] = sampleToByte(decoded, s.bits)
			}
			pixel := samplesToRGBA(values[:], s.components)
			if transparent {
				pixel = color.NRGBA{}
			}
			out.SetNRGBA(x, y, pixel)
		}
	}
	return out, nil
}

func (s rasterSpec) decodeJPEG(data []byte) (*image.NRGBA, error) {
	if s.bits != 8 {
		return nil, errors.New("PDF JPEG images require eight bits per component")
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode PDF JPEG header: %w", err)
	}
	if config.Width != s.width || config.Height != s.height {
		return nil, fmt.Errorf("PDF JPEG dimensions %dx%d differ from dictionary %dx%d", config.Width, config.Height, s.width, s.height)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode PDF JPEG: %w", err)
	}
	if err := validateJPEGComponents(img, s.components); err != nil {
		return nil, err
	}
	out := image.NewNRGBA(image.Rect(0, 0, s.width, s.height))
	for y := 0; y < s.height; y++ {
		for x := 0; x < s.width; x++ {
			var values [4]uint8
			switch source := img.(type) {
			case *image.Gray:
				values[0] = source.GrayAt(x, y).Y
			case *image.YCbCr:
				red, green, blue, _ := source.At(x, y).RGBA()
				values[0], values[1], values[2] = uint8(red>>8), uint8(green>>8), uint8(blue>>8)
			case *image.CMYK:
				i := source.PixOffset(x, y)
				// image/jpeg normalizes Adobe CMYK samples on decode. Restore
				// PDF component polarity before applying /Decode.
				values[0] = 255 - source.Pix[i]
				values[1] = 255 - source.Pix[i+1]
				values[2] = 255 - source.Pix[i+2]
				values[3] = 255 - source.Pix[i+3]
			default:
				red, green, blue, _ := img.At(x, y).RGBA()
				values[0], values[1], values[2] = uint8(red>>8), uint8(green>>8), uint8(blue>>8)
			}
			var raw [4]uint16
			for component := 0; component < s.components; component++ {
				raw[component] = uint16(values[component])
			}
			transparent := s.matchesColorKey(raw[:])
			for component := 0; component < s.components; component++ {
				values[component] = sampleToByte(applyPDFDecode(raw[component], 8, s.decode, component), 8)
			}
			pixel := samplesToRGBA(values[:], s.components)
			if transparent {
				pixel = color.NRGBA{}
			}
			out.SetNRGBA(x, y, pixel)
		}
	}
	return out, nil
}

func validateJPEGComponents(img image.Image, components int) error {
	switch components {
	case 1:
		if _, ok := img.(*image.Gray); !ok {
			return fmt.Errorf("PDF grayscale JPEG decoded as %T", img)
		}
	case 3:
		switch img.(type) {
		case *image.YCbCr, *image.RGBA, *image.NRGBA:
		default:
			return fmt.Errorf("PDF RGB JPEG decoded as %T", img)
		}
	case 4:
		if _, ok := img.(*image.CMYK); !ok {
			return fmt.Errorf("PDF CMYK JPEG decoded as %T", img)
		}
	default:
		return fmt.Errorf("unsupported PDF JPEG component count %d", components)
	}
	return nil
}

func (s rasterSpec) paletteIndex(raw uint16) (int, error) {
	if len(s.palette) == 0 {
		return 0, errors.New("indexed PDF image has an empty palette")
	}
	index := raw
	if len(s.decode) >= 2 {
		max := float64((uint32(1) << uint(s.bits)) - 1)
		hival := float64(len(s.palette) - 1)
		mapped := s.decode[0] + float64(raw)/max*(s.decode[1]-s.decode[0])
		mapped = math.Round(mapped)
		if mapped < 0 {
			mapped = 0
		}
		if mapped > hival {
			mapped = hival
		}
		index = uint16(mapped)
	}
	if int(index) >= len(s.palette) {
		return 0, fmt.Errorf("indexed PDF sample %d exceeds palette size %d", index, len(s.palette))
	}
	return int(index), nil
}

func (s rasterSpec) matchesColorKey(raw []uint16) bool {
	if len(s.colorKey) == 0 {
		return false
	}
	for component := 0; component < s.components; component++ {
		if int(raw[component]) < s.colorKey[2*component] || int(raw[component]) > s.colorKey[2*component+1] {
			return false
		}
	}
	return true
}

func pdfSampleAt(row []byte, bit, bits int) uint16 {
	if bits == 8 {
		return uint16(row[bit/8])
	}
	if bits == 16 {
		return uint16(row[bit/8])<<8 | uint16(row[bit/8+1])
	}
	var value uint16
	for i := 0; i < bits; i++ {
		position := bit + i
		value = value<<1 | uint16((row[position/8]>>uint(7-position%8))&1)
	}
	return value
}

func applyPDFDecode(value uint16, bits int, decode []float64, component int) uint16 {
	if len(decode) < 2*(component+1) {
		return value
	}
	max := float64((uint32(1) << uint(bits)) - 1)
	mapped := decode[2*component] + float64(value)/max*(decode[2*component+1]-decode[2*component])
	if mapped < 0 {
		mapped = 0
	}
	if mapped > 1 {
		mapped = 1
	}
	return uint16(math.Round(mapped * max))
}

func sampleToByte(value uint16, bits int) uint8 {
	max := uint32(1)<<uint(bits) - 1
	return uint8((uint32(value)*255 + max/2) / max)
}

func samplesToRGBA(values []uint8, components int) color.NRGBA {
	switch components {
	case 1:
		return color.NRGBA{R: values[0], G: values[0], B: values[0], A: 255}
	case 3:
		return color.NRGBA{R: values[0], G: values[1], B: values[2], A: 255}
	case 4:
		r, g, b := color.CMYKToRGB(values[0], values[1], values[2], values[3])
		return color.NRGBA{R: r, G: g, B: b, A: 255}
	default:
		return color.NRGBA{}
	}
}
