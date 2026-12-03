package pdfraw

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
)

// decodeJBIG2 handles embedded, immediate generic regions using MMR or
// arithmetic templates 0 through 3. Symbol dictionaries and other region types require separate
// decoding procedures and must fail instead of yielding partial rasters.
func (d *Document) decodeJBIG2(st *Stream, data []byte, params Dict) ([]byte, error) {
	if params["JBIG2Globals"] != nil {
		return nil, fmt.Errorf("%w: JBIG2 global segments", ErrUnsupportedFilter)
	}
	dimension := func(key string) (int, error) {
		v, err := d.Resolve(st.Dict[key])
		if err != nil {
			return 0, err
		}
		return integer(v)
	}
	width, err := dimension("Width")
	if err != nil {
		return nil, err
	}
	height, err := dimension("Height")
	if err != nil {
		return nil, err
	}
	bits, err := dimension("BitsPerComponent")
	if err != nil {
		return nil, err
	}
	if bits != 1 || width < 1 || height < 1 || width > 12000 || height > 12000 ||
		int64(width)*int64(height) > 24_000_000 ||
		int64((width+7)/8)*int64(height) > d.opts.MaxDecodedBytes-d.decodedBytes {
		return nil, errors.New("invalid JBIG2 bit depth or raster dimensions")
	}
	pageStride := (width + 7) / 8
	pageBytes := pageStride * height
	limit := d.opts.MaxDecodedBytes - d.decodedBytes
	pageBounds := image.Rect(0, 0, width, height)
	var page, bitmap []byte
	var decodedPixels int64
	var striped, unknownHeight bool
	var stripeLimit, finalizedRows, regionBottom int
	for len(data) > 0 {
		header, remaining, err := jbigSegment(data)
		if err != nil {
			return nil, err
		}
		data = remaining
		segment := header.body
		switch header.kind {
		case 48:
			if page != nil || len(segment) != 19 || binary.BigEndian.Uint32(segment[:4]) != uint32(width) {
				return nil, errors.New("invalid JBIG2 page information")
			}
			striping := binary.BigEndian.Uint16(segment[17:])
			striped = striping&0x8000 != 0
			stripeLimit = int(striping & 0x7fff)
			declaredHeight := binary.BigEndian.Uint32(segment[4:8])
			unknownHeight = declaredHeight == 0xffffffff
			validHeight := declaredHeight == uint32(height) || unknownHeight && striped
			if !validHeight {
				return nil, errors.New("JBIG2 height disagrees with PDF image")
			}
			page = segment
		case 38, 39:
			if page == nil || len(segment) < 19 {
				return nil, errors.New("missing JBIG2 page information or truncated region")
			}
			if finalizedRows == height {
				return nil, errors.New("JBIG2 region follows the last stripe")
			}
			region, err := jbigRegionBounds(segment, header.rows)
			if err != nil {
				return nil, err
			}
			if visible := pageBounds.Intersect(region); !visible.Empty() {
				if visible.Min.Y < finalizedRows {
					return nil, errors.New("JBIG2 region modifies a completed stripe")
				}
				regionBottom = max(regionBottom, visible.Max.Y)
			}
			decodedPixels += int64(region.Dx()) * int64(region.Dy())
			if decodedPixels > 24_000_000 {
				return nil, fmt.Errorf("%w: cumulative JBIG2 region pixels", ErrLimit)
			}
			op := segment[16]
			if op > 4 {
				return nil, fmt.Errorf("%w: JBIG2 region flags %d", ErrUnsupportedFilter, op)
			}
			if page[16]&0x40 == 0 && op != page[16]>>3&3 {
				return nil, errors.New("JBIG2 combination operator disagrees with page default")
			}
			whitePage := page[16]&4 == 0
			// Reuse the region buffer for the usual single full-page image.
			useRegion := bitmap == nil && region == pageBounds && (op == 4 || whitePage && (op == 0 || op == 2))
			regionLimit := limit
			if !useRegion {
				regionLimit -= int64(pageBytes)
			}
			decoded, err := decodeJBIGRegion(segment, region.Dx(), region.Dy(), regionLimit, header.rows != 0)
			if err != nil {
				return nil, err
			}
			if useRegion {
				bitmap = decoded
				continue
			}
			if bitmap == nil {
				bitmap = make([]byte, pageBytes)
				if whitePage {
					for i := range bitmap {
						bitmap[i] = 0xff
					}
				}
			}
			composeJBIGRegion(bitmap, pageStride, pageBounds, decoded, region, op)
		case 49:
			if len(segment) != 0 || len(data) != 0 {
				return nil, errors.New("invalid JBIG2 end of page")
			}
		case 50:
			if !striped || len(segment) != 4 {
				return nil, errors.New("invalid JBIG2 end of stripe")
			}
			lastRow := binary.BigEndian.Uint32(segment)
			if lastRow >= uint32(height) {
				return nil, errors.New("JBIG2 stripe exceeds PDF image height")
			}
			nextRow := int(lastRow) + 1
			size := nextRow - finalizedRows
			if finalizedRows == 0 {
				size-- // The first stripe's reference row is zero.
			}
			if nextRow <= finalizedRows || regionBottom > nextRow || size > stripeLimit {
				return nil, errors.New("invalid JBIG2 stripe boundary")
			}
			finalizedRows = nextRow
		default:
			return nil, fmt.Errorf("%w: JBIG2 segment type %d", ErrUnsupportedFilter, header.kind)
		}
	}
	if bitmap == nil {
		return nil, errors.New("missing JBIG2 page image")
	}
	if unknownHeight && finalizedRows != height {
		return nil, errors.New("JBIG2 last stripe does not match PDF image height")
	}
	return bitmap, nil
}

