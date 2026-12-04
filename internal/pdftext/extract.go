// Package pdftext interprets native PDF text operators and produces Unicode
// glyph spans with positions. It does not rasterize pages or perform OCR.
package pdftext

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

const (
	_maxPageOperators    = 2_000_000
	_maxPageGlyphs       = 500_000
	_maxImageOccurrences = 4096
	_maxFormDepth        = 32
)

type matrix [6]float64

// ImageExporter receives every visible PDF image occurrence while native text
// is being interpreted. It owns image bytes and pixel metadata.
type ImageExporter interface {
	Image(stream *pdfraw.Stream, resources pdfraw.Dict, id string, transform [6]float64, visible []document.Point) document.Image
}

var _identity = matrix{1, 0, 0, 1, 0, 0}

type textState struct {
	ctm, tm, lm                                           matrix
	font                                                  *font
	fontSize, charSpace, wordSpace, hScale, leading, rise float64
	renderMode                                            int
	inText                                                bool
	clip                                                  []document.Point
	clipInitialized                                       bool
	clipUncertain                                         bool
	rectClip                                              clipRectangle
}
type mark struct {
	tag    string
	mcid   int
	actual *string
	start  int
}
type extractor struct {
	doc           *pdfraw.Document
	page          pdfraw.Page
	out           document.Page
	state         textState
	stack         []textState
	marks         []mark
	fontCache     map[string]*font
	activeForms   map[*pdfraw.Stream]bool
	warnings      map[string]bool
	operators     int
	seq           int
	unit          float64
	imageExporter ImageExporter
	imageCount    int
	hasPaint      bool
	glyphScratch  []decodedGlyph
	clipWork      [2][12]document.Point
	unmappedCount int
	path          drawingPath
	pendingClip   bool
}

// Extract reads all pages sequentially and returns glyph spans in content-stream
// order. Layout/read-order reconstruction is deliberately a separate phase.
func Extract(doc *pdfraw.Document) ([]document.Page, error) {
	pages, err := doc.Pages()
	if err != nil {
		return nil, err
	}
	return ExtractNativeWithExporter(doc, pages, nil)
}

// ExtractNativeWithExporter extracts native text and every visible image
// occurrence. The exporter controls image bytes and decoding.
func ExtractNativeWithExporter(
	doc *pdfraw.Document,
	pages []pdfraw.Page,
	exporter ImageExporter,
) ([]document.Page, error) {
	out := make([]document.Page, 0, len(pages))
	var scratch []document.Span
	for i, page := range pages {
		native, err := extractNativePage(doc, page, exporter, scratch)
		if err != nil {
			return nil, err
		}
		native.Spans, scratch = finishPageSpans(native.Spans, i+1 < len(pages))
		out = append(out, native)
	}
	return out, nil
}

// ExtractNativePage extracts one page and returns a bounded, reusable work
// buffer. The returned page owns its spans. The buffer holds no text references.
func ExtractNativePage(
	doc *pdfraw.Document, page pdfraw.Page, exporter ImageExporter, scratch []document.Span,
) (document.Page, []document.Span, error) {
	native, err := extractNativePage(doc, page, exporter, scratch)
	if err != nil {
		return document.Page{}, nil, err
	}
	native.Spans, scratch = finishPageSpans(native.Spans, true)
	if scratch != nil {
		clear(scratch[:len(native.Spans)])
	}
	return native, scratch, nil
}

