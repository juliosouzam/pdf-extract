package pdftext

import "testing"

func TestCMapRanges(t *testing.T) {
	c, err := parseCMap(
		[]byte(
			"1 begincodespacerange <00> <ff> endcodespacerange 2 beginbfrange <41> <43> <0041> <60> <61> [<00660069> <0066006c>] endbfrange",
		),
	)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "A", "B": "B", "C": "C", "`": "fi", "a": "fl"}
	for k, v := range want {
		if c.unicode[k] != v {
			t.Fatalf("%x got %q want %q", k, c.unicode[k], v)
		}
	}
}

func TestCMapRejectsBadRanges(t *testing.T) {
	for _, s := range []string{"1 beginbfrange <ffff> <0000> <0041> endbfrange", "1 beginbfchar <01> <04> endbfchar", "1 beginbfrange <01> <02> [<0041>] endbfrange"} {
		if _, err := parseCMap([]byte(s)); err == nil {
			t.Fatalf("expected error for %s", s)
		}
	}
}

func TestGlyphNames(t *testing.T) {
	for name, want := range map[string]string{"aacute": "á", "fi": "ﬁ", "uni00660069": "fi", "u1F600": "😀", "f_f_i": "ffi", "A.alt": "A", "unknown": ""} {
		if got := glyphNameToUnicode(name); got != want {
			t.Fatalf("%s -> %q, want %q", name, got, want)
		}
	}
}