func jbigRegionBounds(region []byte, actualRows uint32) (image.Rectangle, error) {
	width, height := binary.BigEndian.Uint32(region[:4]), binary.BigEndian.Uint32(region[4:8])
	if actualRows != 0 {
		height = actualRows
	}
	x, y := int64(int32(binary.BigEndian.Uint32(region[8:12]))), int64(int32(binary.BigEndian.Uint32(region[12:16])))
	if width < 1 || height < 1 || width > 12000 || height > 12000 {
		return image.Rectangle{}, fmt.Errorf("%w: JBIG2 region dimensions", ErrLimit)
	}
	// Regions beyond either page extent have no pixels to composite. Bound
	// the offsets before conversion to int, including on 32-bit systems.
	if x < -12000 || y < -12000 || x > 12000 || y > 12000 {
		return image.Rectangle{}, errors.New("JBIG2 region lies outside the page")
	}
	return image.Rect(int(x), int(y), int(x)+int(width), int(y)+int(height)), nil
}

func decodeJBIGRegion(region []byte, width, height int, limit int64, indeterminate bool) ([]byte, error) {
	if int64((width+7)/8)*int64(height) > limit {
		return nil, fmt.Errorf("%w: JBIG2 raster bytes", ErrLimit)
	}
	flags := region[17]
	if flags == 1 {
		// T.88 permits omitting the MMR end marker when the segment length
		// is known. The Group 4 reader consumes the declared rows.
		return decodeGroup4(region[18:], faxOptions{
			columns: width, rows: height, endOfBlock: indeterminate,
		}, limit)
	}
	if flags&0xf1 != 0 {
		return nil, fmt.Errorf("%w: JBIG2 generic region flags %d", ErrUnsupportedFilter, flags)
	}
	return decodeJBIGGeneric(region[18:], width, height, _jbigTemplates[flags>>1&3], flags&8 != 0)
}

func composeJBIGRegion(page []byte, stride int, bounds image.Rectangle, pixels []byte, region image.Rectangle, op byte) {
	// JBIG2 operators combine ink bits. Our buffers hold their inverses,
	// because a packed DeviceGray sample of one means white.
	inkResults := [...]byte{0b1110, 0b1000, 0b0110, 0b1001, 0b1010}
	rule := inkResults[op]
	visible := bounds.Intersect(region)
	regionStride := (region.Dx() + 7) / 8
	for y := visible.Min.Y; y < visible.Max.Y; y++ {
		row := y * stride
		sourceRow := (y - region.Min.Y) * regionStride
		for x := visible.Min.X; x < visible.Max.X; x++ {
			sx := x - region.Min.X
			src := (^pixels[sourceRow+sx/8] >> (7 - sx%8)) & 1
			mask := byte(0x80 >> (x % 8))
			dest := page[row+x/8]
			input := src
			if dest&mask == 0 {
				input += 2
			}
			if rule&(1<<input) == 0 {
				page[row+x/8] = dest | mask
			} else {
				page[row+x/8] = dest &^ mask
			}
		}
	}
}

type jbigSegmentData struct {
	body []byte
	rows uint32 // Nonzero when the rows are supplied by a termination marker.
	kind byte
}

