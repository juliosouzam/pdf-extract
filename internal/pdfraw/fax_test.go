package pdfraw

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestGroup4HorizontalVerticalPassAndPolarity(t *testing.T) {
	// White 2, black 3, white 3; same row; then an all-white row.
	codes := "001" + "0111" + "10" + "1" + "111" + "0001" + "1"
	data := faxTestBits(codes)
	options := faxOptions{columns: 8, rows: 3}
	got, err := decodeGroup4(data, options, 32)
	if err != nil || !bytes.Equal(got, []byte{0xc7, 0xc7, 0xff}) {
		t.Fatalf("decoded %x, error %v", got, err)
	}
	options.blackIs1 = true
	got, err = decodeGroup4(data, options, 32)
	if err != nil || !bytes.Equal(got, []byte{0x38, 0x38, 0x00}) {
		t.Fatalf("inverted decode %x, error %v", got, err)
	}
	if _, err := decodeGroup4(data[:1], options, 32); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated stream: %v", err)
	}
	if _, err := decodeGroup4(data, options, 2); !errors.Is(err, ErrLimit) {
		t.Fatalf("decoded limit: %v", err)
	}
}

// Width 8 has white/black/white runs of 2/3/3, then an all-white row.
func TestGroup3EndOfLineAndBareRuns(t *testing.T) {
	const line = "0111" + "10" + "1000"
	const white = "10011"
	const eol = "000000000001"
	for _, marked := range []bool{false, true} {
		codes := line + white
		if marked {
			codes = eol + line + eol + white
		}
		decoded, err := decodeFaxRows(faxTestBits(codes), faxOptions{
			columns: 8, rows: 2, endOfLine: marked,
		}, 32, false)
		if err != nil || !bytes.Equal(decoded, []byte{0xc7, 0xff}) {
			t.Fatalf("Group 3 with EOL=%t: pixels %x, error %v", marked, decoded, err)
		}
	}
}

func TestGroup4EncodedByteAlign(t *testing.T) {
	// Horizontal then vertical, same row by vertical, and pass to white.
	data := []byte{0b00101111, 0b01000000, 0b11100000, 0b00011000}
	decoded, err := decodeGroup4(data, faxOptions{columns: 8, rows: 3, byteAlign: true}, 32)
	if err != nil || !bytes.Equal(decoded, []byte{0xc7, 0xc7, 0xff}) {
		t.Fatalf("byte-aligned Group 4: pixels %x, error %v", decoded, err)
	}
}

func faxTestBits(codes string) []byte {
	data := make([]byte, (len(codes)+7)/8)
	for i, bit := range []byte(codes) {
		if bit == '1' {
			data[i/8] |= 0x80 >> (i % 8)
		}
	}
	return data
}
