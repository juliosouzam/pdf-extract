package pdfraw

import (
	"bytes"
	"compress/zlib"
	"encoding/ascii85"
	"errors"
	"fmt"
	"io"
)

// RemainingDecodedBytes is the budget left after decoding document streams.
func (d *Document) RemainingDecodedBytes() int64 {
	return d.opts.MaxDecodedBytes - d.decodedBytes
}

// ResetPageCache releases resolved objects and decoded bytes for a file-backed
// page. Expansion charges and the authenticated encryption dictionary persist.
func (d *Document) ResetPageCache() {
	if d.source == nil {
		return
	}
	ref, encrypted := d.trailer["Encrypt"].(Ref)
	encryption := d.objects[ref]
	clear(d.objects)
	if encrypted && encryption != nil {
		d.objects[ref] = encryption
	}
	clear(d.decoded)
	clear(d.objectStreams)
}

// Decode applies the stream's filters in order. Replaying a file-backed stream
// uses the charge from its first decoding. The returned bytes are read-only.
func (d *Document) Decode(st *Stream) ([]byte, error) {
	if st == nil {
		return nil, errors.New("nil PDF stream")
	}
	if data, ok := d.decoded[st]; ok {
		return data, nil
	}
	var previous int64
	if st.load != nil {
		previous = d.decodedSizes[st.offset]
	}
	data, err := d.decode(st, false, previous)
	if err != nil {
		return nil, err
	}
	size := int64(len(data))
	if st.load != nil {
		d.decodedSizes[st.offset] = size
	}
	d.decodedBytes += size - previous
	d.decoded[st] = data
	return data, nil
}

// DecodeImageData applies the stream filters up to, but not including, a
// terminal DCTDecode. For JPEG it returns the encoded image and true. For
// other images it returns the decoded sample bytes and false. Image data is
// consumed per page, so it uses the available budget without growing the cache.
func (d *Document) DecodeImageData(st *Stream) ([]byte, bool, error) {
	if st == nil {
		return nil, false, errors.New("nil PDF stream")
	}
	filters, err := d.streamFilters(st.Dict["Filter"])
	if err != nil {
		return nil, false, err
	}
	terminalJPEG := false
	if len(filters) > 0 {
		final, err := d.Resolve(filters[len(filters)-1])
		if err != nil {
			return nil, false, err
		}
		name := AsName(final)
		terminalJPEG = name == "DCTDecode" || name == "DCT"
	}
	data, err := d.decode(st, terminalJPEG, 0)
	return data, terminalJPEG, err
}

func (d *Document) streamFilters(value Value) (Array, error) {
	filter, err := d.Resolve(value)
	if err != nil {
		return nil, err
	}
	switch f := filter.(type) {
	case nil:
		return nil, nil
	case Name:
		return Array{f}, nil
	case Array:
		return f, nil
	default:
		return nil, errors.New("invalid stream /Filter")
	}
}

