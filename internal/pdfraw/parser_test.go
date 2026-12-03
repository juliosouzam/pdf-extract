package pdfraw

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestParseValuesAndContentOperators(t *testing.T) {
	data := []byte(
		"%comment\r\n << /Na#6de (a\\(b\\)\\n\\101\\\r\nend) /Hex <4142F> /Array [1 -2 .5 5 0 R true null] >> Tj 12 24 Td",
	)
	v, pos, err := ParseValue(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	d := AsDict(v)
	if string(d["Name"].([]byte)) != "a(b)\nAend" {
		t.Fatalf("literal: %q", d["Name"])
	}
	if !bytes.Equal(d["Hex"].([]byte), []byte{65, 66, 240}) {
		t.Fatalf("hex: %v", d["Hex"])
	}
	want := Array{float64(1), float64(-2), float64(.5), Ref{Num: 5, Gen: 0}, true, nil}
	if !reflect.DeepEqual(d["Array"], want) {
		t.Fatalf("array: %#v", d["Array"])
	}
	for _, want := range []Value{Keyword("Tj"), float64(12), float64(24), Keyword("Td")} {
		v, next, e := ParseValue(data, pos)
		if e != nil {
			t.Fatal(e)
		}
		if !reflect.DeepEqual(v, want) {
			t.Fatalf("got %#v; want %#v", v, want)
		}
		pos = next
	}
	if _, _, e := ParseValue(data, pos); !errors.Is(e, io.EOF) {
		t.Fatalf("end: %v", e)
	}
}

func TestParserRejectsMalformedAndDeepInputs(t *testing.T) {
	for _, input := range []string{"(unterminated", "<zz>", "<< /Key >>", "[1", "/bad#x", "{", strings.Repeat("[", 102) + strings.Repeat("]", 102)} {
		if _, _, err := ParseValue([]byte(input), 0); err == nil {
			t.Errorf("accepted malformed input %q", input)
		}
	}
	if _, _, err := ParseValue([]byte("abc"), -1); err == nil {
		t.Fatal("negative offset accepted")
	}
}

func TestLiteralCRLFAndNestedParentheses(t *testing.T) {
	v, _, err := ParseValue([]byte("(a\r\nb(c)d\re\\777)"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(v.([]byte), []byte{'a', '\n', 'b', '(', 'c', ')', 'd', '\n', 'e', 255}) {
		t.Fatalf("got %q", v)
	}
}

func FuzzParseValue(f *testing.F) {
	for _, s := range []string{"(hello)", "<< /Name /A /Value [1 2 3] >>", "/F1 12 Tf", "<00FF>", "5 0 R", "% comment\nBT"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 8192 {
			t.Skip()
		}
		_, pos, _ := ParseValue(data, 0)
		if pos < 0 || pos > len(data) {
			t.Fatalf("cursor escaped input: %d", pos)
		}
	})
}