func extractNativePage(
	doc *pdfraw.Document, page pdfraw.Page, exporter ImageExporter, scratch []document.Span,
) (document.Page, error) {
	box := page.CropBox
	unit := 1.0
	rawUnit, err := doc.Resolve(page.Dict["UserUnit"])
	if err != nil {
		return document.Page{}, err
	}
	if rawUnit != nil {
		n, ok := rawUnit.(float64)
		if !ok || n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return document.Page{}, fmt.Errorf("page %d: invalid UserUnit", page.Number)
		}
		unit = n
	}
	w, h := (box[2]-box[0])*unit, (box[3]-box[1])*unit
	rotation := ((page.Rotate % 360) + 360) % 360
	if rotation%90 != 0 {
		return document.Page{}, fmt.Errorf(
			"page %d: unsupported page rotation %d",
			page.Number,
			page.Rotate,
		)
	}
	if rotation == 90 || rotation == 270 {
		w, h = h, w
	}
	e := &extractor{
		doc:           doc,
		page:          page,
		imageExporter: exporter,
		out: document.Page{
			Number:     page.Number,
			Width:      w,
			Height:     h,
			Rotation:   rotation,
			Pagination: "pdf",
			Spans:      scratch[:0],
			Blocks:     []document.Block{},
		},
		fontCache:   make(map[string]*font),
		activeForms: make(map[*pdfraw.Stream]bool),
		warnings:    make(map[string]bool),
		unit:        unit,
	}
	e.state = textState{ctm: _identity, tm: _identity, lm: _identity, hScale: 1}
	data, err := e.contents(page.Contents, 0)
	if err != nil {
		return document.Page{}, fmt.Errorf("page %d: %w", page.Number, err)
	}
	if err := e.run(data, page.Resources, 0); err != nil {
		return document.Page{}, fmt.Errorf("page %d: %w", page.Number, err)
	}
	e.out.BlankNative = !e.hasPaint && len(e.out.Spans) == 0 && page.Dict["Annots"] == nil
	e.out.UnmappedText = e.out.UnmappedText || e.unmappedCount > 0
	e.out.HasGraphics = e.out.HasGraphics || len(e.out.Images) > 0
	if page.Dict["Annots"] != nil && len(e.out.Spans) == 0 {
		e.out.Partial = true
		e.warn("page annotations or unsupported annotation content require review")
	}
	if len(e.marks) > 0 {
		e.warn("unclosed marked-content sequences; available text was kept")
	}
	if len(e.out.Spans) == 0 && !e.out.BlankNative {
		e.warn("page has no recoverable native text")
	}
	return e.out, nil
}

// finishPageSpans separates a page's public spans from the work buffer for
// the next page. Never retain a very large work buffer just for later pages.
func finishPageSpans(spans []document.Span, morePages bool) (page, scratch []document.Span) {
	const maxScratchSpans = 32 << 10
	reuse := morePages && cap(spans) <= maxScratchSpans
	n := len(spans)
	if !reuse && n > 0 && cap(spans)-n <= n/2 {
		// Transfer the near-full backing array to the page. This avoids a
		// second large live array for an unusually dense or final page.
		return spans[:n:n], nil
	}
	page = make([]document.Span, n)
	copy(page, spans)
	if reuse {
		return page, spans[:0]
	}
	return page, nil
}

func (e *extractor) warn(s string) {
	if !e.warnings[s] && len(e.out.Warnings) < 100 {
		e.out.Warnings = append(e.out.Warnings, s)
		e.warnings[s] = true
	}
}

func (e *extractor) contents(v pdfraw.Value, depth int) ([]byte, error) {
	if depth > 32 {
		return nil, errors.New("content-array nesting limit exceeded")
	}
	v, err := e.doc.Resolve(v)
	if err != nil {
		return nil, err
	}
	switch value := v.(type) {
	case nil:
		return nil, nil
	case *pdfraw.Stream:
		return e.doc.Decode(value)
	case pdfraw.Array:
		var b bytes.Buffer
		for _, v := range value {
			data, err := e.contents(v, depth+1)
			if err != nil {
				return nil, err
			}
			if b.Len()+len(data) > 128<<20 {
				return nil, errors.New("page content exceeds 128 MiB")
			}
			b.Write(data)
			b.WriteByte('\n')
		}
		return b.Bytes(), nil
	default:
		return nil, errors.New("/Contents must be a stream or array of streams")
	}
}

