package pdfraw

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

type countingReaderAt struct {
	data         []byte
	payloadStart int64
	payloadReads int
}

func TestOpenReaderAtAndWalkPages(t *testing.T) {
	payload := strings.Repeat("P", 1<<20)
	data, _ := classicPDF(
		[]string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 /MediaBox [0 0 10 10] >>",
			"<< /Type /Page /Parent 2 0 R /Contents 5 0 R >>",
			"<< /Type /Page /Parent 2 0 R /Contents 6 0 R >>",
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(payload), payload),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(payload), payload),
		},
		"/Root 1 0 R",
	)
	middle := bytes.Index(data, []byte(payload)) + len(payload)/2
	src := &countingReaderAt{data: data, payloadStart: int64(middle)}
	doc, err := OpenReaderAt(src, int64(len(data)), Options{MaxDecodedBytes: int64(2 * len(payload))})
	if err != nil {
		t.Fatal(err)
	}
	if src.payloadReads != 0 {
		t.Fatal("opening the PDF fetched a page payload")
	}
	var walked []int
	for range 2 {
		if err := doc.WalkPages(func(page Page) error {
			walked = append(walked, page.Number)
			payloadReads := src.payloadReads
			value, err := doc.Resolve(page.Contents)
			if err != nil {
				return err
			}
			stream, ok := value.(*Stream)
			if !ok || stream.Data != nil || src.payloadReads != payloadReads {
				return errors.New("page stream payload was loaded before Decode")
			}
			if _, err := doc.Decode(stream); err != nil {
				return err
			}
			doc.ResetPageCache()
			if len(doc.objects) != 0 || len(doc.decoded) != 0 || stream.Data != nil {
				return errors.New("the PDF retained page data after cache reset")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if src.payloadReads == 0 {
		t.Fatal("ReaderAt payload was not read by Decode")
	}
	if fmt.Sprint(walked) != "[1 2 1 2]" || doc.RemainingDecodedBytes() != 0 {
		t.Fatalf("walked pages = %v", walked)
	}
	pages, err := doc.Pages()
	if err != nil || len(pages) != 2 {
		t.Fatalf("Pages = %d, err=%v", len(pages), err)
	}
	doc.ResetPageCache()
}

func (r *countingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if r.payloadStart >= off && r.payloadStart < off+int64(len(p)) {
		r.payloadReads++
	}
	if off < 0 || off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(p, r.data[off:])
	if n != len(p) {
		return n, io.EOF
	}
	return n, nil
}

func classicPDF(objects []string, trailer string) ([]byte, int) {
	return prefixedClassicPDF("", objects, trailer)
}

func prefixedClassicPDF(prefix string, objects []string, trailer string) ([]byte, int) {
	var b bytes.Buffer
	b.WriteString(prefix)
	b.WriteString("%PDF-1.7\n%\xE2\xE3\xCF\xD3\n")
	offs := make([]int, len(objects)+1)
	for i, obj := range objects {
		offs[i+1] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offs))
	for _, off := range offs[1:] {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(
		&b,
		"trailer\n<< /Size %d /Root 1 0 R %s >>\nstartxref\n%d\n%%%%EOF\n",
		len(offs),
		trailer,
		xref,
	)
	return b.Bytes(), xref
}
func streamObject(s []byte, extra string) string {
	return fmt.Sprintf("<< /Length %d %s >>\nstream\n%s\nendstream", len(s), extra, s)
}
func deflate(b []byte) []byte {
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

func TestClassicPagesInheritedResourcesAndIndirectLength(t *testing.T) {
	content := "BT /F1 12 Tf 72 700 Td (ola) Tj ET\n% fake: 999 0 obj (ignored) endobj"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 7 0 R] /Count 2 /MediaBox [0 0 600 800] /CropBox [10 20 590 780] /Rotate 90 /Resources 5 0 R >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length 6 0 R >>\nstream\n%s\nendstream", content),
		"<< /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >> >>",
		fmt.Sprint(len(content)),
		"<< /Type /Page /Parent 2 0 R /Rotate 0 /Contents [] >>",
	}
	data, _ := classicPDF(objects, "")
	doc, err := openBytes(data, Options{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := doc.Pages()
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].Number != 1 || pages[1].Rotate != 0 || pages[0].Rotate != 90 {
		t.Fatalf("pages: %+v", pages)
	}
	if pages[0].CropBox != [4]float64{10, 20, 590, 780} || pages[0].Resources["Font"] == nil {
		t.Fatalf("inheritance: %+v", pages[0])
	}
	v, err := doc.Resolve(pages[0].Contents)
	if err != nil {
		t.Fatal(err)
	}
	stream, ok := v.(*Stream)
	if !ok {
		t.Fatalf("expected stream, got %T", v)
	}
	decoded, err := doc.Decode(stream)
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded) != content {
		t.Fatalf("content changed: %q", decoded)
	}
	if _, err := doc.Resolve(Ref{Num: 999, Gen: 0}); err == nil {
		t.Fatal("fake stream object was scanned into xref")
	}
	if _, err := doc.Resolve(Ref{Num: 3, Gen: 1}); err == nil {
		t.Fatal("incorrect reference generation accepted")
	}
	name := filepath.Join(t.TempDir(), "native.pdf")
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(name, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(name, Options{MaxBytes: 20}); !errors.Is(err, ErrLimit) {
		t.Fatalf("file limit: %v", err)
	}
}

func TestXRefOffsetsWithAPrefix(t *testing.T) {
	const prefix = "Content-Type: application/pdf\r\n\r\n"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 100 100] >>",
		"<< /Type /Page /Parent 2 0 R >>",
	}
	plain, _ := classicPDF(objects, "")
	absolute, _ := prefixedClassicPDF(prefix, objects, "")
	for _, tt := range []struct {
		name string
		data []byte
	}{
		{"absolute offsets", absolute},
		{"header-relative table", append([]byte(prefix), plain...)},
		{"header-relative stream", append([]byte(prefix), compressedPDF(false)...)},
		{"header-relative hybrid references", append([]byte(prefix), compressedPDF(true)...)},
		{"distant startxref", append(append([]byte(nil), plain...), bytes.Repeat([]byte(" "), 128<<10)...)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var openers = []func() (*Document, error){
				func() (*Document, error) { return OpenBytes(tt.data, Options{}) },
				func() (*Document, error) {
					return OpenReaderAt(bytes.NewReader(tt.data), int64(len(tt.data)), Options{})
				},
			}
			for i, open := range openers {
				doc, err := open()
				if err != nil {
					t.Fatalf("input mode %d: %v", i, err)
				}
				pages, err := doc.Pages()
				if err != nil || len(pages) != 1 || pages[0].Number != 1 {
					t.Fatalf("input mode %d: pages = %v, err = %v", i, pages, err)
				}
			}
		})
	}
}

