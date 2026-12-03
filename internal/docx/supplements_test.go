package docx

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

func TestParseNotesKeepsOnlyReferencedNoteBody(t *testing.T) {
	data := []byte(`<w:footnotes xmlns:w="` + _word + `"><w:footnote w:id="-1"><w:p><w:r><w:t>separator</w:t></w:r></w:p></w:footnote><w:footnote w:id="1"><w:p><w:r><w:t>Nota 1</w:t></w:r></w:p><w:p><w:r><w:t>continua</w:t></w:r></w:p></w:footnote><w:footnote w:id="2"><w:p><w:r><w:t>Nota 2</w:t></w:r></w:p></w:footnote></w:footnotes>`)
	notes, err := parseNotes(data, "footnote")
	if err != nil {
		t.Fatal(err)
	}
	if len(notes["-1"]) != 0 || len(notes["1"]) != 2 || notes["1"][0].Text != "Nota 1" || notes["1"][1].Text != "continua" {
		t.Fatalf("notes = %#v", notes)
	}
	if len(notes["2"]) != 1 || notes["2"][0].Text != "Nota 2" {
		t.Fatalf("note 2 = %#v", notes["2"])
	}
}

func TestParseSupplementSkipsDeletedText(t *testing.T) {
	data := []byte(`<w:hdr xmlns:w="` + _word + `"><w:p><w:r><w:t>visível</w:t></w:r><w:del><w:r><w:t>apagado</w:t></w:r></w:del></w:p></w:hdr>`)
	paragraphs, err := parseParagraphs(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(paragraphs) != 1 || paragraphs[0].Text != "visível" {
		t.Fatalf("paragraphs = %#v", paragraphs)
	}
}

func TestParseSupplementSkipsVanishAndKeepsInsertedText(t *testing.T) {
	data := []byte(`<w:hdr xmlns:w="` + _word + `"><w:p><w:r><w:rPr><w:vanish/></w:rPr><w:t>oculto</w:t></w:r><w:ins><w:r><w:t>inserido</w:t></w:r></w:ins></w:p></w:hdr>`)
	paragraphs, err := parseParagraphs(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(paragraphs) != 1 || paragraphs[0].Text != "inserido" {
		t.Fatalf("paragraphs = %#v", paragraphs)
	}
}

func TestSettingsEvenAndOddHeaders(t *testing.T) {
	if !settingsEnableEvenOdd([]byte(`<w:settings xmlns:w="` + _word + `"><w:evenAndOddHeaders/></w:settings>`)) {
		t.Fatal("evenAndOddHeaders was not detected")
	}
	if settingsEnableEvenOdd([]byte(`<w:settings xmlns:w="` + _word + `"/>`)) {
		t.Fatal("missing evenAndOddHeaders was enabled")
	}
}

func TestAugmentPagesOrdersVariantsNotesAndLocalMedia(t *testing.T) {
	files := map[string][]byte{
		"word/header-default.xml":            []byte(`<w:hdr xmlns:w="` + _word + `"><w:p><w:r><w:t>Header default</w:t></w:r></w:p></w:hdr>`),
		"word/header-first.xml":              []byte(`<w:hdr xmlns:w="` + _word + `" xmlns:a="` + _drawing + `" xmlns:r="` + _rel + `"><w:p><w:r><w:t>Header first</w:t><w:drawing><a:blip r:embed="img"/></w:drawing></w:r></w:p></w:hdr>`),
		"word/header-even.xml":               []byte(`<w:hdr xmlns:w="` + _word + `"><w:p><w:r><w:t>Header even</w:t></w:r></w:p></w:hdr>`),
		"word/footer.xml":                    []byte(`<w:ftr xmlns:w="` + _word + `"><w:p><w:r><w:t>Footer</w:t></w:r></w:p></w:ftr>`),
		"word/footnotes.xml":                 []byte(`<w:footnotes xmlns:w="` + _word + `"><w:footnote w:id="1"><w:p><w:r><w:t>Note one</w:t></w:r></w:p></w:footnote><w:footnote w:id="2"><w:p><w:r><w:t>Note two</w:t></w:r></w:p></w:footnote></w:footnotes>`),
		"word/settings.xml":                  []byte(`<w:settings xmlns:w="` + _word + `"><w:evenAndOddHeaders/></w:settings>`),
		"word/media/header.png":              pngFixture(t),
		"word/_rels/header-default.xml.rels": []byte(`<Relationships xmlns="` + _pkgRel + `"><Relationship Id="img" Type="` + _rel + `/image" Target="media/header.png"/></Relationships>`),
		"word/_rels/header-first.xml.rels":   []byte(`<Relationships xmlns="` + _pkgRel + `"><Relationship Id="img" Type="` + _rel + `/image" Target="media/header.png"/></Relationships>`),
	}
	relData := `<Relationships xmlns="` + _pkgRel + `"><Relationship Id="hd" Type="` + _rel + `/header" Target="header-default.xml"/><Relationship Id="hf" Type="` + _rel + `/header" Target="header-first.xml"/><Relationship Id="he" Type="` + _rel + `/header" Target="header-even.xml"/><Relationship Id="ft" Type="` + _rel + `/footer" Target="footer.xml"/><Relationship Id="nt" Type="` + _rel + `/footnotes" Target="footnotes.xml"/><Relationship Id="st" Type="` + _rel + `/settings" Target="settings.xml"/></Relationships>`
	files["word/_rels/document.xml.rels"] = []byte(relData)
	parts := zipParts(t, files)
	links, err := parts.relationships("word/_rels/document.xml.rels")
	if err != nil {
		t.Fatal(err)
	}
	pages := []document.Page{{Number: 1, Blocks: []document.Block{{Type: "paragraph", Text: "Body one"}}}, {Number: 2, Blocks: []document.Block{{Type: "paragraph", Text: "Body two"}}}}
	sections := []sectionInfo{
		{First: 1, Last: 1, TitlePage: true, HeaderRefs: map[string]string{"default": "hd", "first": "hf", "even": "he"}, FooterRefs: map[string]string{"first": "ft"}},
		{First: 2, Last: 2, HeaderRefs: map[string]string{}, FooterRefs: map[string]string{}},
	}
	notes := map[int][]noteRef{1: {{Kind: "footnote", ID: "1"}}, 2: {{Kind: "footnote", ID: "2"}, {Kind: "footnote", ID: "404"}}}
	if err := augmentPages(parts, "word/document.xml", links, pages, sections, notes, 1<<20, 1<<20); err != nil {
		t.Fatal(err)
	}
	if len(pages[0].Blocks) != 4 || pages[0].Blocks[0].Text != "Header first" || pages[0].Blocks[1].Text != "Body one" || pages[0].Blocks[2].Text != "Note one" || pages[0].Blocks[3].Text != "Footer" {
		t.Fatalf("page 1 order = %#v", pages[0].Blocks)
	}
	if len(pages[1].Blocks) != 3 || pages[1].Blocks[0].Text != "Header even" || pages[1].Blocks[1].Text != "Body two" || pages[1].Blocks[2].Text != "Note two" {
		t.Fatalf("page 2 order = %#v", pages[1].Blocks)
	}
	if len(pages[1].Warnings) == 0 || !pages[1].Partial {
		t.Fatal("missing warning for orphan note")
	}
	if len(pages[0].Images) != 1 {
		t.Fatalf("header image count = %d", len(pages[0].Images))
	}
	r, err := pages[0].Images[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
}

func pngFixture(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipParts(t *testing.T, files map[string][]byte) parts {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	out := make(parts, len(zr.File))
	for _, file := range zr.File {
		out[file.Name] = file
	}
	return out
}
