package docx

import (
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

const (
	_word          = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	_strictWord    = "http://purl.oclc.org/ooxml/wordprocessingml/main"
	_drawing       = "http://schemas.openxmlformats.org/drawingml/2006/main"
	_strictDrawing = "http://purl.oclc.org/ooxml/drawingml/main"
	_vml           = "urn:schemas-microsoft-com:vml"
	_compat        = "http://schemas.openxmlformats.org/markup-compatibility/2006"
)

type drawingRef struct {
	id        string
	transform mediaTransform
}

type bodyReader struct {
	parts             parts
	main              string
	links             map[string]relationship
	limit, mediaLimit int64
	doc               *document.Document
	page              *document.Page

	paragraph                                  strings.Builder
	ids                                        []string
	seen                                       map[string]bool
	order                                      int
	depth, bodyDepth                           int
	paraDepth, runDepth, propsDepth, textDepth int
	drawingDepth, skipDepth, pictureStart      int
	hidden                                     bool
	drawings                                   []drawingRef
	drawingTransform                           mediaTransform
	pageHasData                                bool
	lastBreak                                  string

	sectionPending                               bool
	sectionStart, sectionDepth, sectionPageStart int
	sectionHeaders, sectionFooters               map[string]string
	sectionTitle                                 bool
	sectionType                                  string
	sections                                     []sectionInfo
	notes                                        map[int][]noteRef
}

func (b *bodyReader) warn(reason string) {
	if b.page == nil {
		return
	}
	if b.seen == nil {
		b.seen = make(map[string]bool)
	}
	if !b.seen[reason] {
		b.seen[reason] = true
		b.page.Warnings = append(b.page.Warnings, reason)
	}
}
func (b *bodyReader) omit(reason string) {
	b.page.Partial = true
	b.page.GeometryIncomplete = true
	b.warn(reason)
}

func (b *bodyReader) appendText(value, source string) error {
	if value == "" {
		return nil
	}
	if int64(len(value)) > b.limit || len(b.page.Spans) >= 250000 {
		return errors.New("DOCX output exceeds text limit")
	}
	b.limit -= int64(len(value))
	b.order++
	id := "body-" + strconv.Itoa(b.order)
	b.ids = append(b.ids, id)
	b.page.Spans = append(b.page.Spans, document.Span{ID: id, Text: value, Source: source, Order: b.order, MCID: -1})
	b.paragraph.WriteString(value)
	b.pageHasData = true
	b.lastBreak = ""
	return nil
}

func (b *bodyReader) flushParagraph() {
	if b.page == nil {
		return
	}
	if text := strings.TrimSpace(b.paragraph.String()); text != "" {
		b.page.Blocks = append(b.page.Blocks, document.Block{Type: "paragraph", Method: "ooxml", Text: text, SpanIDs: append([]string(nil), b.ids...)})
	}
	b.paragraph.Reset()
	b.ids = nil
}

func (b *bodyReader) endParagraph() {
	b.flushParagraph()
	if b.sectionPending {
		kind := b.sectionType
		b.finishSection()
		if kind != "continuous" && b.pageHasData {
			b.newPage()
			if kind == "oddPage" && b.page.Number%2 == 0 || kind == "evenPage" && b.page.Number%2 != 0 {
				b.newPage()
			}
			b.lastBreak = "section"
		}
		b.sectionStart = b.page.Number
	}
}

func (b *bodyReader) newPage() {
	b.doc.Pages = append(b.doc.Pages, document.Page{Number: len(b.doc.Pages) + 1, Pagination: "docx_breaks"})
	b.page = &b.doc.Pages[len(b.doc.Pages)-1]
	b.pageHasData = false
	b.lastBreak = ""
	b.seen = make(map[string]bool)
}

func (b *bodyReader) requestBreak(reason string) {
	if reason == "lastRenderedPageBreak" && (b.lastBreak == "br" || b.lastBreak == "section" || b.lastBreak == "pageBreakBefore") || reason == "br" && b.lastBreak == "lastRenderedPageBreak" {
		b.lastBreak = "merged"
		return
	}
	if reason == "pageBreakBefore" && !b.pageHasData {
		return
	}
	b.flushParagraph()
	b.newPage()
	b.lastBreak = reason
}

func imageID(e xml.StartElement, key string) string {
	if id := attr(e, _rel, key); id != "" {
		return id
	}
	return attr(e, _strictRel, key)
}
func wordAttr(e xml.StartElement, key string) string {
	if v := attr(e, _word, key); v != "" {
		return v
	}
	if v := attr(e, _strictWord, key); v != "" {
		return v
	}
	return attr(e, "", key)
}

func updateMediaTransform(t *mediaTransform, e xml.StartElement) {
	switch e.Name.Local {
	case "xfrm":
		if v := attr(e, "", "rot"); v != "" && v != "0" {
			if n, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
				t.Rotation = n / 60000
			} else {
				t.Unsupported = true
			}
		}
		if v := attr(e, "", "flipH"); v == "1" || strings.EqualFold(v, "true") {
			t.FlipH = true
		}
		if v := attr(e, "", "flipV"); v == "1" || strings.EqualFold(v, "true") {
			t.FlipV = true
		}
	case "srcRect", "imagedata":
		vml := e.Name.Local == "imagedata"
		parse := func(name string) float64 {
			if vml {
				name = "crop" + map[string]string{"l": "left", "t": "top", "r": "right", "b": "bottom"}[name]
			}
			v := attr(e, "", name)
			if v == "" {
				return 0
			}
			scale := 100000.0
			switch {
			case strings.HasSuffix(v, "%"):
				v = strings.TrimSuffix(v, "%")
				scale = 100
			case vml && strings.HasSuffix(v, "f"):
				v = strings.TrimSuffix(v, "f")
				scale = 65536
			case vml:
				scale = 1
			}
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				t.Unsupported = true
				return 0
			}
			return n / scale
		}
		t.Left, t.Top, t.Right, t.Bottom = parse("l"), parse("t"), parse("r"), parse("b")
	}
}