func (e *extractor) run(data []byte, resources pdfraw.Dict, depth int) error {
	if depth > _maxFormDepth {
		return errors.New("recursion limit exceeded in Form XObject")
	}
	var args []pdfraw.Value
	for pos := 0; pos < len(data); {
		value, next, err := pdfraw.ParseValue(data, pos)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("content offset %d: %w", pos, err)
		}
		if next <= pos {
			return errors.New("content parser did not advance")
		}
		pos = next
		op, ok := value.(pdfraw.Keyword)
		if !ok {
			args = append(args, value)
			if len(args) > 4096 {
				return errors.New("content operand limit exceeded")
			}
			continue
		}
		e.operators++
		if e.operators > _maxPageOperators {
			return errors.New("page operator limit exceeded")
		}
		if op == "BI" {
			dict, payload, newPos, supported, err := inlineImage(data, pos)
			if err != nil {
				return err
			}
			if supported || e.imageExporter != nil {
				if e.imageExporter != nil {
					if err := e.captureImage(&pdfraw.Stream{Dict: dict, Data: payload}, resources); err != nil {
						return err
					}
				}
			} else {
				e.out.Partial = true
				e.warn("imagem inline filtrada ou com máscara sem suporte; ocorrência não pôde ser exposta")
			}
			pos = newPos
			clear(args)
			args = args[:0]
			continue
		}
		if err := e.operator(string(op), args, resources, depth); err != nil {
			return fmt.Errorf("operator %s: %w", op, err)
		}
		clear(args)
		args = args[:0]
	}
	return nil
}