func TestIncorrectXRefOffsetIsRejected(t *testing.T) {
	data, xref := classicPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 100 100] >>",
		"<< /Type /Page /Parent 2 0 R >>",
	}, "")
	old := fmt.Sprintf("startxref\n%d\n", xref)
	data = bytes.Replace(data, []byte(old), []byte(fmt.Sprintf("startxref\n%d\n", xref+1)), 1)
	if _, err := openBytes(data, Options{}); err == nil {
		t.Fatal("incorrect xref offset was accepted")
	}
}

func TestIncrementalRevisionPrecedence(t *testing.T) {
	data, previous := classicPDF(
		[]string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 200 300] >>",
			"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
			streamObject([]byte("old"), ""),
		},
		"",
	)
	var b bytes.Buffer
	b.Write(data)
	offset := b.Len()
	fmt.Fprint(&b, "4 0 obj\n", streamObject([]byte("new"), ""), "\nendobj\n")
	xref := b.Len()
	fmt.Fprintf(
		&b,
		"xref\n4 1\n%010d 00000 n \ntrailer\n<< /Size 5 /Root 1 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n",
		offset,
		previous,
		xref,
	)
	d, err := openBytes(b.Bytes(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	v, err := d.Resolve(Ref{Num: 4, Gen: 0})
	if err != nil {
		t.Fatal(err)
	}
	stream, ok := v.(*Stream)
	if !ok {
		t.Fatalf("expected stream, got %T", v)
	}
	got, err := d.Decode(stream)
	if err != nil || string(got) != "new" {
		t.Fatalf("latest content: %q %v", got, err)
	}
	// A newest free entry must not resurrect an object from an earlier revision.
	free := strings.Replace(
		b.String(),
		fmt.Sprintf("%010d 00000 n \ntrailer", offset),
		"0000000000 00001 f \ntrailer",
		1,
	)
	d, err = openBytes([]byte(free), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Resolve(Ref{Num: 4, Gen: 0}); err == nil {
		t.Fatal("free object resurrected from older xref")
	}
}

func compressedPDF(hybrid bool) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.5\n")
	off := make(map[int]int)
	writeObj := func(n int, obj string) { off[n] = b.Len(); fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", n, obj) }
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(4, streamObject(deflate([]byte("BT (object stream) Tj ET")), "/Filter /FlateDecode"))
	a := "<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 612 792] >>"
	c := "<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>"
	header := fmt.Sprintf("2 0 3 %d ", len(a)+1)
	writeObj(
		5,
		streamObject(
			deflate([]byte(header+a+" "+c)),
			fmt.Sprintf("/Type /ObjStm /N 2 /First %d /Filter /FlateDecode", len(header)),
		),
	)
	off[6] = b.Len()
	var rows bytes.Buffer
	row := func(kind byte, a uint32, c uint16) {
		rows.WriteByte(kind)
		_ = binary.Write(&rows, binary.BigEndian, a)
		_ = binary.Write(&rows, binary.BigEndian, c)
	}
	row(0, 0, 65535)
	row(1, uint32(off[1]), 0)
	row(2, 5, 0)
	row(2, 5, 1)
	row(1, uint32(off[4]), 0)
	row(1, uint32(off[5]), 0)
	row(1, uint32(off[6]), 0)
	writeObj(
		6,
		streamObject(
			deflate(rows.Bytes()),
			"/Type /XRef /Size 7 /Root 1 0 R /W [1 4 2] /Filter /FlateDecode",
		),
	)
	start := off[6]
	if hybrid {
		start = b.Len()
		b.WriteString("xref\n0 7\n0000000000 65535 f \n")
		for n := 1; n < 7; n++ {
			if n == 2 || n == 3 {
				b.WriteString("0000000000 00000 f \n")
			} else {
				fmt.Fprintf(&b, "%010d 00000 n \n", off[n])
			}
		}
		fmt.Fprintf(&b, "trailer\n<< /Size 7 /Root 1 0 R /XRefStm %d >>\n", off[6])
	}
	fmt.Fprintf(&b, "startxref\n%d\n%%%%EOF\n", start)
	return b.Bytes()
}

func TestXRefAndObjectStreamsAndHybrid(t *testing.T) {
	for _, hybrid := range []bool{false, true} {
		t.Run(fmt.Sprint(hybrid), func(t *testing.T) {
			d, err := openBytes(compressedPDF(hybrid), Options{})
			if err != nil {
				t.Fatal(err)
			}
			pages, err := d.Pages()
			if err != nil {
				t.Fatal(err)
			}
			if len(pages) != 1 || pages[0].MediaBox != [4]float64{0, 0, 612, 792} {
				t.Fatalf("pages: %+v", pages)
			}
			v, err := d.Resolve(pages[0].Contents)
			if err != nil {
				t.Fatal(err)
			}
			stream, ok := v.(*Stream)
			if !ok {
				t.Fatalf("expected stream, got %T", v)
			}
			decoded, err := d.Decode(stream)
			if err != nil || string(decoded) != "BT (object stream) Tj ET" {
				t.Fatalf("decode: %q %v", decoded, err)
			}
		})
	}
}

func TestMalformedObjectsAndCycles(t *testing.T) {
	base := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 100 100] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>",
		streamObject([]byte("text"), ""),
	}
	enc, _ := classicPDF(base, "/Encrypt 7 0 R")
	if _, err := openBytes(enc, Options{}); !errors.Is(err, ErrEncrypted) {
		t.Fatalf("encryption error: %v", err)
	}
	broken, _ := classicPDF(base, "")
	broken = bytes.Replace(broken, []byte("/Length 4"), []byte("/Length 2"), 1)
	d, err := openBytes(broken, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Resolve(Ref{Num: 4, Gen: 0}); err == nil {
		t.Fatal("bad stream length accepted")
	}
	base[1] = "<< /Type /Pages /Kids [2 0 R] /Count 1 /MediaBox [0 0 100 100] >>"
	cyclic, _ := classicPDF(base, "")
	d, err = openBytes(cyclic, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pages(); err == nil {
		t.Fatal("page cycle accepted")
	}
	for _, data := range [][]byte{[]byte("not pdf"), []byte("%PDF-1.7\n"), []byte("%PDF-1.7\nstartxref\n999999\n%%EOF")} {
		if _, err := openBytes(data, Options{}); err == nil {
			t.Errorf("malformed file accepted: %q", data)
		}
	}
	if _, err := openBytes(cyclic, Options{MaxObjects: 2}); !errors.Is(err, ErrLimit) {
		t.Fatalf("object limit: %v", err)
	}
}

func TestResolveReferenceLoop(t *testing.T) {
	data, _ := classicPDF([]string{"<< /Type /Catalog /Pages 2 0 R >>", "3 0 R", "2 0 R"}, "")
	d, err := openBytes(data, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Resolve(Ref{Num: 2, Gen: 0}); err == nil {
		t.Fatal("reference loop accepted")
	}
}

func TestBundledRealWriterFixtures(t *testing.T) {
	for _, name := range testfixture.PDFNames() {
		path := testfixture.PDF(t, name)
		t.Run(name, func(t *testing.T) {
			d, err := Open(path, Options{})
			if err != nil {
				t.Fatal(err)
			}
			pages, err := d.Pages()
			if err != nil {
				t.Fatal(err)
			}
			var contents func(Value) error
			contents = func(v Value) error {
				v, err := d.Resolve(v)
				if err != nil {
					return err
				}
				switch x := v.(type) {
				case nil:
					return nil
				case Array:
					for _, child := range x {
						if err := contents(child); err != nil {
							return err
						}
					}
					return nil
				case *Stream:
					_, err := d.Decode(x)
					return err
				default:
					return fmt.Errorf("unexpected Contents type %T", v)
				}
			}
			for _, p := range pages {
				if err := contents(p.Contents); err != nil {
					t.Fatalf("page %d: %v", p.Number, err)
				}
			}
		})
	}
}