func isPicture(e xml.StartElement) bool {
	return e.Name.Local == "pic" && (e.Name.Space == "http://schemas.openxmlformats.org/drawingml/2006/picture" || e.Name.Space == "http://purl.oclc.org/ooxml/drawingml/picture")
}

func (b *bodyReader) finishSection() {
	if b.sectionStart == 0 {
		b.sectionStart = b.page.Number
	}
	b.sections = append(b.sections, sectionInfo{First: b.sectionStart, Last: b.page.Number, HeaderRefs: b.sectionHeaders, FooterRefs: b.sectionFooters, TitlePage: b.sectionTitle, PageStart: b.sectionPageStart})
	b.sectionHeaders = nil
	b.sectionFooters = nil
	b.sectionTitle = false
	b.sectionType = ""
	b.sectionPageStart = 0
	b.sectionPending = false
	b.sectionStart = 0
}

func (b *bodyReader) parseSection(e xml.StartElement) {
	if b.sectionStart == 0 {
		b.sectionStart = b.page.Number
	}
	if b.sectionHeaders == nil {
		b.sectionHeaders = make(map[string]string)
	}
	if b.sectionFooters == nil {
		b.sectionFooters = make(map[string]string)
	}
	if e.Name.Local == "headerReference" {
		if id := imageID(e, "id"); id != "" {
			kind := wordAttr(e, "type")
			if kind == "" {
				kind = "default"
			}
			b.sectionHeaders[kind] = id
		}
	}
	if e.Name.Local == "footerReference" {
		if id := imageID(e, "id"); id != "" {
			kind := wordAttr(e, "type")
			if kind == "" {
				kind = "default"
			}
			b.sectionFooters[kind] = id
		}
	}
	if e.Name.Local == "titlePg" {
		b.sectionTitle = onOff(e)
	}
	if e.Name.Local == "pgNumType" {
		if n, err := strconv.Atoi(wordAttr(e, "start")); err == nil && n > 0 {
			b.sectionPageStart = n
		}
	}
	if e.Name.Local == "type" {
		b.sectionType = wordAttr(e, "val")
	}
	if e.Name.Local == "sectPr" {
		b.sectionType = wordAttr(e, "type")
		b.sectionPending = b.depth != b.bodyDepth+1
		b.sectionDepth = b.depth
	}
}

