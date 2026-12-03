// Package testfixture generates small synthetic inputs for parser and API tests.
package testfixture

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// PDFNames returns the names of the native layout fixtures in reading order.
func PDFNames() []string {
	return []string{
		"01-relatorio-nativo.pdf", "02-duas-colunas.pdf", "03-unicode-embedded.pdf",
		"04-form-xobject.pdf", "05-pagina-rotacionada.pdf", "06-somente-imagem.pdf",
		"07-xref-object-streams.pdf", "08-type0-identity-h.pdf", "09-tabela-simples.pdf",
	}
}

// PDF writes an independently authored fixture to the caller's temporary directory.
func PDF(t testing.TB, name string) string {
	t.Helper()
	var data []byte
	switch name {
	case "01-relatorio-nativo.pdf":
		data = nativeReport(false)
	case "02-duas-colunas.pdf":
		data = nativeColumns()
	case "03-unicode-embedded.pdf":
		data = embeddedTextPDF(false)
	case "04-form-xobject.pdf":
		data = nativeForm()
	case "05-pagina-rotacionada.pdf":
		data = nativeRotation()
	case "06-somente-imagem.pdf":
		data = imageOnlyPDF()
	case "07-xref-object-streams.pdf":
		data = nativeReport(true)
	case "08-type0-identity-h.pdf":
		data = embeddedTextPDF(true)
	case "09-tabela-simples.pdf":
		data = nativeTable()
	default:
		t.Fatalf("unknown native PDF fixture %q", name)
	}
	return writeTemp(t, name, data)
}

func writeTemp(t testing.TB, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

type pdfFile struct{ objects []string }

func (p *pdfFile) add(body string) int { p.objects = append(p.objects, body); return len(p.objects) }

func writeObject(out *bytes.Buffer, id int, body string) {
	fmt.Fprintf(out, "%d 0 obj\n%s\nendobj\n", id, body)
}

func (p *pdfFile) bytes() []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(p.objects)+1)
	for i, body := range p.objects {
		offsets[i+1] = out.Len()
		writeObject(&out, i+1, body)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, off := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Root 1 0 R /Size %d >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xref)
	return out.Bytes()
}

// objectStream packs the chosen non-stream objects into one /ObjStm and
// describes every object, including the xref itself, with seven-byte entries.
func (p *pdfFile) objectStream(ids ...int) []byte {
	objectStreamID := len(p.objects) + 1
	xrefID := objectStreamID + 1
	rows := make([]byte, 7*(xrefID+1))
	var header, members strings.Builder
	for index, id := range ids {
		fmt.Fprintf(&header, "%d %d ", id, members.Len())
		members.WriteString(p.objects[id-1])
		members.WriteByte('\n')
		xrefEntry(rows, id, 2, objectStreamID, index)
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	for i, body := range p.objects {
		id := i + 1
		if rows[id*7] == 2 {
			continue
		}
		xrefEntry(rows, id, 1, out.Len(), 0)
		writeObject(&out, id, body)
	}
	xrefEntry(rows, objectStreamID, 1, out.Len(), 0)
	dict := fmt.Sprintf("/Type /ObjStm /N %d /First %d", len(ids), header.Len())
	writeObject(&out, objectStreamID, compressedStream(dict, []byte(header.String()+members.String())))
	return finishXRefStream(&out, rows, "")
}

func xrefEntry(rows []byte, id int, kind byte, first, second int) {
	row := rows[7*id : 7*id+7]
	row[0] = kind
	binary.BigEndian.PutUint32(row[1:5], uint32(first))
	binary.BigEndian.PutUint16(row[5:7], uint16(second))
}

func finishXRefStream(out *bytes.Buffer, rows []byte, trailer string) []byte {
	id := len(rows)/7 - 1
	offset := out.Len()
	xrefEntry(rows, 0, 0, 0, 65535)
	xrefEntry(rows, id, 1, offset, 0)
	dict := fmt.Sprintf("/Type /XRef /Root 1 0 R /Size %d /W [1 4 2] %s", id+1, trailer)
	writeObject(out, id, compressedStream(dict, rows))
	fmt.Fprintf(out, "startxref\n%d\n%%%%EOF\n", offset)
	return out.Bytes()
}

func stream(dict string, data []byte) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", dict, len(data), data)
}
func compressedStream(dict string, data []byte) string {
	return stream(dict+" /Filter /FlateDecode", flateData(data))
}
func flateData(data []byte) []byte {
	var out bytes.Buffer
	z := zlib.NewWriter(&out)
	_, _ = z.Write(data)
	_ = z.Close()
	return out.Bytes()
}
func font(name string) string {
	return fmt.Sprintf("<< /Type /Font /Subtype /Type1 /BaseFont /%s /Encoding /WinAnsiEncoding >>", name)
}
func literal(text string) string {
	var b strings.Builder
	b.WriteByte('(')
	for _, r := range text {
		switch r {
		case '•':
			r = 0x95
		case '€':
			r = 0x80
		case '\\', '(', ')':
			b.WriteByte('\\')
		}
		if r > 255 {
			panic(fmt.Sprintf("missing WinAnsi mapping for fixture glyph %q", r))
		}
		b.WriteByte(byte(r))
	}
	b.WriteByte(')')
	return b.String()
}
func imageOnlyPDF() []byte {
	var p pdfFile
	p.add("<< /Type /Catalog /Pages 2 0 R >>")
	p.add("<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	p.add("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << /XObject << /Im 4 0 R >> >> /Contents 5 0 R >>")
	p.add(stream("/Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceRGB /BitsPerComponent 8", []byte{255, 255, 255, 0, 0, 0, 0, 0, 255, 255, 255, 0}))
	p.add(stream("", []byte("q 200 0 0 200 0 0 cm /Im Do Q")))
	return p.bytes()
}
