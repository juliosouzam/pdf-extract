package pdfraw

import (
	"bytes"
	"encoding/ascii85"
	"errors"
	"testing"
)

func decoder(limit int64) *Document {
	o, _ := (Options{MaxDecodedBytes: limit}).normalized()
	return &Document{
		opts:    o,
		decoded: make(map[*Stream][]byte),
		objects: make(map[Ref]Value),
		entries: make(map[int]xrefEntry),
		reading: make(map[Ref]bool),
	}
}

func TestStreamFilterChainAndCache(t *testing.T) {
	want := []byte("BT /F1 12 Tf (compressed native text) Tj ET")
	compressed := deflate(want)
	encoded := make([]byte, ascii85.MaxEncodedLen(len(compressed)))
	n := ascii85.Encode(encoded, compressed)
	encoded = append(encoded[:n], '~', '>')
	st := &Stream{
		Dict: Dict{"Filter": Array{Name("ASCII85Decode"), Name("FlateDecode")}},
		Data: encoded,
	}
	d := decoder(1024)
	got, err := d.Decode(st)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("decoded %q", got)
	}
	before := d.decodedBytes
	_, err = d.Decode(st)
	if err != nil || d.decodedBytes != before {
		t.Fatalf("cache not reused: %d %v", d.decodedBytes, err)
	}
}

func TestASCIIHexAndRunLength(t *testing.T) {
	got, err := decodeHexFilter([]byte(" 61\n62 6>"), 100)
	if err != nil || !bytes.Equal(got, []byte{0x61, 0x62, 0x60}) {
		t.Fatalf("hex: %v %v", got, err)
	}
	got, err = decodeRunLength([]byte{2, 'a', 'b', 'c', 254, 'x', 128}, 100)
	if err != nil || string(got) != "abcxxx" {
		t.Fatalf("run length: %q %v", got, err)
	}
	for _, in := range [][]byte{{1, 'a'}, {255}, {0, 'x'}} {
		if _, err := decodeRunLength(in, 100); err == nil {
			t.Fatalf("malformed run length accepted: %v", in)
		}
	}
	if _, err := decode85([]byte("bad data"), 100); err == nil {
		t.Fatal("missing ASCII85 terminator accepted")
	}
	if _, err := decodeHexFilter([]byte("XX>"), 100); err == nil {
		t.Fatal("invalid ASCIIHex accepted")
	}
}

func TestPNGAllPredictorModes(t *testing.T) {
	// Each row has a different PNG filter; the encoded form is independently
	// generated from the original bytes, including left/up/upper-left values.
	rows := [][]byte{
		{1, 2, 3, 4, 5, 6},
		{30, 10, 50, 60, 20, 90},
		{1, 5, 9, 13, 17, 21},
		{20, 50, 30, 80, 10, 40},
		{70, 20, 80, 30, 90, 40},
	}
	var encoded, want []byte
	const bpp = 2
	for y, row := range rows {
		encoded = append(encoded, byte(y))
		want = append(want, row...)
		for x, v := range row {
			a, b, c := byte(0), byte(0), byte(0)
			if x >= bpp {
				a = row[x-bpp]
			}
			if y > 0 {
				b = rows[y-1][x]
				if x >= bpp {
					c = rows[y-1][x-bpp]
				}
			}
			pred := byte(0)
			switch y {
			case 1:
				pred = a
			case 2:
				pred = b
			case 3:
				pred = byte((int(a) + int(b)) / 2)
			case 4:
				pred = paeth(a, b, c)
			}
			encoded = append(encoded, v-pred)
		}
	}
	params := Dict{
		"Predictor":        float64(15),
		"Colors":           float64(2),
		"Columns":          float64(3),
		"BitsPerComponent": float64(8),
	}
	got, err := applyPredictor(encoded, params, 1024)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("PNG got=%v want=%v err=%v", got, want, err)
	}
	if _, err := applyPredictor(encoded[:len(encoded)-1], params, 1024); err == nil {
		t.Fatal("truncated PNG row accepted")
	}
	params["Columns"] = float64(99999999)
	if _, err := applyPredictor(encoded, params, 64); !errors.Is(err, ErrLimit) {
		t.Fatalf("predictor bomb limit: %v", err)
	}
}