func (e *extractor) operator(op string, a []pdfraw.Value, res pdfraw.Dict, depth int) error {
	s := &e.state
	switch op {
	case "S", "s", "f", "F", "f*", "B", "B*", "b", "b*", "n":
		if op != "n" && e.path.hasSegments() && (!s.clipInitialized || s.clipUncertain || len(s.clip) != 0) {
			e.out.HasGraphics = true
			e.hasPaint = true
		}
		if e.pendingClip {
			e.applyPendingClip()
		}
		e.path.reset()
		e.pendingClip = false
		return nil
	case "sh":
		e.out.HasGraphics = true
		e.hasPaint = true
	case "m", "l":
		v, err := numbers(a, 2)
		if err != nil {
			return err
		}
		pt := pointInPage(e, s.ctm, v[0], v[1])
		if op == "m" {
			e.path.moveTo(pt)
		} else {
			e.path.lineTo(pt)
		}
	case "h":
		e.path.close()
	case "c", "v", "y":
		n := 6
		if op != "c" {
			n = 4
		}
		v, err := numbers(a, n)
		if err != nil {
			return err
		}
		e.path.curveTo(pointInPage(e, s.ctm, v[n-2], v[n-1]))
	case "BT":
		s.inText = true
		s.tm = _identity
		s.lm = _identity
	case "ET":
		s.inText = false
	case "q":
		if len(e.stack) >= 256 {
			return errors.New("graphics-state stack limit exceeded")
		}
		e.stack = append(e.stack, *s)
	case "re":
		values, err := numbers(a, 4)
		if err != nil {
			return err
		}
		x, y, width, height := values[0], values[1], values[2], values[3]
		corners := []document.Point{
			pointInPage(e, s.ctm, x, y),
			pointInPage(e, s.ctm, x+width, y),
			pointInPage(e, s.ctm, x+width, y+height),
			pointInPage(e, s.ctm, x, y+height),
		}
		e.path.moveTo(corners[0])
		for _, pt := range corners[1:] {
			e.path.lineTo(pt)
		}
		e.path.close()
	case "W", "W*":
		e.pendingClip = true
	case "Q":
		if len(e.stack) == 0 {
			e.warn("unbalanced Q operator ignored")
		} else {
			*s = e.stack[len(e.stack)-1]
			e.stack = e.stack[:len(e.stack)-1]
		}
	case "cm":
		v, err := numbers(a, 6)
		if err != nil {
			return err
		}
		s.ctm = s.ctm.mul(matrix{v[0], v[1], v[2], v[3], v[4], v[5]})
	case "Tf":
		if len(a) != 2 {
			return errors.New("expected name and size")
		}
		name, ok := a[0].(pdfraw.Name)
		if !ok {
			return errors.New("font operand is not a name")
		}
		size, ok := a[1].(float64)
		if !ok || math.IsNaN(size) || math.IsInf(size, 0) {
			return errors.New("invalid font size")
		}
		fonts, err := resolvedDict(e.doc, res["Font"])
		if err != nil {
			return err
		}
		value, ok := fonts[string(name)]
		if !ok {
			return fmt.Errorf("font resource /%s is missing", name)
		}
		var key string
		if ref, ok := value.(pdfraw.Ref); ok {
			key = "ref:" + strconv.Itoa(ref.Num) + ":" + strconv.Itoa(ref.Gen)
		} else {
			key = fmt.Sprintf("direct:%p:%s", res, name)
		}
		f := e.fontCache[key]
		if f == nil {
			f, err = loadFont(e.doc, value, e.warn)
			if err != nil {
				return err
			}
			e.fontCache[key] = f
		}
		s.font = f
		s.fontSize = size
	case "Tm":
		v, err := numbers(a, 6)
		if err != nil {
			return err
		}
		s.tm = matrix{v[0], v[1], v[2], v[3], v[4], v[5]}
		s.lm = s.tm
	case "Td", "TD":
		v, err := numbers(a, 2)
		if err != nil {
			return err
		}
		if op == "TD" {
			s.leading = -v[1]
		}
		s.lm = s.lm.mul(translate(v[0], v[1]))
		s.tm = s.lm
	case "T*":
		s.lm = s.lm.mul(translate(0, -s.leading))
		s.tm = s.lm
	case "Tc", "Tw", "Tz", "TL", "Ts", "Tr":
		v, err := numbers(a, 1)
		if err != nil {
			return err
		}
		switch op {
		case "Tc":
			s.charSpace = v[0]
		case "Tw":
			s.wordSpace = v[0]
		case "Tz":
			s.hScale = v[0] / 100
		case "TL":
			s.leading = v[0]
		case "Ts":
			s.rise = v[0]
		case "Tr":
			s.renderMode = int(v[0])
		}
	case "Tj", "'", "\"":
		idx := 0
		if op == "\"" {
			if len(a) != 3 {
				return errors.New("expected word spacing, character spacing and string")
			}
			v, err := numbers(a[:2], 2)
			if err != nil {
				return err
			}
			s.wordSpace, s.charSpace = v[0], v[1]
			idx = 2
		} else if len(a) != 1 {
			return errors.New("expected one string")
		}
		if op != "Tj" {
			s.lm = s.lm.mul(translate(0, -s.leading))
			s.tm = s.lm
		}
		data, ok := a[idx].([]byte)
		if !ok {
			return errors.New("text operand is not a string")
		}
		return e.show(data)
	case "TJ":
		if len(a) != 1 {
			return errors.New("expected one array")
		}
		array, ok := a[0].(pdfraw.Array)
		if !ok {
			return errors.New("TJ operand is not an array")
		}
		for _, x := range array {
			switch v := x.(type) {
			case []byte:
				if err := e.show(v); err != nil {
					return err
				}
			case float64:
				s.tm = s.tm.mul(translate(-v*s.fontSize*s.hScale/1000, 0))
			default:
				return errors.New("invalid TJ array item")
			}
		}
	case "Do":
		if len(a) != 1 {
			return errors.New("expected XObject name")
		}
		name := pdfraw.AsName(a[0])
		objects, err := resolvedDict(e.doc, res["XObject"])
		if err != nil {
			return err
		}
		v, ok := objects[name]
		if !ok {
			return fmt.Errorf("XObject /%s not found", name)
		}
		v, err = e.doc.Resolve(v)
		if err != nil {
			return err
		}
		st, ok := v.(*pdfraw.Stream)
		if !ok {
			return errors.New("XObject is not a stream")
		}
		if pdfraw.AsName(st.Dict["Subtype"]) == "Image" {
			if e.imageExporter != nil {
				if err := e.captureImage(st, res); err != nil {
					return err
				}
			}
		}
		if pdfraw.AsName(st.Dict["Subtype"]) != "Form" {
			return nil
		}
		if e.activeForms[st] {
			return errors.New("cyclic Form XObject")
		}
		data, err := e.doc.Decode(st)
		if err != nil {
			return err
		}
		saved := e.state
		savedStack := e.stack
		savedMarks := append([]mark(nil), e.marks...)
		savedPath := e.path
		e.path = drawingPath{}
		savedPendingClip := e.pendingClip
		e.pendingClip = false
		m, err := resolvedArray(e.doc, st.Dict["Matrix"])
		if err != nil {
			return err
		}
		if len(m) > 0 {
			v, err := numbers([]pdfraw.Value(m), 6)
			if err != nil {
				return err
			}
			e.state.ctm = e.state.ctm.mul(matrix{v[0], v[1], v[2], v[3], v[4], v[5]})
		}
		if rawBBox, ok := st.Dict["BBox"]; ok {
			bbox, bboxErr := resolvedArray(e.doc, rawBBox)
			if bboxErr != nil {
				return bboxErr
			}
			values, valuesErr := numbers([]pdfraw.Value(bbox), 4)
			if valuesErr != nil {
				return valuesErr
			}
			form := []document.Point{
				pointInPage(e, e.state.ctm, values[0], values[1]),
				pointInPage(e, e.state.ctm, values[2], values[1]),
				pointInPage(e, e.state.ctm, values[2], values[3]),
				pointInPage(e, e.state.ctm, values[0], values[3]),
			}
			if saved.clipInitialized {
				e.state.clip = clipConvexPolygon(saved.clip, form)
			} else {
				e.state.clip = clipImagePolygon(form, e.out.Width, e.out.Height)
			}
			if e.state.clip == nil {
				e.state.clip = []document.Point{}
			}
			e.state.clipInitialized = true
			e.cacheClipRect()
		}
		formRes := res
		if rv, ok := st.Dict["Resources"]; ok {
			formRes, err = resolvedDict(e.doc, rv)
			if err != nil {
				return err
			}
		}
		e.stack = nil
		e.activeForms[st] = true
		err = e.run(data, formRes, depth+1)
		delete(e.activeForms, st)
		e.state = saved
		e.stack = savedStack
		e.marks = savedMarks
		e.path = savedPath
		e.pendingClip = savedPendingClip
		return err
	case "BMC", "BDC":
		need := 1
		if op == "BDC" {
			need = 2
		}
		if len(a) != need {
			return errors.New("invalid marked-content operands")
		}
		tag := pdfraw.AsName(a[0])
		m := mark{tag: tag, mcid: -1, start: len(e.out.Spans)}
		if op == "BDC" {
			props := a[1]
			if name, ok := props.(pdfraw.Name); ok {
				pd, err := resolvedDict(e.doc, res["Properties"])
				if err != nil {
					return err
				}
				props = pd[string(name)]
			}
			pd, err := resolvedDict(e.doc, props)
			if err != nil {
				return err
			}
			if n, ok := pd["MCID"].(float64); ok {
				m.mcid = int(n)
			}
			if raw, ok := pd["ActualText"].([]byte); ok {
				text := decodePDFString(raw)
				m.actual = &text
			}
		}
		if len(e.marks) >= 256 {
			return errors.New("marked-content nesting limit exceeded")
		}
		e.marks = append(e.marks, m)
	case "EMC":
		if len(e.marks) == 0 {
			e.warn("unbalanced EMC operator ignored")
			return nil
		}
		m := e.marks[len(e.marks)-1]
		e.marks = e.marks[:len(e.marks)-1]
		if m.actual != nil {
			e.applyActualText(m)
		}
	}
	return nil
}