func (d *Document) decode(st *Stream, terminalJPEG bool, previous int64) ([]byte, error) {
	if st == nil {
		return nil, errors.New("nil PDF stream")
	}
	if st.Dict["F"] != nil {
		return nil, errors.New("external-file streams are not supported")
	}
	filters, err := d.streamFilters(st.Dict["Filter"])
	if err != nil {
		return nil, err
	}
	if len(filters) > 16 {
		return nil, fmt.Errorf("%w: filter chain length", ErrLimit)
	}
	if terminalJPEG {
		filters = filters[:len(filters)-1]
	}
	param, err := d.Resolve(st.Dict["DecodeParms"])
	if err != nil {
		return nil, err
	}
	var params Array
	if a, ok := param.(Array); ok {
		params = a
	} else if param != nil {
		params = Array{param}
	}
	data, err := st.bytes()
	if err != nil {
		return nil, err
	}
	for i, f := range filters {
		resolved, e := d.Resolve(f)
		if e != nil {
			return nil, e
		}
		name := AsName(resolved)
		var pd Dict
		if i < len(params) && params[i] != nil {
			v, e := d.Resolve(params[i])
			if e != nil {
				return nil, e
			}
			pd = AsDict(v)
			if pd == nil {
				return nil, errors.New("invalid stream /DecodeParms")
			}
		}
		switch name {
		case "FlateDecode", "Fl":
			zr, e := zlib.NewReader(bytes.NewReader(data))
			if e != nil {
				return nil, fmt.Errorf("FlateDecode: %w", e)
			}
			out, e := readBounded(zr, d.opts.MaxDecodedBytes)
			ce := zr.Close()
			if e != nil {
				return nil, e
			}
			if ce != nil {
				return nil, ce
			}
			data, e = applyPredictor(out, pd, d.opts.MaxDecodedBytes)
			if e != nil {
				return nil, e
			}
		case "ASCII85Decode", "A85":
			data, err = decode85(data, d.opts.MaxDecodedBytes)
		case "ASCIIHexDecode", "AHx":
			data, err = decodeHexFilter(data, d.opts.MaxDecodedBytes)
		case "RunLengthDecode", "RL":
			data, err = decodeRunLength(data, d.opts.MaxDecodedBytes)
		case "CCITTFaxDecode", "CCF":
			data, err = d.decodeFax(st, data, pd)
		case "JBIG2Decode":
			data, err = d.decodeJBIG2(st, data, pd)
		default:
			return nil, fmt.Errorf("%w: /%s", ErrUnsupportedFilter, name)
		}
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > d.opts.MaxDecodedBytes {
			return nil, fmt.Errorf("%w: decoded stream", ErrLimit)
		}
	}
	if int64(len(data)) > d.RemainingDecodedBytes()+previous {
		return nil, fmt.Errorf(
			"%w: total decoded streams exceed %d bytes",
			ErrLimit,
			d.opts.MaxDecodedBytes,
		)
	}
	return data, nil
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: decompressed stream exceeds %d bytes", ErrLimit, limit)
	}
	return data, nil
}

func decode85(data []byte, limit int64) ([]byte, error) {
	data = bytes.TrimSpace(data)
	if bytes.HasPrefix(data, []byte("<~")) {
		data = data[2:]
	}
	i := bytes.Index(data, []byte("~>"))
	if i < 0 {
		return nil, errors.New("ASCII85 stream has no ~> terminator")
	}
	if len(bytes.TrimSpace(data[i+2:])) != 0 {
		return nil, errors.New("ASCII85 data after terminator")
	}
	// Go's decoder handles whitespace, z-compression, and partial final groups.
	return readBounded(ascii85.NewDecoder(bytes.NewReader(data[:i])), limit)
}

func hexNibble(b byte) byte {
	if b >= '0' && b <= '9' {
		return b - '0'
	}
	if b >= 'a' && b <= 'f' {
		return b - 'a' + 10
	}
	return b - 'A' + 10
}
func decodeHexFilter(data []byte, limit int64) ([]byte, error) {
	out := make([]byte, 0)
	high := -1
	ended := false
	for _, b := range data {
		if white(b) {
			continue
		}
		if b == '>' {
			ended = true
			break
		}
		if !isHex(b) {
			return nil, fmt.Errorf("invalid ASCIIHex digit %q", b)
		}
		if high < 0 {
			high = int(hexNibble(b))
		} else {
			if int64(len(out)) >= limit {
				return nil, fmt.Errorf("%w: ASCIIHex decoded bytes", ErrLimit)
			}
			out = append(out, byte(high<<4)|hexNibble(b))
			high = -1
		}
	}
	if !ended {
		return nil, errors.New("ASCIIHex stream has no > terminator")
	}
	if high >= 0 {
		if int64(len(out)) >= limit {
			return nil, ErrLimit
		}
		out = append(out, byte(high<<4))
	}
	return out, nil
}
func decodeRunLength(data []byte, limit int64) ([]byte, error) {
	out := make([]byte, 0)
	for pos := 0; pos < len(data); {
		b := int(data[pos])
		pos++
		if b == 128 {
			return out, nil
		}
		count := b + 1
		if b > 128 {
			count = 257 - b
		}
		if int64(count) > limit-int64(len(out)) {
			return nil, fmt.Errorf("%w: RunLength decoded bytes", ErrLimit)
		}
		if b < 128 {
			if count > len(data)-pos {
				return nil, errors.New("truncated RunLength literal")
			}
			out = append(out, data[pos:pos+count]...)
			pos += count
		} else {
			if pos >= len(data) {
				return nil, errors.New("truncated RunLength repeat")
			}
			value := data[pos]
			pos++
			for n := 0; n < count; n++ {
				out = append(out, value)
			}
		}
	}
	return nil, errors.New("RunLength stream has no EOD marker")
}

