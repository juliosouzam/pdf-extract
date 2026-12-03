package pdftext

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

const _maxInlineImageBytes = 128 << 20

// inlineImage parses the BI dictionary and consumes its payload through the
// EI operator. Unfiltered images use their dimensions to avoid interpreting
// arbitrary binary bytes as an EI marker. Filtered images retain the bounded
// marker scan and are returned as unsupported when their boundaries cannot be
// determined safely.
func inlineImage(data []byte, offset int) (pdfraw.Dict, []byte, int, bool, error) {
	dict := make(pdfraw.Dict)
	for entries := 0; ; entries++ {
		if entries >= 64 {
			return nil, nil, 0, false, errors.New("inline image dictionary exceeds 64 entries")
		}
		value, next, err := pdfraw.ParseValue(data, offset)
		if err != nil {
			return nil, nil, 0, false, fmt.Errorf("inline image dictionary: %w", err)
		}
		offset = next
		if keyword, ok := value.(pdfraw.Keyword); ok && keyword == "ID" {
			break
		}
		key, ok := value.(pdfraw.Name)
		if !ok {
			return nil, nil, 0, false, errors.New("inline image dictionary key is not a name")
		}
		item, next, err := pdfraw.ParseValue(data, offset)
		if err != nil {
			return nil, nil, 0, false, fmt.Errorf("inline image dictionary /%s: %w", key, err)
		}
		offset = next
		dict[inlineKey(string(key))] = inlineValue(item, string(key))
	}
	if offset >= len(data) || !inlineWhitespace(data[offset]) {
		return nil, nil, 0, false, errors.New("inline image ID must be followed by whitespace")
	}
	// PDF requires one separator byte after ID. Consuming only that byte keeps
	// a leading whitespace byte in the image samples intact.
	payloadStart := offset + 1
	if data[offset] == '\r' && payloadStart < len(data) && data[payloadStart] == '\n' {
		payloadStart++
	}
	length, supported, err := inlineLength(dict)
	if err != nil {
		return nil, nil, 0, false, err
	}
	if length >= 0 {
		if length > len(data)-payloadStart {
			return nil, nil, 0, false, io.ErrUnexpectedEOF
		}
		end := payloadStart + length
		next, err := inlineEnd(data, end)
		if err != nil {
			return nil, nil, 0, false, err
		}
		return dict, data[payloadStart:end:end], next, supported, nil
	}
	end, next, err := inlineFilteredEnd(data, payloadStart, dict)
	if err != nil {
		return nil, nil, 0, false, err
	}
	return dict, data[payloadStart:end], next, false, nil
}

func inlineFilteredEnd(data []byte, start int, dict pdfraw.Dict) (int, int, error) {
	name := inlineFilterName(dict["Filter"])
	if name == "DCTDecode" || name == "DCT" {
		end, err := inlineJPEGEnd(data, start)
		if err != nil {
			return 0, 0, err
		}
		next, err := inlineEnd(data, end)
		return end, next, err
	}
	if name == "ASCII85Decode" || name == "A85" {
		end := bytes.Index(data[start:], []byte("~>"))
		if end < 0 || end > _maxInlineImageBytes {
			return 0, 0, errors.New("inline ASCII85 image has no terminator")
		}
		end += start + 2
		next, err := inlineEnd(data, end)
		return end, next, err
	}
	if name == "ASCIIHexDecode" || name == "AHx" {
		end := bytes.IndexByte(data[start:], '>')
		if end < 0 || end > _maxInlineImageBytes {
			return 0, 0, errors.New("inline ASCIIHex image has no terminator")
		}
		end += start + 1
		next, err := inlineEnd(data, end)
		return end, next, err
	}
	if name == "FlateDecode" || name == "Fl" {
		reader := bytes.NewReader(data[start:])
		zreader, err := zlib.NewReader(reader)
		if err != nil {
			return 0, 0, fmt.Errorf("inline Flate image: %w", err)
		}
		decoded, readErr := io.Copy(io.Discard, io.LimitReader(zreader, _maxInlineImageBytes+1))
		closeErr := zreader.Close()
		if readErr != nil {
			return 0, 0, readErr
		}
		if closeErr != nil {
			return 0, 0, closeErr
		}
		if decoded > _maxInlineImageBytes {
			return 0, 0, errors.New("inline Flate image exceeds decoded limits")
		}
		consumed := len(data[start:]) - reader.Len()
		if consumed < 1 || consumed > _maxInlineImageBytes {
			return 0, 0, errors.New("inline Flate image exceeds limits")
		}
		end := start + consumed
		next, err := inlineEnd(data, end)
		return end, next, err
	}
	return 0, 0, errors.New("inline image filter boundary is unsupported")
}

func inlineFilterName(value pdfraw.Value) string {
	switch value := value.(type) {
	case pdfraw.Name:
		return string(value)
	case pdfraw.Array:
		if len(value) == 0 {
			return ""
		}
		return pdfraw.AsName(value[0])
	default:
		return ""
	}
}