func TestTIFFPredictorPackedAnd16Bit(t *testing.T) {
	for _, test := range []struct {
		bits, colors, columns int
		raw, want             []byte
	}{
		{bits: 8, colors: 1, columns: 4, raw: []byte{10, 3, 7, 1}, want: []byte{10, 13, 20, 21}},
		{bits: 8, colors: 2, columns: 2, raw: []byte{10, 20, 3, 4}, want: []byte{10, 20, 13, 24}},
		{bits: 4, colors: 1, columns: 4, raw: []byte{0x12, 0x34}, want: []byte{0x13, 0x6a}},
		{bits: 16, colors: 1, columns: 3, raw: []byte{0, 255, 0, 1, 0, 2}, want: []byte{0, 255, 1, 0, 1, 2}},
	} {
		params := Dict{
			"Predictor":        float64(2),
			"Colors":           float64(test.colors),
			"Columns":          float64(test.columns),
			"BitsPerComponent": float64(test.bits),
		}
		got, err := applyPredictor(test.raw, params, 1024)
		if err != nil || !bytes.Equal(got, test.want) {
			t.Errorf("TIFF %d: got=%v want=%v err=%v", test.bits, got, test.want, err)
		}
	}
}

func TestDecompressionAndAggregateLimits(t *testing.T) {
	d := decoder(32)
	st := &Stream{
		Dict: Dict{"Filter": Name("FlateDecode")},
		Data: deflate(bytes.Repeat([]byte{'a'}, 1024)),
	}
	if _, err := d.Decode(st); !errors.Is(err, ErrLimit) {
		t.Fatalf("zip bomb: %v", err)
	}
	a := &Stream{Dict: Dict{}, Data: bytes.Repeat([]byte{'x'}, 20)}
	b := &Stream{Dict: Dict{}, Data: bytes.Repeat([]byte{'x'}, 20)}
	if _, err := d.Decode(a); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Decode(b); !errors.Is(err, ErrLimit) {
		t.Fatalf("aggregate bound: %v", err)
	}
	if _, err := d.Decode(
		&Stream{Dict: Dict{"Filter": Name("DCTDecode")}, Data: []byte("image")},
	); !errors.Is(
		err,
		ErrUnsupportedFilter,
	) {
		t.Fatalf("unsupported filter: %v", err)
	}
}

func TestDecodeImageDataUnwrapsASCIIHexTerminalJPEG(t *testing.T) {
	d := decoder(1024)
	img := &Stream{
		Dict: Dict{"Filter": Array{Name("ASCIIHexDecode"), Name("DCTDecode")}},
		Data: []byte("ffd8ffe0>"),
	}
	want := []byte{0xff, 0xd8, 0xff, 0xe0}
	data, jpeg, err := d.DecodeImageData(img)
	if err != nil || !jpeg || !bytes.Equal(data, want) {
		t.Fatalf("wrapped image = %x, jpeg %t, error %v", data, jpeg, err)
	}
	if _, err := d.Decode(img); !errors.Is(err, ErrUnsupportedFilter) {
		t.Fatalf("ordinary stream decoder returned cached JPEG payload: %v", err)
	}
}

func TestDecodeImageDataDoesNotSpendLaterPagesBudget(t *testing.T) {
	d := decoder(32)
	for range 2 {
		img := &Stream{Dict: Dict{"Filter": Name("FlateDecode")}, Data: deflate(bytes.Repeat([]byte{42}, 20))}
		data, jpeg, err := d.DecodeImageData(img)
		if err != nil || jpeg || len(data) != 20 {
			t.Fatalf("image = %x, jpeg=%t, err=%v", data, jpeg, err)
		}
	}
	oversized := &Stream{Dict: Dict{"Filter": Name("FlateDecode")}, Data: deflate(bytes.Repeat([]byte{42}, 33))}
	if _, _, err := d.DecodeImageData(oversized); !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized image error = %v, want ErrLimit", err)
	}
}