func (e *extractor) pagePoint(x, y float64) (float64, float64) {
	b := e.page.CropBox
	var dx, dy float64
	switch ((e.page.Rotate % 360) + 360) % 360 {
	case 90:
		dx, dy = y-b[1], x-b[0]
	case 180:
		dx, dy = b[2]-x, y-b[1]
	case 270:
		dx, dy = b[3]-y, b[2]-x
	default:
		dx, dy = x-b[0], b[3]-y
	}
	return dx * e.unit, dy * e.unit
}

func (e *extractor) show(data []byte) error {
	s := &e.state
	if !s.inText {
		e.warn("text-showing operator outside BT/ET ignored")
		return nil
	}
	if s.font == nil {
		return errors.New("text shown without a selected font")
	}
	if s.font.vertical {
		if len(data) > 0 {
			e.out.Partial = true
			e.out.UnmappedText = true
			e.hasPaint = true
			e.warn("vertical font layout cannot recover this text")
		}
		return nil
	}
	f := s.font
	glyphs := f.decodeInto(data, e.warn, e.glyphScratch)
	// Decode the entire text operand before reporting geometric warnings,
	// as required by the page diagnostic order.
	if cap(glyphs) <= 65536 {
		e.glyphScratch = glyphs[:0]
	} else {
		e.glyphScratch = nil
	}
	for _, g := range glyphs {
		if s.renderMode != 3 {
			e.hasPaint = true
		}
		if e.seq >= _maxPageGlyphs {
			return errors.New("page glyph limit exceeded")
		}
		m := s.ctm.mul(s.tm)
		width := g.width * s.fontSize * s.hScale / 1000
		lo := f.descent*s.fontSize/1000 + s.rise
		hi := f.ascent*s.fontSize/1000 + s.rise
		xmin, ymin, xmax, ymax := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
		for _, pt := range [][2]float64{{0, lo}, {width, lo}, {0, hi}, {width, hi}} {
			x, y := m.point(pt[0], pt[1])
			x, y = e.pagePoint(x, y)
			xmin = math.Min(xmin, x)
			ymin = math.Min(ymin, y)
			xmax = math.Max(xmax, x)
			ymax = math.Max(ymax, y)
		}
		bx, by := m.point(0, s.rise)
		bx, by = e.pagePoint(bx, by)
		ex, ey := m.point(1, s.rise)
		ex, ey = e.pagePoint(ex, ey)
		angle := math.Atan2(ey-by, ex-bx) * 180 / math.Pi
		if math.Abs(angle) > .5 {
			e.warn("non-horizontal text present; layout groups it by writing direction")
		}
		size := math.Abs(s.fontSize) * math.Hypot(m[2], m[3]) * e.unit
		if math.IsNaN(xmin) || math.IsInf(xmin, 0) || math.IsNaN(ymin) || math.IsInf(ymin, 0) ||
			math.IsInf(size, 0) {
			return errors.New("invalid transformed text coordinates")
		}
		mcid := -1
		tag := ""
		for i := len(e.marks) - 1; i >= 0; i-- {
			if tag == "" {
				tag = e.marks[i].tag
			}
			if e.marks[i].tag == "Artifact" {
				tag = "Artifact"
			}
			if mcid < 0 && e.marks[i].mcid >= 0 {
				mcid = e.marks[i].mcid
			}
		}
		e.seq++
		sp := document.Span{
			Text:     g.text,
			Box:      document.Box{X: xmin, Y: ymin, Width: xmax - xmin, Height: ymax - ymin},
			Font:     f.name,
			FontSize: size,
			Bold:     f.bold,
			Italic:   f.italic,
			Order:    e.seq,
			MCID:     mcid,
			Tag:      tag,
			Baseline: by,
			Angle:    angle,
			Unmapped: g.unmapped,
		}
		// CropBox is the displayed page region. Keep partial intersections,
		// including invisible searchable text (render mode 3), but omit glyphs
		// whose transformed boxes are entirely outside it. Advance the text
		// matrix regardless, so cropping never shifts subsequent characters.
		if xmax <= 0 || ymax <= 0 || xmin >= e.out.Width || ymin >= e.out.Height {
			e.warn(
				"glyphs entirely outside the displayed CropBox were omitted; partially visible glyphs are retained",
			)
		} else if e.glyphOutsideClip(xmin, ymin, xmax, ymax) {
			e.warn("glyphs outside the active PDF clipping path were omitted")
		} else {
			sp.ID = spanID(e.page.Number, e.seq)
			e.out.Spans = append(e.out.Spans, sp)
			if g.unmapped {
				e.unmappedCount++
			}
		}
		advance := g.width*s.fontSize/1000 + s.charSpace
		if g.wordSpace {
			advance += s.wordSpace
		}
		advance *= s.hScale
		s.tm = s.tm.mul(translate(advance, 0))
	}
	return nil
}

