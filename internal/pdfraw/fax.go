package pdfraw

import (
	"errors"
	"fmt"
	"io"
	"sort"
)

type faxBits struct {
	data []byte
	pos  int
}

func (bits *faxBits) read() (uint16, error) {
	if bits.pos/8 >= len(bits.data) {
		return 0, io.ErrUnexpectedEOF
	}
	value := bits.data[bits.pos/8] >> (7 - bits.pos%8) & 1
	bits.pos++
	return uint16(value), nil
}

func (bits *faxBits) code(words map[uint16]int, length int) (int, error) {
	word := uint16(1)
	for range length {
		bit, err := bits.read()
		if err != nil {
			return 0, err
		}
		word = word<<1 | bit
		if value, ok := words[word]; ok {
			return value, nil
		}
	}
	return 0, errors.New("invalid CCITT codeword")
}

func (bits *faxBits) run(black bool, remaining int) (int, error) {
	tables := _faxWhite
	if black {
		tables = _faxBlack
	}
	total := 0
	for {
		part, err := bits.code(tables, 13)
		if err != nil {
			return 0, err
		}
		if part > remaining-total {
			return 0, errors.New("run exceeds the CCITT scan line")
		}
		total += part
		if part < 64 {
			return total, nil
		}
	}
}

const (
	_faxPass = 10 + iota
	_faxHorizontal
)

var _faxModes = map[uint16]int{
	0b10001: _faxPass, 0b1001: _faxHorizontal,
	0b11: 0, 0b1011: 1, 0b1010: -1,
	0b1000011: 2, 0b1000010: -2,
	0b10000011: 3, 0b10000010: -3,
}

type faxOptions struct {
	columns    int
	rows       int
	blackIs1   bool
	byteAlign  bool
	endOfLine  bool
	endOfBlock bool
}

func (d *Document) decodeFax(st *Stream, data []byte, params Dict) ([]byte, error) {
	number := func(dict Dict, key string, fallback int) (int, error) {
		v, err := d.Resolve(dict[key])
		if err != nil || v == nil {
			return fallback, err
		}
		return integer(v)
	}
	flag := func(key string) (bool, error) {
		v, err := d.Resolve(params[key])
		if err != nil || v == nil {
			return false, err
		}
		value, ok := v.(bool)
		if !ok {
			return false, fmt.Errorf("invalid CCITT /%s", key)
		}
		return value, nil
	}
	k, err := number(params, "K", 0)
	if err != nil {
		return nil, err
	}
	if k > 0 {
		return nil, fmt.Errorf("%w: mixed two-dimensional Group 3 (K > 0)", ErrUnsupportedFilter)
	}
	endOfLine, err := flag("EndOfLine")
	if err != nil {
		return nil, err
	}
	if k < 0 && endOfLine {
		return nil, fmt.Errorf("%w: EndOfLine with Group 4", ErrUnsupportedFilter)
	}
	damaged, err := number(params, "DamagedRowsBeforeError", 0)
	if err != nil {
		return nil, err
	}
	if damaged != 0 {
		return nil, fmt.Errorf("%w: CCITT damaged-row recovery", ErrUnsupportedFilter)
	}
	width, err := number(st.Dict, "Width", 0)
	if err != nil {
		return nil, err
	}
	height, err := number(st.Dict, "Height", 0)
	if err != nil {
		return nil, err
	}
	columns, err := number(params, "Columns", 1728)
	if err != nil {
		return nil, err
	}
	rows, err := number(params, "Rows", 0)
	if err != nil {
		return nil, err
	}
	if rows == 0 {
		rows = height
	}
	if width > 0 && width != columns || height > 0 && height != rows {
		return nil, errors.New("CCITT dimensions disagree with PDF image object")
	}
	blackIs1, err := flag("BlackIs1")
	if err != nil {
		return nil, err
	}
	byteAlign, err := flag("EncodedByteAlign")
	if err != nil {
		return nil, err
	}
	options := faxOptions{
		columns: columns, rows: rows, blackIs1: blackIs1, byteAlign: byteAlign, endOfLine: endOfLine,
	}
	limit := d.opts.MaxDecodedBytes - d.decodedBytes
	if k == 0 {
		if byteAlign {
			return nil, fmt.Errorf("%w: byte-aligned Group 3", ErrUnsupportedFilter)
		}
		return decodeFaxRows(data, options, limit, false)
	}
	return decodeGroup4(data, options, limit)
}

func decodeGroup4(data []byte, opts faxOptions, limit int64) ([]byte, error) {
	return decodeFaxRows(data, opts, limit, true)
}