func jbigSegment(data []byte) (jbigSegmentData, []byte, error) {
	if len(data) < 11 {
		return jbigSegmentData{}, nil, errors.New("truncated JBIG2 segment header")
	}
	if data[5]>>5 != 0 {
		return jbigSegmentData{}, nil, fmt.Errorf("%w: JBIG2 segment references", ErrUnsupportedFilter)
	}
	size := 7
	association := uint32(data[6])
	if data[4]&0x40 != 0 {
		if len(data) < 14 {
			return jbigSegmentData{}, nil, errors.New("truncated JBIG2 page association")
		}
		association = binary.BigEndian.Uint32(data[6:10])
		size = 10
	}
	if association != 1 {
		return jbigSegmentData{}, nil, fmt.Errorf("%w: JBIG2 page association %d", ErrUnsupportedFilter, association)
	}
	kind := data[4] & 63
	length := int64(binary.BigEndian.Uint32(data[size:]))
	body := data[size+4:]
	if length == 0xffffffff {
		if kind != 38 {
			return jbigSegmentData{}, nil, fmt.Errorf("%w: indeterminate length for JBIG2 segment type %d", ErrUnsupportedFilter, kind)
		}
		return jbigIndeterminateRegion(body)
	}
	if length > int64(len(body)) {
		return jbigSegmentData{}, nil, errors.New("truncated JBIG2 segment")
	}
	return jbigSegmentData{kind: kind, body: body[:length]}, body[length:], nil
}

func jbigIndeterminateRegion(data []byte) (jbigSegmentData, []byte, error) {
	if len(data) < 24 {
		return jbigSegmentData{}, nil, errors.New("truncated JBIG2 indeterminate region")
	}
	var start int
	var marker []byte
	flags := data[17]
	switch {
	case flags == 1:
		start, marker = 18, []byte{0, 0}
	case flags&0xf1 == 0:
		template := _jbigTemplates[flags>>1&3]
		start, marker = 18+2*len(template.adaptive), []byte{0xff, 0xac}
	default:
		return jbigSegmentData{}, nil, fmt.Errorf("%w: JBIG2 indeterminate region flags %d", ErrUnsupportedFilter, flags)
	}
	if len(data) < start+6 {
		return jbigSegmentData{}, nil, errors.New("truncated JBIG2 indeterminate payload")
	}
	offset := bytes.Index(data[start:], marker)
	if offset < 0 || len(data)-start-offset < 6 {
		return jbigSegmentData{}, nil, errors.New("missing JBIG2 region termination marker or row count")
	}
	tail := start + offset + 2
	rows := binary.BigEndian.Uint32(data[tail : tail+4])
	if rows == 0 || rows > binary.BigEndian.Uint32(data[4:8]) {
		return jbigSegmentData{}, nil, errors.New("invalid JBIG2 termination row count")
	}
	end := tail
	if data[17] == 1 {
		end -= 2 // Do not feed the marker to the MMR row reader.
	}
	return jbigSegmentData{kind: 38, body: data[:end], rows: rows}, data[tail+4:], nil
}

type jbigTemplate struct {
	neighbors []image.Point
	adaptive  []int
	repeat    uint16
}

// The neighbors follow reading order in T.88 Figures 3 through 6. The
// repeat contexts use the same bit order for Figures 8 through 11.
var _jbigTemplates = [...]jbigTemplate{
	{
		neighbors: []image.Point{
			{X: -2, Y: -2}, {X: -1, Y: -2}, {X: 0, Y: -2}, {X: 1, Y: -2}, {X: 2, Y: -2},
			{X: -3, Y: -1}, {X: -2, Y: -1}, {X: -1, Y: -1}, {X: 0, Y: -1}, {X: 1, Y: -1}, {X: 2, Y: -1}, {X: 3, Y: -1},
			{X: -4, Y: 0}, {X: -3, Y: 0}, {X: -2, Y: 0}, {X: -1, Y: 0},
		},
		adaptive: []int{11, 5, 4, 0},
		repeat:   0b1001101100100101,
	},
	{
		neighbors: []image.Point{
			{X: -1, Y: -2}, {X: 0, Y: -2}, {X: 1, Y: -2}, {X: 2, Y: -2},
			{X: -2, Y: -1}, {X: -1, Y: -1}, {X: 0, Y: -1}, {X: 1, Y: -1}, {X: 2, Y: -1}, {X: 3, Y: -1},
			{X: -3, Y: 0}, {X: -2, Y: 0}, {X: -1, Y: 0},
		},
		adaptive: []int{9},
		repeat:   0b0011110010101,
	},
	{
		neighbors: []image.Point{
			{X: -1, Y: -2}, {X: 0, Y: -2}, {X: 1, Y: -2},
			{X: -2, Y: -1}, {X: -1, Y: -1}, {X: 0, Y: -1}, {X: 1, Y: -1}, {X: 2, Y: -1},
			{X: -2, Y: 0}, {X: -1, Y: 0},
		},
		adaptive: []int{7},
		repeat:   0b0011100101,
	},
	{
		neighbors: []image.Point{
			{X: -3, Y: -1}, {X: -2, Y: -1}, {X: -1, Y: -1}, {X: 0, Y: -1}, {X: 1, Y: -1}, {X: 2, Y: -1},
			{X: -4, Y: 0}, {X: -3, Y: 0}, {X: -2, Y: 0}, {X: -1, Y: 0},
		},
		adaptive: []int{5},
		repeat:   0b0110010101,
	},
}