func (e *extractor) applyActualText(m mark) {
	if m.start >= len(e.out.Spans) {
		if *m.actual != "" {
			e.warn("ActualText without positioned glyphs could not be placed")
		}
		return
	}
	sp := e.out.Spans[m.start]
	x0, y0 := sp.Box.X, sp.Box.Y
	x1, y1 := x0+sp.Box.Width, y0+sp.Box.Height
	if sp.Unmapped {
		e.unmappedCount--
	}
	for _, p := range e.out.Spans[m.start+1:] {
		if p.Unmapped {
			e.unmappedCount--
		}
		x0 = math.Min(x0, p.Box.X)
		y0 = math.Min(y0, p.Box.Y)
		x1 = math.Max(x1, p.Box.X+p.Box.Width)
		y1 = math.Max(y1, p.Box.Y+p.Box.Height)
	}
	sp.Text = *m.actual
	sp.Unmapped = false
	sp.Box = document.Box{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
	sp.Tag = m.tag
	sp.MCID = m.mcid
	clear(e.out.Spans[m.start:]) // ActualText can remove many otherwise unreachable strings.
	e.out.Spans = e.out.Spans[:m.start]
	if sp.Text != "" {
		e.out.Spans = append(e.out.Spans, sp)
	}
}

func spanID(pageNumber, sequence int) string {
	// Each integer takes at most 20 bytes plus the prefix and separator.
	var buf [43]byte
	id := strconv.AppendInt(append(buf[:0], 'p'), int64(pageNumber), 10)
	id = strconv.AppendInt(append(id, '-', 's'), int64(sequence), 10)
	return string(id)
}

func (m matrix) point(x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}
func (m matrix) mul(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[2]*n[1],
		m[1]*n[0] + m[3]*n[1],
		m[0]*n[2] + m[2]*n[3],
		m[1]*n[2] + m[3]*n[3],
		m[0]*n[4] + m[2]*n[5] + m[4],
		m[1]*n[4] + m[3]*n[5] + m[5],
	}
}
func translate(x, y float64) matrix { return matrix{1, 0, 0, 1, x, y} }

func numbers(args []pdfraw.Value, n int) ([]float64, error) {
	if len(args) != n {
		return nil, fmt.Errorf("expected %d operands, got %d", n, len(args))
	}
	v := make([]float64, n)
	for i, a := range args {
		x, ok := a.(float64)
		if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, errors.New("expected finite numeric operands")
		}
		v[i] = x
	}
	return v, nil
}