func applyPredictor(data []byte, params Dict, limit int64) ([]byte, error) {
	setting := func(key string, def int) (int, error) {
		if params[key] == nil {
			return def, nil
		}
		return integer(params[key])
	}
	p, err := setting("Predictor", 1)
	if err != nil {
		return nil, err
	}
	if p == 1 {
		return data, nil
	}
	if p != 2 && (p < 10 || p > 15) {
		return nil, fmt.Errorf("unsupported predictor %d", p)
	}
	colors, err := setting("Colors", 1)
	if err != nil || colors < 1 || colors > 32 {
		return nil, errors.New("invalid predictor /Colors")
	}
	bits, err := setting("BitsPerComponent", 8)
	if err != nil || (bits != 1 && bits != 2 && bits != 4 && bits != 8 && bits != 16) {
		return nil, errors.New("unsupported predictor /BitsPerComponent")
	}
	columns, err := setting("Columns", 1)
	if err != nil || columns < 1 {
		return nil, errors.New("invalid predictor /Columns")
	}
	row64 := (int64(colors)*int64(bits)*int64(columns) + 7) / 8
	if row64 < 1 || row64 > limit || row64 > int64(len(data)) {
		return nil, fmt.Errorf("%w: predictor row size", ErrLimit)
	}
	row := int(row64)
	bpp := (colors*bits + 7) / 8
	if p == 2 {
		if len(data)%row != 0 {
			return nil, errors.New("truncated TIFF predictor row")
		}
		out := append([]byte(nil), data...)
		mask := uint32((1 << bits) - 1)
		for y := 0; y < len(out); y += row {
			r := out[y : y+row]
			for sample := colors; sample < colors*columns; sample++ {
				v := (readSample(r, sample*bits, bits) + readSample(r, (sample-colors)*bits, bits)) & mask
				writeSample(r, sample*bits, bits, v)
			}
		}
		return out, nil
	}
	if len(data)%(row+1) != 0 {
		return nil, errors.New("truncated PNG predictor row")
	}
	rows := len(data) / (row + 1)
	out := make([]byte, rows*row)
	for y := 0; y < rows; y++ {
		tag := data[y*(row+1)]
		if tag > 4 {
			return nil, fmt.Errorf("invalid PNG predictor tag %d", tag)
		}
		src := data[y*(row+1)+1 : (y+1)*(row+1)]
		dst := out[y*row : (y+1)*row]
		for x, v := range src {
			left, above, upperLeft := byte(0), byte(0), byte(0)
			if x >= bpp {
				left = dst[x-bpp]
			}
			if y > 0 {
				above = out[(y-1)*row+x]
				if x >= bpp {
					upperLeft = out[(y-1)*row+x-bpp]
				}
			}
			switch tag {
			case 0:
				dst[x] = v
			case 1:
				dst[x] = v + left
			case 2:
				dst[x] = v + above
			case 3:
				dst[x] = v + byte((int(left)+int(above))/2)
			case 4:
				dst[x] = v + paeth(left, above, upperLeft)
			}
		}
	}
	return out, nil
}
func readSample(row []byte, off, bits int) uint32 {
	if bits == 16 {
		return uint32(row[off/8])<<8 | uint32(row[off/8+1])
	}
	shift := 8 - bits - off%8
	return uint32(row[off/8]>>shift) & uint32((1<<bits)-1)
}
func writeSample(row []byte, off, bits int, value uint32) {
	if bits == 16 {
		row[off/8] = byte(value >> 8)
		row[off/8+1] = byte(value)
		return
	}
	shift := 8 - bits - off%8
	mask := byte(((1 << bits) - 1) << shift)
	row[off/8] = (row[off/8] &^ mask) | byte(value<<shift)
}
func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	abs := func(n int) int {
		if n < 0 {
			return -n
		}
		return n
	}
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}
