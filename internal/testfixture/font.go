package testfixture

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"strings"
)

// DejaVu Sans 2.37, subset to the alphabet below. PDF character codes start at one.
// The font is a test asset. Its license is in docs/DejaVu-font-notice.txt.
//
//go:embed testdata/DejaVuSans-subset.ttf
var fixtureFont []byte

const fontAlphabet = " ,-.0245:ACFHILPSUabcdefghilmnoprstuvyãçíóõúΩαβγ€ﬁ"

var fontGIDs = [...]uint16{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 41, 42, 43, 44, 45, 46, 49, 50, 51, 52, 53, 54}

const fontWidths = "318 318 361 318 636 636 636 636 337 684 698 575 752 295 557 603 635 732 613 635 550 635 615 352 635 634 278 278 974 634 612 635 411 521 392 634 592 592 613 550 278 612 612 634 764 659 638 592 636 630"
const fontGlyphNames = "/space /comma /hyphen /period /zero /two /four /five /colon /A /C /F /H /I /L /P /S /U /a /b /c /d /e /f /g /h /i /l /m /n /o /p /r /s /t /u /v /y /atilde /ccedilla /iacute /oacute /otilde /uacute /Omega /alpha /beta /gamma /Euro /fi"

func embeddedTextPDF(composite bool) []byte {
	lines := []string{
		"Unicode e fontes incorporadas",
		"Ação, educação, coração e informações.",
		"Código, manhã, órgão, avó e útil.",
		"Preço: € 42,50. Símbolos: α β γ Ω.",
		"Ligadura codificada: ﬁ. Palavra normal: final.",
	}
	if composite {
		lines = []string{
			"Fonte composta Identity-H",
			"Ação, informação, educação e coração. Preço: € 45.",
		}
	}
	chars := []rune(fontAlphabet)
	var cmap, body strings.Builder
	cmap.WriteString("/CIDInit /ProcSet findresource begin 12 dict begin begincmap\n/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n/CMapName /FixtureUnicode def /CMapType 2 def\n1 begincodespacerange\n")
	digits, rangeEnd := 2, "FF"
	if composite {
		digits, rangeEnd = 4, "FFFF"
	}
	fmt.Fprintf(&cmap, "<%0*X> <%s>\nendcodespacerange\n%d beginbfchar\n", digits, 0, rangeEnd, len(chars))
	ids := make(map[rune]int, len(chars))
	for i, ch := range chars {
		ids[ch] = i + 1
		fmt.Fprintf(&cmap, "<%0*X> <%04X>\n", digits, i+1, ch)
	}
	cmap.WriteString("endbfchar\nendcmap CMapName currentdict /CMap defineresource pop end end")
	for i, line := range lines {
		fmt.Fprintf(&body, "BT /F1 12 Tf 1 0 0 1 48 %d Tm <", 760-30*i)
		for _, ch := range line {
			fmt.Fprintf(&body, "%0*X", digits, ids[ch])
		}
		body.WriteString("> Tj ET\n")
	}
	var p pdfFile
	p.add("<< /Type /Catalog /Pages 2 0 R >>")
	p.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	p.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 8 0 R >>")
	if composite {
		p.add("<< /Type /Font /Subtype /Type0 /BaseFont /TSTPDF+DejaVuSans /Encoding /Identity-H /DescendantFonts [9 0 R] /ToUnicode 7 0 R >>")
	} else {
		p.add(fmt.Sprintf("<< /Type /Font /Subtype /TrueType /BaseFont /TSTPDF+DejaVuSans /FontDescriptor 5 0 R /ToUnicode 7 0 R /FirstChar 1 /LastChar %d /Widths [%s] /Encoding << /Type /Encoding /BaseEncoding /WinAnsiEncoding /Differences [1 %s] >> >>", len(chars), fontWidths, fontGlyphNames))
	}
	p.add("<< /Type /FontDescriptor /FontName /TSTPDF+DejaVuSans /Flags 32 /FontBBox [0 -208 889 800] /Ascent 928 /Descent -236 /CapHeight 729 /ItalicAngle 0 /StemV 80 /FontFile2 6 0 R >>")
	p.add(compressedStream(fmt.Sprintf("/Length1 %d", len(fixtureFont)), fixtureFont))
	p.add(stream("", []byte(cmap.String())))
	p.add(stream("", []byte(body.String())))
	if composite {
		p.add("<< /Type /Font /Subtype /CIDFontType2 /BaseFont /TSTPDF+DejaVuSans /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> /FontDescriptor 5 0 R /CIDToGIDMap 10 0 R /W [1 [" + fontWidths + "]] >>")
		gidMap := make([]byte, 2*(len(fontGIDs)+1))
		for i, gid := range fontGIDs {
			binary.BigEndian.PutUint16(gidMap[2*(i+1):], gid)
		}
		p.add(stream("", gidMap))
		return p.objectStream(2, 3, 4, 5, 9)
	}
	return p.bytes()
}
