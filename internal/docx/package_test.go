package docx

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

func testParts(word, body string) map[string][]byte {
	var imageData bytes.Buffer
	source := image.NewRGBA(image.Rect(0, 0, 2, 1))
	source.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	source.SetRGBA(1, 0, color.RGBA{B: 255, A: 255})
	if err := png.Encode(&imageData, source); err != nil {
		panic(err)
	}
	return map[string][]byte{
		"[Content_Types].xml":        []byte(`<Types xmlns="` + _types + `"><Override PartName="/custom/body.xml" ContentType="` + _mainType + `"/></Types>`),
		"_rels/.rels":                []byte(`<Relationships xmlns="` + _pkgRel + `"><Relationship Id="m" Type="` + _rel + `/officeDocument" Target="custom/body.xml"/></Relationships>`),
		"custom/body.xml":            []byte(`<w:document xmlns:w="` + word + `" xmlns:r="` + _strictRel + `" xmlns:a="` + _strictDrawing + `"><w:body>` + body + `</w:body></w:document>`),
		"custom/_rels/body.xml.rels": []byte(`<Relationships xmlns="` + _pkgRel + `"><Relationship Id="photo" Type="` + _strictRel + `/image" Target="../media/fig.png"/></Relationships>`),
		"media/fig.png":              imageData.Bytes(),
	}
}

func readTestPackage(t *testing.T, files map[string][]byte, limit int64) (*DocumentResult, error) {
	t.Helper()
	data := testArchive(t, files)
	return Extract(bytes.NewReader(data), int64(len(data)), "renamed.docx", limit)
}

func testArchive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	for name, value := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(value); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

type DocumentResult = document.Document

func TestWordPagesAndImage(t *testing.T) {
	body := `<w:p><w:r><w:t>Ação</w:t><w:drawing><a:blip r:embed="photo"/></w:drawing><w:t> €</w:t><w:br w:type="page"/></w:r></w:p><w:p><w:r><w:t>Depois</w:t></w:r></w:p>`
	d, err := readTestPackage(t, testParts(_strictWord, body), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Pages) != 2 || d.Pages[0].Blocks[0].Text != "Ação €" || d.Pages[1].Blocks[0].Text != "Depois" {
		t.Fatalf("pages = %+v", d.Pages)
	}
	if len(d.Pages[0].Images) != 1 || d.Pages[0].Images[0].Error != "" {
		t.Fatalf("images = %+v", d.Pages[0].Images)
	}
	r, err := d.Pages[0].Images[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || len(got) == 0 {
		t.Fatalf("image bytes: %v", err)
	}
}

func assertStreamMatchesExtract(t *testing.T, files map[string][]byte) {
	t.Helper()
	data := testArchive(t, files)
	want, err := Extract(bytes.NewReader(data), int64(len(data)), "x.docx", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := OpenStream(bytes.NewReader(data), int64(len(data)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	for i := range want.Pages {
		page, err := stream.Next()
		if err != nil {
			t.Fatal(err)
		}
		gotJSON, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		wantJSON, err := json.Marshal(want.Pages[i])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotJSON, wantJSON) {
			t.Fatalf("page %d differs\ngot  %s\nwant %s", i+1, gotJSON, wantJSON)
		}
	}
	if _, err := stream.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("final Next error = %v", err)
	}
}

func TestBreakPairDeduplicatesAndFinalBreakPreservesPage(t *testing.T) {
	body := `<w:p><w:r><w:t>A</w:t><w:br w:type="page"/><w:lastRenderedPageBreak/></w:r></w:p>`
	d, err := readTestPackage(t, testParts(_word, body), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Pages) != 2 || !d.Pages[1].BlankNative {
		t.Fatalf("pages = %+v", d.Pages)
	}
	assertStreamMatchesExtract(t, testParts(_word, body))
}

func TestSectionHeaderAndFootnoteAreAttached(t *testing.T) {
	files := testParts(_word, `<w:p><w:pPr><w:sectPr><w:headerReference w:type="default" r:id="h"/></w:sectPr></w:pPr><w:r><w:t>Body</w:t><w:footnoteReference w:id="1"/></w:r></w:p>`)
	files["custom/_rels/body.xml.rels"] = []byte(`<Relationships xmlns="` + _pkgRel + `"><Relationship Id="h" Type="` + _rel + `/header" Target="header1.xml"/><Relationship Id="f" Type="` + _rel + `/footnotes" Target="footnotes.xml"/></Relationships>`)
	files["custom/header1.xml"] = []byte(`<w:hdr xmlns:w="` + _word + `"><w:p><w:r><w:t>Header</w:t></w:r></w:p></w:hdr>`)
	files["custom/footnotes.xml"] = []byte(`<w:footnotes xmlns:w="` + _word + `"><w:footnote w:id="1"><w:p><w:r><w:t>Note</w:t></w:r></w:p></w:footnote></w:footnotes>`)
	d, err := readTestPackage(t, files, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var header, note bool
	for _, b := range d.Pages[0].Blocks {
		header = header || b.Text == "Header"
		note = note || b.Text == "Note"
	}
	if !header || !note {
		t.Fatalf("blocks = %+v", d.Pages[0].Blocks)
	}
	assertStreamMatchesExtract(t, files)
}

func TestImageCropAfterBlipUsesVisiblePixels(t *testing.T) {
	body := `<w:p><w:r><w:drawing><a:blip r:embed="photo"/><a:srcRect l="50000"/></w:drawing></w:r></w:p>`
	d, err := readTestPackage(t, testParts(_word, body), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Pages[0].Images) != 1 || d.Pages[0].Images[0].Error != "" {
		t.Fatalf("images = %+v", d.Pages[0].Images)
	}
	r, err := d.Pages[0].Images[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	img, _, err := image.Decode(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 1 || img.Bounds().Dy() != 1 {
		t.Fatalf("bounds = %v", img.Bounds())
	}
	rr, _, _, _ := img.At(0, 0).RGBA()
	bb := color.RGBAModel.Convert(img.At(0, 0)).(color.RGBA).B
	if rr > 100 || bb < 200 {
		t.Fatalf("cropped pixel = %#v", img.At(0, 0))
	}
}

func TestContinuousSectionSharesPage(t *testing.T) {
	body := `<w:p><w:r><w:t>A</w:t></w:r></w:p><w:p><w:pPr><w:sectPr><w:type w:val="continuous"/></w:sectPr></w:pPr><w:r><w:t>B</w:t></w:r></w:p>`
	d, err := readTestPackage(t, testParts(_word, body), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Pages) != 1 || len(d.Pages[0].Blocks) != 2 {
		t.Fatalf("pages = %+v", d.Pages)
	}
	assertStreamMatchesExtract(t, testParts(_word, body))
}

func TestPackageBoundsAndTargets(t *testing.T) {
	files := testParts(_word, `<w:p/>`)
	if _, err := readTestPackage(t, files, 32); err == nil {
		t.Fatal("accepted oversized package")
	}
	for _, name := range []string{"../../outside", "/../part", "//external/part", "https://example.invalid/a"} {
		if _, err := targetPart("custom/body.xml", name); err == nil {
			t.Errorf("accepted target %q", name)
		}
	}
	files["[Content_Types].xml"] = []byte(strings.Replace(string(files["[Content_Types].xml"]), _mainType, "application/xml", 1))
	if _, err := readTestPackage(t, files, 1<<20); err == nil {
		t.Fatal("accepted non-Word package")
	}
}