func decodeJBIGGeneric(data []byte, width, height int, template jbigTemplate, typical bool) ([]byte, error) {
	start := 2 * len(template.adaptive)
	if len(data) < start+2 {
		return nil, errors.New("truncated JBIG2 arithmetic region")
	}
	payload := data[start:]
	if !bytes.HasSuffix(payload, []byte{0xff, 0xac}) {
		return nil, errors.New("missing JBIG2 arithmetic termination marker")
	}
	var points [16]image.Point
	neighbors := points[:len(template.neighbors)]
	copy(neighbors, template.neighbors)
	for i, index := range template.adaptive {
		x, y := int(int8(data[2*i])), int(int8(data[2*i+1]))
		if y > 0 || y == 0 && x >= 0 {
			return nil, errors.New("JBIG2 adaptive template refers to an undecoded pixel")
		}
		neighbors[index] = image.Pt(x, y)
	}
	stride := (width + 7) / 8
	bitmap := make([]byte, stride*height)
	contexts := make([]jbigContext, 1<<len(neighbors))
	decoder := newJBIGArithmetic(payload)
	repeatRow := uint8(0)
	nominalTemplateZero := start == 8 && bytes.Equal(data[:start], []byte{3, 255, 253, 255, 2, 254, 254, 254})
	for y := range height {
		if typical {
			repeatRow ^= decoder.read(&contexts[template.repeat])
			if repeatRow != 0 {
				if y > 0 {
					copy(bitmap[y*stride:(y+1)*stride], bitmap[(y-1)*stride:y*stride])
				}
				continue
			}
		}
		if nominalTemplateZero {
			decodeJBIGNominalRow(&decoder, contexts, bitmap, width, stride, y)
			continue
		}
		for x := range width {
			context := uint16(0)
			for _, offset := range neighbors {
				px, py := x+offset.X, y+offset.Y
				context <<= 1
				if px >= 0 && px < width && py >= 0 {
					context |= uint16(bitmap[py*stride+px/8]>>(7-px%8)) & 1
				}
			}
			bitmap[y*stride+x/8] |= decoder.read(&contexts[context]) << (7 - x%8)
		}
	}
	// The image filter supplies DeviceGray samples, where zero is black.
	for i := range bitmap {
		bitmap[i] = ^bitmap[i]
	}
	return bitmap, nil
}

// Figure 3's nominal positions are three consecutive groups of five, seven,
// and four pixels. Slide each group by one pixel instead of rereading it.
func decodeJBIGNominalRow(
	decoder *jbigArithmetic, contexts []jbigContext, bitmap []byte, width, stride, y int,
) {
	var above, aboveTwo []byte
	if y > 0 {
		above = bitmap[(y-1)*stride : y*stride]
	}
	if y > 1 {
		aboveTwo = bitmap[(y-2)*stride : (y-1)*stride]
	}
	top := jbigRowBit(aboveTwo, 0, width)<<1 | jbigRowBit(aboveTwo, 1, width)
	middle := jbigRowBit(above, 0, width)<<2 | jbigRowBit(above, 1, width)<<1 | jbigRowBit(above, 2, width)
	left := uint16(0)
	row := bitmap[y*stride : (y+1)*stride]
	for x := range width {
		top = (top<<1 | jbigRowBit(aboveTwo, x+2, width)) & 31
		middle = (middle<<1 | jbigRowBit(above, x+3, width)) & 127
		context := top<<11 | middle<<4 | left
		bit := decoder.read(&contexts[context])
		row[x/8] |= bit << (7 - x%8)
		left = (left<<1 | uint16(bit)) & 15
	}
}

func jbigRowBit(row []byte, x, width int) uint16 {
	if len(row) == 0 || x >= width {
		return 0
	}
	return uint16(row[x/8]>>(7-x%8)) & 1
}