func decodeFaxRows(data []byte, opts faxOptions, limit int64, group4 bool) ([]byte, error) {
	width, height := opts.columns, opts.rows
	if width < 1 || height < 1 || width > 12000 || height > 12000 ||
		int64(width)*int64(height) > 24_000_000 {
		return nil, fmt.Errorf("%w: CCITT dimensions", ErrLimit)
	}
	stride := (width + 7) / 8
	if int64(stride)*int64(height) > limit {
		return nil, fmt.Errorf("%w: CCITT decoded bytes", ErrLimit)
	}

	output := make([]byte, stride*height)
	if !opts.blackIs1 {
		for i := range output {
			output[i] = 0xff
		}
	}
	bits := faxBits{data: data}
	// An imaginary all-white line precedes the first row.
	last, next := make([]int, 0, width+2), make([]int, 0, width+2)
	last = append(last, width, width)
	for y := range height {
		row := output[y*stride : (y+1)*stride]
		var err error
		if group4 {
			next, err = faxRow(&bits, row, width, last, next[:0], opts.blackIs1)
			last, next = next, last
		} else {
			err = faxMHRow(&bits, row, width, opts)
		}
		if err != nil {
			return nil, fmt.Errorf("decoding CCITT row %d: %w", y+1, err)
		}
		if opts.byteAlign {
			bits.pos = (bits.pos + 7) &^ 7
		}
	}
	if opts.endOfBlock {
		var marker uint32
		for range 24 {
			bit, err := bits.read()
			if err != nil {
				return nil, fmt.Errorf("reading CCITT end of block: %w", err)
			}
			marker = marker<<1 | uint32(bit)
		}
		if marker != 0x001001 {
			return nil, errors.New("missing CCITT end-of-block marker")
		}
	}
	return output, nil
}

// A one-dimensional Group 3 row is a sequence of alternating runs.
// Its optional EOL marker cannot be confused with a run-length code.
func faxMHRow(bits *faxBits, row []byte, width int, options faxOptions) error {
	start := bits.pos
	zeros := 0
	for {
		value, err := bits.read()
		if err != nil {
			return err
		}
		if value == 1 {
			break
		}
		zeros++
	}
	if zeros < 11 {
		if options.endOfLine {
			return errors.New("missing Group 3 end-of-line marker")
		}
		bits.pos = start
	}

	x, black := 0, false
	for runs := 0; x < width; runs++ {
		if runs > 2*width+16 {
			return errors.New("failed to advance in Group 3 row")
		}
		n, err := bits.run(black, width-x)
		if err != nil {
			return err
		}
		if black {
			paintFaxRun(row, x, x+n, options.blackIs1)
		}
		x += n
		black = !black
	}
	return nil
}

func faxRow(
	bits *faxBits, row []byte, width int, previous, changes []int, blackIs1 bool,
) ([]int, error) {
	x, black := -1, false
	for operations := 0; x < width; operations++ {
		if operations > 2*width+16 {
			return nil, errors.New("failed to advance in Group 4 row")
		}
		mode, err := bits.code(_faxModes, 7)
		if err != nil {
			return nil, err
		}
		start := max(0, x)
		if mode == _faxHorizontal {
			a, err := bits.run(black, width-start)
			if err != nil {
				return nil, err
			}
			b, err := bits.run(!black, width-start-a)
			if err != nil {
				return nil, err
			}
			if a+b == 0 {
				return nil, errors.New("empty Group 4 horizontal mode")
			}
			change := start + a
			end := change + b
			if black {
				paintFaxRun(row, start, change, blackIs1)
			} else {
				paintFaxRun(row, change, end, blackIs1)
			}
			changes = appendFaxChange(changes, change, width)
			changes = appendFaxChange(changes, end, width)
			x = end
			continue
		}

		b1 := sort.SearchInts(previous, x+1)
		if b1%2 != 0 && !black || b1%2 == 0 && black {
			b1++
		}
		end := width
		if mode == _faxPass {
			if b1+1 < len(previous) {
				end = previous[b1+1]
			}
		} else {
			end = previous[b1] + mode
		}
		if end < start || end > width || end == x && mode == _faxPass {
			return nil, errors.New("invalid Group 4 transition")
		}
		if black {
			paintFaxRun(row, start, end, blackIs1)
		}
		if mode != _faxPass {
			changes = appendFaxChange(changes, end, width)
			black = !black
		}
		x = end
	}
	return append(changes, width, width), nil
}

func appendFaxChange(changes []int, x, width int) []int {
	if x >= width {
		return changes
	}
	if n := len(changes); n > 0 && changes[n-1] == x {
		return changes[:n-1]
	}
	return append(changes, x)
}

func paintFaxRun(row []byte, start, end int, blackIs1 bool) {
	for x := start; x < end; x++ {
		mask := byte(0x80 >> (x % 8))
		if blackIs1 {
			row[x/8] |= mask
		} else {
			row[x/8] &^= mask
		}
	}
}