func inlineJPEGEnd(data []byte, start int) (int, error) {
	if start+2 > len(data) || data[start] != 0xff || data[start+1] != 0xd8 {
		return 0, errors.New("inline JPEG image has no SOI marker")
	}
	pos := start + 2
	inScan := false
	for pos < len(data) && pos-start <= _maxInlineImageBytes {
		if inScan {
			if data[pos] != 0xff {
				pos++
				continue
			}
			markerPos := pos
			for pos < len(data) && data[pos] == 0xff {
				pos++
			}
			if pos >= len(data) {
				break
			}
			marker := data[pos]
			switch {
			case marker == 0:
				pos++
			case marker >= 0xd0 && marker <= 0xd7:
				pos++
			case marker == 0xd9:
				return pos + 1, nil
			default:
				end, err := jpegSegmentEnd(data, markerPos)
				if err != nil {
					return 0, err
				}
				pos, inScan = end, marker == 0xda
			}
			continue
		}
		for pos < len(data) && data[pos] != 0xff {
			pos++
		}
		if pos >= len(data) {
			break
		}
		markerPos := pos
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		if pos >= len(data) {
			break
		}
		marker := data[pos]
		if marker == 0xd9 {
			return pos + 1, nil
		}
		if marker == 0xd8 || marker == 0x01 || marker >= 0xd0 && marker <= 0xd7 {
			pos++
			continue
		}
		end, err := jpegSegmentEnd(data, markerPos)
		if err != nil {
			return 0, err
		}
		pos = end
		if marker == 0xda {
			inScan = true
		}
	}
	return 0, errors.New("inline JPEG image has no EOI marker")
}

func jpegSegmentEnd(data []byte, markerPos int) (int, error) {
	if markerPos+4 > len(data) {
		return 0, io.ErrUnexpectedEOF
	}
	length := int(binary.BigEndian.Uint16(data[markerPos+2 : markerPos+4]))
	if length < 2 || markerPos+2+length > len(data) {
		return 0, io.ErrUnexpectedEOF
	}
	return markerPos + 2 + length, nil
}

func inlineKey(key string) string {
	switch key {
	case "W":
		return "Width"
	case "H":
		return "Height"
	case "BPC":
		return "BitsPerComponent"
	case "CS":
		return "ColorSpace"
	case "F":
		return "Filter"
	case "DP":
		return "DecodeParms"
	case "D":
		return "Decode"
	case "IM":
		return "ImageMask"
	default:
		return key
	}
}

func inlineValue(value pdfraw.Value, key string) pdfraw.Value {
	if key != "CS" && key != "ColorSpace" {
		return value
	}
	if name, ok := value.(pdfraw.Name); ok {
		switch name {
		case "G":
			return pdfraw.Name("DeviceGray")
		case "RGB":
			return pdfraw.Name("DeviceRGB")
		case "CMYK":
			return pdfraw.Name("DeviceCMYK")
		}
	}
	return value
}

func inlineLength(dict pdfraw.Dict) (int, bool, error) {
	if dict["Filter"] != nil {
		return -1, false, nil
	}
	width, ok, err := inlineInteger(dict["Width"])
	if err != nil || !ok {
		return -1, false, err
	}
	height, ok, err := inlineInteger(dict["Height"])
	if err != nil || !ok {
		return -1, false, err
	}
	if width < 1 || height < 1 || width > 12000 || height > 12000 || int64(width)*int64(height) > 24_000_000 {
		return 0, false, errors.New("inline image dimensions exceed limits")
	}
	if inlineTrue(dict["ImageMask"]) {
		return ((width + 7) / 8) * height, false, nil
	}
	bpc, ok, err := inlineInteger(dict["BitsPerComponent"])
	if err != nil || !ok {
		return -1, false, err
	}
	channels := 0
	switch pdfraw.AsName(dict["ColorSpace"]) {
	case "DeviceGray":
		channels = 1
	case "DeviceRGB":
		channels = 3
	case "DeviceCMYK":
		channels = 4
	default:
		return -1, false, nil
	}
	if bpc != 1 && bpc != 2 && bpc != 4 && bpc != 8 && bpc != 16 {
		return 0, false, errors.New("inline image bits per component unsupported")
	}
	// A packed PDF row always ends on a byte boundary.
	stride := (int64(width)*int64(channels)*int64(bpc) + 7) / 8
	length := stride * int64(height)
	if length < 0 || length > _maxInlineImageBytes {
		return 0, false, errors.New("inline image payload exceeds limits")
	}
	supported := (channels == 1 || bpc == 8) && dict["Mask"] == nil && dict["SMask"] == nil
	return int(length), supported, nil
}

func inlineTrue(value pdfraw.Value) bool {
	if value == true {
		return true
	}
	keyword, ok := value.(pdfraw.Keyword)
	return ok && keyword == "true"
}

func inlineInteger(value pdfraw.Value) (int, bool, error) {
	if value == nil {
		return 0, false, nil
	}
	n, ok := value.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < 0 || n > math.MaxInt32 {
		return 0, false, errors.New("inline image dimension must be a finite nonnegative integer")
	}
	return int(n), true, nil
}

func inlineEnd(data []byte, offset int) (int, error) {
	next := offset
	for next < len(data) && inlineWhitespace(data[next]) {
		next++
	}
	value, end, err := pdfraw.ParseValue(data, next)
	if err != nil {
		return 0, errors.New("inline image missing EI operator")
	}
	if keyword, ok := value.(pdfraw.Keyword); !ok || keyword != "EI" {
		return 0, errors.New("inline image payload is not followed by EI")
	}
	return end, nil
}

func inlineWhitespace(value byte) bool {
	return strings.ContainsRune("\x00\t\n\f\r ", rune(value))
}