func (b *bodyReader) addImage(ref drawingRef) {
	file := b.parts[b.targetFor(ref.id)]
	id := fmt.Sprintf("page-%d-image-%d", b.page.Number, len(b.page.Images)+1)
	image := makeMedia(id, file, ref.transform, b.mediaLimit)
	b.page.Images = append(b.page.Images, image)
	b.page.HasGraphics = true
	b.pageHasData = true
	b.lastBreak = ""
	if image.Error != "" {
		b.page.Partial = true
		b.page.GeometryIncomplete = true
		b.warn(image.Error)
	}
}
func (b *bodyReader) targetFor(id string) string {
	link, ok := b.links[id]
	if !ok || !link.is("image") || link.mode == "External" {
		return ""
	}
	target, err := targetPart(b.main, link.target)
	if err != nil {
		return ""
	}
	return target
}

func (b *bodyReader) read(data []byte) ([]document.Page, []sectionInfo, map[int][]noteRef, error) {
	b.doc = &document.Document{FormatVersion: "docx-flow/2"}
	b.notes = make(map[int][]noteRef)
	b.sectionStart = 1
	b.newPage()
	foundBody := false
	for tok, err := range tokens(data) {
		if err != nil {
			return nil, nil, nil, err
		}
		switch e := tok.(type) {
		case xml.StartElement:
			b.depth++
			word := e.Name.Space == _word || e.Name.Space == _strictWord
			if b.depth == 1 && (!word || e.Name.Local != "document") {
				return nil, nil, nil, errors.New("unexpected WordprocessingML document root")
			}
			if word && e.Name.Local == "body" && b.depth == 2 {
				if foundBody {
					return nil, nil, nil, errors.New("duplicate DOCX body")
				}
				b.bodyDepth = b.depth
				foundBody = true
			}
			if b.bodyDepth == 0 || b.skipDepth != 0 {
				continue
			}
			if word {
				switch e.Name.Local {
				case "p":
					if b.paraDepth != 0 {
						return nil, nil, nil, errors.New("nested DOCX paragraphs")
					}
					b.paraDepth = b.depth
				case "pPr":
					if wordAttr(e, "pageBreakBefore") == "true" {
						b.requestBreak("pageBreakBefore")
					}
				case "pageBreakBefore":
					v := wordAttr(e, "val")
					if v == "" || (v != "false" && v != "0" && v != "off") {
						b.requestBreak("pageBreakBefore")
					}
				case "r":
					b.runDepth = b.depth
					b.hidden = false
				case "rPr":
					b.propsDepth = b.depth
				case "vanish":
					if b.runDepth != 0 && b.propsDepth != 0 {
						v := wordAttr(e, "val")
						b.hidden = v != "false" && v != "0" && v != "off"
					}
				case "t":
					if b.paraDepth != 0 && b.runDepth != 0 && b.propsDepth == 0 && !b.hidden {
						b.textDepth = b.depth
					}
				case "tab", "cr", "noBreakHyphen", "softHyphen":
					if b.paraDepth != 0 && b.runDepth != 0 && b.propsDepth == 0 && !b.hidden {
						v := "\t"
						if e.Name.Local == "cr" {
							v = "\n"
						}
						if e.Name.Local == "noBreakHyphen" {
							v = "‑"
						}
						if e.Name.Local == "softHyphen" {
							v = "\u00ad"
						}
						if err := b.appendText(v, "ooxml"); err != nil {
							return nil, nil, nil, err
						}
					}
				case "br":
					if wordAttr(e, "type") == "page" {
						if !b.hidden {
							b.requestBreak("br")
						}
					} else if b.paraDepth != 0 && !b.hidden {
						if err := b.appendText("\n", "ooxml"); err != nil {
							return nil, nil, nil, err
						}
					}
				case "lastRenderedPageBreak":
					if !b.hidden {
						b.requestBreak("lastRenderedPageBreak")
					}
				case "footnoteReference", "endnoteReference":
					if b.hidden {
						continue
					}
					id := wordAttr(e, "id")
					if id != "" {
						kind := "footnote"
						if e.Name.Local == "endnoteReference" {
							kind = "endnote"
						}
						b.notes[b.page.Number] = append(b.notes[b.page.Number], noteRef{Kind: kind, ID: id})
					}
				case "sectPr":
					b.parseSection(e)
				case "headerReference", "footerReference", "titlePg", "pgNumType", "type":
					if b.sectionDepth > 0 {
						b.parseSection(e)
					}
				case "del", "moveFrom", "rPrChange", "pPrChange", "sectPrChange":
					b.skipDepth = b.depth
				case "drawing", "pict":
					if b.hidden {
						b.skipDepth = b.depth
					} else {
						b.drawingDepth = b.depth
						b.drawings = b.drawings[:0]
						b.pictureStart = 0
						b.drawingTransform = mediaTransform{}
					}
				case "tbl":
					b.omit("DOCX: table text in row order, cell structure unavailable")
				case "altChunk", "object", "txbxContent", "sym", "numPr", "subDoc", "contentPart":
					b.omit("DOCX: unsupported " + e.Name.Local)
					b.skipDepth = b.depth
				}
			} else if e.Name.Space == _compat && e.Name.Local == "AlternateContent" {
				b.omit("DOCX: unrendered alternate content")
				b.skipDepth = b.depth
			} else if b.drawingDepth != 0 && isPicture(e) {
				b.pictureStart = len(b.drawings)
				b.drawingTransform = mediaTransform{}
			} else if b.drawingDepth != 0 && (e.Name.Space == _drawing || e.Name.Space == _strictDrawing) && e.Name.Local == "blip" {
				b.drawings = append(b.drawings, drawingRef{id: imageID(e, "embed"), transform: b.drawingTransform})
			} else if b.drawingDepth != 0 && (e.Name.Space == _drawing || e.Name.Space == _strictDrawing) && (e.Name.Local == "srcRect" || e.Name.Local == "xfrm") {
				updateMediaTransform(&b.drawingTransform, e)
				for i := b.pictureStart; i < len(b.drawings); i++ {
					b.drawings[i].transform = b.drawingTransform
				}
			} else if b.drawingDepth != 0 && e.Name.Space == _vml && e.Name.Local == "imagedata" {
				tr := b.drawingTransform
				updateMediaTransform(&tr, e)
				b.drawings = append(b.drawings, drawingRef{id: imageID(e, "id"), transform: tr})
			}
		case xml.CharData:
			if b.textDepth == b.depth && b.skipDepth == 0 && !b.hidden {
				if err := b.appendText(string(e), "ooxml"); err != nil {
					return nil, nil, nil, err
				}
			}
		case xml.EndElement:
			if b.depth == b.sectionDepth {
				b.sectionDepth = 0
			}
			if b.depth == b.skipDepth {
				b.skipDepth = 0
			}
			if b.depth == b.textDepth {
				b.textDepth = 0
			}
			if b.depth == b.drawingDepth {
				for _, ref := range b.drawings {
					b.addImage(ref)
				}
				b.drawingDepth = 0
			}
			if b.depth == b.paraDepth {
				b.endParagraph()
				b.paraDepth = 0
			}
			if b.depth == b.propsDepth {
				b.propsDepth = 0
			}
			if b.depth == b.runDepth {
				b.runDepth = 0
				b.hidden = false
			}
			if b.depth == b.bodyDepth {
				b.bodyDepth = 0
			}
			b.depth--
		}
	}
	if !foundBody {
		return nil, nil, nil, errors.New("missing DOCX body")
	}
	b.endParagraph()
	if b.sectionStart != 0 {
		b.finishSection()
	}
	for i := range b.doc.Pages {
		p := &b.doc.Pages[i]
		p.Number = i + 1
		p.BlankNative = len(p.Blocks) == 0 && len(p.Images) == 0 && !p.Partial
		p.Pagination = "docx_breaks"
	}
	if len(b.doc.Pages) == 1 && len(b.sections) == 1 {
		b.doc.Pages[0].Pagination = "docx_logical"
	}
	return b.doc.Pages, b.sections, b.notes, nil
}
