package pdftext

import (
	"bytes"
	"compress/zlib"
	"encoding/ascii85"
	"testing"
)

func TestInlinePackedRowsHaveIndependentPadding(t *testing.T) {
	data := []byte("/W 3 /H 3 /CS /G /BPC 1 ID \xa0\x20\x60 EI")
	_, pixels, next, supported, err := inlineImage(data, 0)
	if err != nil || !supported || next != len(data) || string(pixels) != "\xa0\x20\x60" {
		t.Fatalf("packed rows = %x, offset %d, supported %v, error %v", pixels, next, supported, err)
	}
}

func TestInlineExactPayloadIgnoresBinaryEI(t *testing.T) {
	payload := []byte("a EI b")
	data := append([]byte("/W 6 /H 1 /BPC 8 /CS /G ID "), payload...)
	data = append(data, []byte(" EI Q")...)
	dict, got, next, supported, err := inlineImage(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !supported || !bytes.Equal(got, payload) || next != len(data)-2 || dict["Width"] != float64(6) {
		t.Fatalf("dict=%#v payload=%q next=%d supported=%v", dict, got, next, supported)
	}
}

func TestInlineShortAndLongDictionaryForms(t *testing.T) {
	for _, input := range []string{
		"/W 1 /H 1 /BPC 8 /CS /G ID \x00 EI",
		"/Width 1 /Height 1 /BitsPerComponent 8 /ColorSpace /DeviceGray ID \x00 EI",
	} {
		_, payload, _, supported, err := inlineImage([]byte(input), 0)
		if err != nil || !supported || len(payload) != 1 {
			t.Fatalf("input %q: payload=%x supported=%v err=%v", input, payload, supported, err)
		}
	}
}

func TestInlineFilteredBoundariesDoNotUseBinaryEI(t *testing.T) {
	jpeg := []byte{0xff, 0xd8, 'x', ' ', 'E', 'I', ' ', 'y', 0xff, 0xd9}
	data := append([]byte("/W 1 /H 1 /BPC 8 /CS /G /F /DCTDecode ID "), jpeg...)
	data = append(data, []byte(" EI Q")...)
	_, payload, next, supported, err := inlineImage(data, 0)
	if err != nil || supported || !bytes.Equal(payload, jpeg) || next != len(data)-2 {
		t.Fatalf("jpeg payload=%x next=%d supported=%v err=%v", payload, next, supported, err)
	}

	ascii85 := []byte("abc ~> ")
	data = append([]byte("/W 1 /H 1 /BPC 8 /CS /G /F /ASCII85Decode ID "), ascii85...)
	data = append(data, []byte(" EI Q")...)
	_, payload, next, supported, err = inlineImage(data, 0)
	if err != nil || supported || !bytes.Equal(payload, []byte("abc ~>")) || next != len(data)-2 {
		t.Fatalf("ascii85 payload=%x next=%d supported=%v err=%v", payload, next, supported, err)
	}
}

func TestInlineFilterChainUsesFirstFilterBoundary(t *testing.T) {
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	_, _ = writer.Write([]byte("inline chain"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	encoded := make([]byte, ascii85.MaxEncodedLen(compressed.Len()))
	n := ascii85.Encode(encoded, compressed.Bytes())
	encoded = encoded[:n]
	payload := append(encoded, []byte("~>")...)
	data := append([]byte("/W 1 /H 1 /BPC 8 /CS /G /F [/ASCII85Decode /FlateDecode] ID "), payload...)
	data = append(data, []byte(" EI ")...)
	data = append(data, bytes.Repeat([]byte{'q'}, 10000)...)
	dict, got, next, supported, err := inlineImage(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	headerLen := len("/W 1 /H 1 /BPC 8 /CS /G /F [/ASCII85Decode /FlateDecode] ID ")
	if supported || !bytes.Equal(got, payload) || next != headerLen+len(payload)+3 {
		t.Fatalf("dict=%v payload=%d next=%d supported=%v", dict, len(got), next, supported)
	}
}

func TestInlineJPEGSkipsEOIInsideAPP(t *testing.T) {
	jpeg := []byte{0xff, 0xd8, 0xff, 0xfe, 0, 10, 'x', 0xff, 0xd9, 'y', 0, 0, 0, 0, 0xff, 0xda, 0, 2, 0xff, 0x00, 0xff, 0xd9}
	data := append([]byte("/W 1 /H 1 /BPC 8 /CS /G /F /DCTDecode ID "), jpeg...)
	data = append(data, []byte(" EI")...)
	_, got, next, _, err := inlineImage(data, 0)
	if err != nil || !bytes.Equal(got, jpeg) || next != len(data) {
		t.Fatalf("JPEG payload=%x next=%d/%d err=%v", got, next, len(data), err)
	}
}
