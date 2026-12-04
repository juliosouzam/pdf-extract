// Package pdflayout reconstructs a conservative document structure from
// positioned text. Its classifications are geometric/typographic heuristics,
// not assertions about the PDF author's original semantic structure.
package pdflayout

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

type Options struct {
	Columns     string // auto, 1, 2
	KeepRunning bool
	Tables      bool
}

// LayoutStats contains the document-wide measurements needed to lay out one
// page. It intentionally retains only font-size weights and compact running
// header/footer observations, never the page spans or blocks themselves.
type LayoutStats struct {
	Body          float64
	HeadingSizes  []float64
	RepeatedLines map[string]bool
}

// Stats accumulates layout measurements while pages are processed one at a
// time. Call Finalize after the last page, then pass its result to BuildPage.
type Stats struct {
	weights map[int]int
	sizes   map[int]float64
}

func NewStats() *Stats {
	return &Stats{weights: make(map[int]int), sizes: make(map[int]float64)}
}

// Add summarizes the font sizes used by one page.
func (s *Stats) Add(page *document.Page) {
	for _, span := range page.Spans {
		if !(math.Abs(span.Angle) <= .5) || !(span.FontSize >= 0) || strings.TrimSpace(span.Text) == "" {
			continue
		}
		key := int(math.Round(span.FontSize * 2))
		if previous, ok := s.sizes[key]; !ok || span.FontSize > previous {
			s.sizes[key] = span.FontSize
		}
		if span.FontSize > 0 && span.FontSize < 200 {
			s.weights[key] += utf8.RuneCountInString(span.Text)
		}
	}
}

// Finalize computes the body and heading measurements for page layout.
func (s *Stats) Finalize() LayoutStats {
	body := dominantFontSize(s.weights)
	headings := make([]float64, 0, len(s.sizes))
	for key, size := range s.sizes {
		if size >= body*1.15 {
			headings = append(headings, float64(key)/2)
		}
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(headings)))
	return LayoutStats{Body: body, HeadingSizes: headings}
}

// RunningStats counts each candidate header/footer key once per page.
type RunningStats struct {
	body   float64
	pages  int
	counts map[string]int
}

func NewRunningStats(body float64) *RunningStats {
	return &RunningStats{body: body, counts: make(map[string]int)}
}

func (s *RunningStats) Add(page *document.Page, opts Options) {
	s.pages++
	rows, _ := opts.orientedRows(page.Spans, nil)
	countRunningLines(s.counts, *page, rows, s.body)
}

func (s *RunningStats) Finalize() map[string]bool {
	return repeatedRunningLines(s.counts, s.pages)
}

// BuildPage applies the prepared document layout measurements to one page.
func BuildPage(page *document.Page, opts Options, stats LayoutStats) {
	rows, rotated := opts.orientedRows(page.Spans, nil)
	opts.buildPage(page, rows, rotated, stats.Body, stats.HeadingSizes, stats.RepeatedLines)
}

type line struct {
	spans    []spanRef
	text     string
	inlines  []document.Inline
	box      document.Box
	baseline float64
	size     float64
	bold     bool
	tag      string
	zone     int
	table    *document.Block
}

// spanRef keeps the source span immutable while allowing layout to project a
// rotated box and derive a baseline without copying the complete span value.
type spanRef struct {
	span     *document.Span
	box      document.Box
	baseline float64
}

type row struct {
	lines    []*line
	baseline float64
}

var _listRE = regexp.MustCompile(`^([0-9]{1,4}[.)]|[A-Za-z][.)]|[•◦▪‣●○–—*+\-])\s+`)
var _digitsRE = regexp.MustCompile(`[0-9]+`)
var _fieldRE = regexp.MustCompile(`^[\p{L}][\p{L} .()ºª-]{0,30}:\s+\S`)
var _numericCellRE = regexp.MustCompile(`^[\p{Sc}A-Z$() +\-]*[0-9][0-9.,:/ %()\-]*$`)

// Build mutates only Page.Blocks and warning arrays. Original spans are retained
// even when repeated headers/footers are omitted from the Markdown output.
func Build(doc *document.Document, opts Options) error {
	if opts.Columns == "" {
		opts.Columns = "auto"
	}
	if opts.Columns != "auto" && opts.Columns != "1" && opts.Columns != "2" {
		return errors.New("columns must be auto, 1 or 2")
	}
	body := bodySize(doc)
	headingSizes := collectHeadingSizes(doc, body)
	if opts.KeepRunning {
		// Rows borrow these references only until buildPage returns. Bound
		// the retained work area so one dense page cannot size the rest.
		const maxScratchRefs = 32 << 10
		var scratch []spanRef
		for p := range doc.Pages {
			spans := doc.Pages[p].Spans
			if n := len(spans); n > cap(scratch) && n <= maxScratchRefs {
				scratch = make([]spanRef, 0, min(maxScratchRefs, max(n, 2*cap(scratch))))
			}
			rows, rotated := opts.orientedRows(spans, scratch)
			opts.buildPage(&doc.Pages[p], rows, rotated, body, headingSizes, nil)
		}
		return nil
	}
	all := make([][]row, len(doc.Pages))
	rotated := make([][]document.Block, len(doc.Pages))
	for i := range doc.Pages {
		all[i], rotated[i] = opts.orientedRows(doc.Pages[i].Spans, nil)
	}
	repeated := findRunning(doc, all, body)
	for p := range doc.Pages {
		opts.buildPage(&doc.Pages[p], all[p], rotated[p], body, headingSizes, repeated)
	}
	return nil
}

func (opts Options) buildPage(
	page *document.Page,
	allRows []row,
	rotated []document.Block,
	body float64,
	headingSizes []float64,
	repeated map[string]bool,
) {
	rows := allRows
	removed := 0
	if len(repeated) > 0 {
		rowWrite := 0
		for _, r := range allRows {
			lineWrite := 0
			for _, l := range r.lines {
				if repeated[runningKey(*page, l, body)] {
					removed++
					continue
				}
				r.lines[lineWrite] = l
				lineWrite++
			}
			r.lines = r.lines[:lineWrite]
			if lineWrite > 0 {
				allRows[rowWrite] = r
				rowWrite++
			}
		}
		rows = allRows[:rowWrite]
	}
	if removed > 0 {
		page.Warnings = append(
			page.Warnings,
			fmt.Sprintf(
				"layout: omitted %d repeated header/footer lines; original text remains in spans "+
					"(use -keep-running to retain)",
				removed,
			),
		)
	}
	var lines []*line
	for i := 0; i < len(rows); {
		if opts.Tables {
			if table, n := opts.detectTable(rows[i:]); n > 0 {
				lines = append(lines, table)
				i += n
				continue
			}
		}
		lines = append(lines, rows[i].lines...)
		i++
	}
	cut := 0.0
	switch opts.Columns {
	case "2":
		cut = page.Width / 2
	case "auto":
		cut = findGutter(lines, page.Width, body)
	}
	if cut > 0 {
		page.Warnings = append(
			page.Warnings,
			"layout: inferred two columns; reading order is left column then right column within each vertical region",
		)
	}
	lines = readingOrder(lines, cut)
	page.Blocks = append(opts.classify(lines, body, headingSizes), rotated...)
	if page.Blocks == nil {
		page.Blocks = []document.Block{}
	}
}

func maxX(b document.Box) float64 { return b.X + b.Width }
func maxY(b document.Box) float64 { return b.Y + b.Height }
func union(a, b document.Box) document.Box {
	x, y := math.Min(a.X, b.X), math.Min(a.Y, b.Y)
	return document.Box{
		X:      x,
		Y:      y,
		Width:  math.Max(maxX(a), maxX(b)) - x,
		Height: math.Max(maxY(a), maxY(b)) - y,
	}
}

func bodySize(doc *document.Document) float64 {
	weights := make(map[int]int)
	for _, p := range doc.Pages {
		for _, s := range p.Spans {
			if math.Abs(s.Angle) <= .5 && s.FontSize > 0 && s.FontSize < 200 &&
				strings.TrimSpace(s.Text) != "" {
				weights[int(math.Round(s.FontSize*2))] += utf8.RuneCountInString(s.Text)
			}
		}
	}
	return dominantFontSize(weights)
}

func dominantFontSize(weights map[int]int) float64 {
	best, n := 24, 0
	for k, v := range weights {
		if v > n || (v == n && k < best) {
			best, n = k, v
		}
	}
	return float64(best) / 2
}

func collectHeadingSizes(doc *document.Document, body float64) []float64 {
	seen := make(map[int]bool)
	for _, p := range doc.Pages {
		for _, s := range p.Spans {
			if math.Abs(s.Angle) <= .5 && s.FontSize >= body*1.15 &&
				strings.TrimSpace(s.Text) != "" {
				seen[int(math.Round(s.FontSize*2))] = true
			}
		}
	}
	out := make([]float64, 0, len(seen))
	for k := range seen {
		out = append(out, float64(k)/2)
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(out)))
	return out
}

// Reconstruct each writing direction independently. Project glyph boxes onto
// the writing direction before reusing the horizontal line builder.
func (opts Options) orientedRows(spans []document.Span, scratch []spanRef) ([]row, []document.Block) {
	horizontal := scratch[:0]
	if cap(horizontal) < len(spans) {
		horizontal = make([]spanRef, 0, len(spans))
	}
	groups := make(map[int][]spanRef)
	for i := range spans {
		span := &spans[i]
		ref := spanRef{span: span, box: span.Box, baseline: span.Baseline}
		if !finite(span.Angle) || math.Abs(span.Angle) <= .5 {
			horizontal = append(horizontal, ref)
			continue
		}
		angle := int(math.Round(span.Angle))
		if angle == -180 {
			angle = 180
		}
		if angle == 0 {
			horizontal = append(horizontal, ref)
			continue
		}
		sin, cos := math.Sincos(float64(angle) * math.Pi / 180)
		box := span.Box
		x := box.X + box.Width/2
		y := box.Y + box.Height/2
		u, v := cos*x+sin*y, -sin*x+cos*y
		// For axis-aligned text this is the exact projected glyph box.
		w := math.Abs(cos)*box.Width + math.Abs(sin)*box.Height
		h := math.Abs(sin)*box.Width + math.Abs(cos)*box.Height
		ref.box = document.Box{X: u - w/2, Y: v - h/2, Width: w, Height: h}
		ref.baseline = v
		groups[angle] = append(groups[angle], ref)
	}
	angles := make([]int, 0, len(groups))
	for angle := range groups {
		angles = append(angles, angle)
	}
	sort.Ints(angles)
	var blocks []document.Block
	for _, angle := range angles {
		for _, row := range makeRows(groups[angle]) {
			for _, line := range row.lines {
				ids := spanIDs(line)
				box := line.spans[0].span.Box
				for _, ref := range line.spans[1:] {
					box = union(box, ref.span.Box)
				}
				blocks = append(
					blocks,
					document.Block{
						Type:    "rotated-text",
						Text:    line.text,
						Inlines: line.inlines,
						Box:     box,
						SpanIDs: ids,
						Method:  "writing-direction",
					},
				)
			}
		}
	}
	return makeRows(horizontal), blocks
}

func makeRows(spans []spanRef) []row {
	write := 0
	for _, ref := range spans {
		s := ref.span
		if s.Text == "" || !finite(ref.box.X) || !finite(ref.box.Y) {
			continue
		}
		if ref.baseline == 0 {
			ref.baseline = ref.box.Y + ref.box.Height*.8
		}
		spans[write] = ref
		write++
	}
	spans = spans[:write]
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].baseline != spans[j].baseline {
			return spans[i].baseline < spans[j].baseline
		}
		if spans[i].box.X != spans[j].box.X {
			return spans[i].box.X < spans[j].box.X
		}
		return spans[i].span.Order < spans[j].span.Order
	})
	rows := make([]row, 0, min(len(spans), 64))
	groupStart := 0
	write = 0
	for groupStart < len(spans) {
		groupEnd := groupStart + 1
		groupBaseline := spans[groupStart].baseline
		for groupEnd < len(spans) {
			if math.Abs(spans[groupEnd].baseline-groupBaseline) > math.Max(1.1, spans[groupEnd].span.FontSize*.22) {
				break
			}
			groupEnd++
		}
		group := spans[groupStart:groupEnd]
		sort.SliceStable(group, func(i, j int) bool {
			if group[i].box.X == group[j].box.X {
				return group[i].span.Order < group[j].span.Order
			}
			return group[i].box.X < group[j].box.X
		})
		rowValue := row{baseline: groupBaseline}
		chunkStart := -1
		lastEnd := math.Inf(-1)
		for i := range group {
			s := group[i]
			if chunkStart >= 0 {
				prev := spans[write-1]
				// Duplicate text paint operations are frequently used for faux bold.
				if s.span.Text == prev.span.Text && math.Abs(s.box.X-prev.box.X) < .15 &&
					math.Abs(s.baseline-prev.baseline) < .15 {
					continue
				}
				if s.box.X-lastEnd > math.Max(18, math.Max(prev.span.FontSize, s.span.FontSize)*2.2) {
					line := composeLine(spans[chunkStart:write])
					line.baseline = groupBaseline
					if strings.TrimSpace(line.text) != "" {
						rowValue.lines = append(rowValue.lines, line)
					}
					chunkStart = -1
				}
			}
			if chunkStart < 0 {
				chunkStart = write
			}
			spans[write] = s
			write++
			lastEnd = math.Max(lastEnd, maxX(s.box))
		}
		if chunkStart >= 0 {
			line := composeLine(spans[chunkStart:write])
			line.baseline = groupBaseline
			if strings.TrimSpace(line.text) != "" {
				rowValue.lines = append(rowValue.lines, line)
			}
		}
		if len(rowValue.lines) > 0 {
			rows = append(rows, rowValue)
		}
		groupStart = groupEnd
	}
	return rows
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func appendInline(out []document.Inline, s document.Inline) []document.Inline {
	if s.Text == "" {
		return out
	}
	if len(out) > 0 {
		last := &out[len(out)-1]
		if last.Bold == s.Bold && last.Italic == s.Italic && last.URL == s.URL {
			last.Text += s.Text
			return out
		}
	}
	return append(out, s)
}

func composeLine(spans []spanRef) *line {
	l := &line{spans: spans, box: spans[0].box, baseline: spans[0].baseline}
	boldCount, total := 0, 0
	lastEnd := spans[0].box.X
	lastSpace := true

	var run strings.Builder
	var style document.Inline
	run.Grow(len(spans))
	flushRun := func() {
		if run.Len() != 0 {
			style.Text = run.String()
			l.inlines = append(l.inlines, style)
			run.Reset()
		}
	}
	writeText := func(text string, bold, italic bool) {
		if text == "" {
			return
		}
		if style.Bold != bold || style.Italic != italic {
			flushRun()
			style.Bold, style.Italic = bold, italic
		}
		run.WriteString(text)
	}
	for _, ref := range spans {
		s := ref.span
		text := strings.ReplaceAll(s.Text, "\u00a0", " ")
		// A missing explicit space can be encoded by positioning or TJ numbers.
		if run.Len() > 0 && !lastSpace && !startsSpace(text) &&
			ref.box.X-lastEnd > math.Max(.9, s.FontSize*.18) {
			writeText(" ", false, false)
		}
		writeText(text, s.Bold, s.Italic)
		lastSpace = endsSpace(text)
		lastEnd = math.Max(lastEnd, maxX(ref.box))
		l.box = union(l.box, ref.box)
		n := utf8.RuneCountInString(strings.TrimSpace(text))
		total += n
		if s.Bold {
			boldCount += n
		}
		if n > 0 {
			l.size = math.Max(l.size, s.FontSize)
		}
		if s.Tag != "" {
			l.tag = s.Tag
		}
	}
	flushRun()
	l.inlines = trimInlines(l.inlines)
	l.text = inlineText(l.inlines)
	l.bold = total > 0 && float64(boldCount)/float64(total) > .8
	return l
}

func startsSpace(s string) bool { r, _ := utf8.DecodeRuneInString(s); return unicode.IsSpace(r) }

func endsSpace(
	s string,
) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsSpace(r)
}
func trimInlines(in []document.Inline) []document.Inline {
	for len(in) > 0 {
		in[0].Text = strings.TrimLeftFunc(in[0].Text, unicode.IsSpace)
		if in[0].Text != "" {
			break
		}
		in = in[1:]
	}
	for len(in) > 0 {
		j := len(in) - 1
		in[j].Text = strings.TrimRightFunc(in[j].Text, unicode.IsSpace)
		if in[j].Text != "" {
			break
		}
		in = in[:j]
	}
	return in
}
func inlineText(in []document.Inline) string {
	switch len(in) {
	case 0:
		return ""
	case 1:
		return in[0].Text
	}
	n := 0
	for _, s := range in {
		n += len(s.Text)
	}
	var b strings.Builder
	b.Grow(n)
	for _, s := range in {
		b.WriteString(s.Text)
	}
	return b.String()
}
func spanIDs(l *line) []string {
	return appendSpanIDs(nil, l)
}

// Append directly to the owning block. A paragraph may span many lines.
func appendSpanIDs(out []string, l *line) []string {
	out = slices.Grow(out, len(l.spans))
	for _, s := range l.spans {
		out = append(out, s.span.ID)
	}
	return out
}

func runningKey(p document.Page, l *line, body float64) string {
	if l.size > body*1.02 || utf8.RuneCountInString(l.text) > 120 {
		return ""
	}
	var region string
	switch {
	case maxY(l.box) <= p.Height*.085:
		region = "header"
	case l.box.Y >= p.Height*.9:
		region = "footer"
	default:
		return ""
	}
	s := strings.Join(strings.Fields(strings.ToLower(l.text)), " ")
	s = _digitsRE.ReplaceAllString(s, "#")
	return region + ":" + s
}
func findRunning(doc *document.Document, all [][]row, body float64) map[string]bool {
	counts := make(map[string]int)
	for i, rows := range all {
		countRunningLines(counts, doc.Pages[i], rows, body)
	}
	return repeatedRunningLines(counts, len(doc.Pages))
}

func countRunningLines(counts map[string]int, page document.Page, rows []row, body float64) {
	seen := make(map[string]bool)
	for _, r := range rows {
		for _, l := range r.lines {
			if key := runningKey(page, l, body); key != "" && !seen[key] {
				seen[key] = true
				counts[key]++
			}
		}
	}
}

func repeatedRunningLines(counts map[string]int, pages int) map[string]bool {
	out := make(map[string]bool)
	threshold := max(2, int(math.Ceil(float64(pages)*.6)))
	for key, count := range counts {
		if count >= threshold {
			out[key] = true
		}
	}
	return out
}

// Table inference is deliberately conservative: a bold header, 2-8 aligned
// columns, and at least two data rows. Merged/nested cells are not inferred.
func (opts Options) detectTable(rows []row) (*line, int) {
	if len(rows) < 3 {
		return nil, 0
	}
	ncols := len(rows[0].lines)
	if ncols < 2 || ncols > 8 {
		return nil, 0
	}
	for _, l := range rows[0].lines {
		if !l.bold || len(l.text) > 70 {
			return nil, 0
		}
	}
	count := 1
	for count < len(rows) {
		r := rows[count]
		if len(r.lines) != ncols {
			break
		}
		if r.baseline-rows[count-1].baseline > rows[0].lines[0].size*2.8 {
			break
		}
		ok := true
		for c, l := range r.lines {
			if math.Abs(l.box.X-rows[0].lines[c].box.X) > math.Max(7, l.size*.6) ||
				len(l.text) > 100 {
				ok = false
				break
			}
		}
		if !ok {
			break
		}
		count++
	}
	if count < 3 {
		return nil, 0
	}
	// Two aligned paragraphs with bold column titles are NOT sufficient table
	// evidence. For two columns, require compact cells and numeric/value data.
	if ncols == 2 {
		for _, r := range rows[1:count] {
			hasValue := false
			for _, l := range r.lines {
				if len([]rune(l.text)) > 55 || len(strings.Fields(l.text)) > 7 {
					return nil, 0
				}
				if _numericCellRE.MatchString(strings.TrimSpace(l.text)) {
					hasValue = true
				}
			}
			if !hasValue {
				return nil, 0
			}
		}
	}
	b := document.Block{
		Type:   "table",
		Method: "aligned-columns-with-bold-header",
		Box:    rows[0].lines[0].box,
	}
	for _, r := range rows[:count] {
		var cells []document.Cell
		for _, l := range r.lines {
			cells = append(
				cells,
				document.Cell{Text: l.text, Inlines: l.inlines, Box: l.box, SpanIDs: spanIDs(l)},
			)
			b.Box = union(b.Box, l.box)
			b.SpanIDs = appendSpanIDs(b.SpanIDs, l)
		}
		b.Rows = append(b.Rows, cells)
	}
	return &line{
		box:      b.Box,
		baseline: rows[0].baseline,
		size:     rows[0].lines[0].size,
		table:    &b,
	}, count
}

func findGutter(lines []*line, width, body float64) float64 {
	if len(lines) < 6 {
		return 0
	}
	var candidates []float64
	for i, a := range lines {
		if a.table != nil || a.size > body*1.12 {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			b := lines[j]
			if b.baseline-a.baseline > body*.5 {
				break
			}
			if b.table != nil || b.size > body*1.12 {
				continue
			}
			gap := b.box.X - maxX(a.box)
			if gap > math.Max(20, body*2) {
				cut := (maxX(a.box) + b.box.X) / 2
				if cut > width*.25 && cut < width*.75 {
					candidates = append(candidates, cut)
				}
			}
		}
	}
	best, score := 0.0, 0
	for _, cut := range candidates {
		left, right, cross := 0, 0, 0
		leftEnd, rightStart := 0.0, width
		for _, l := range lines {
			if l.table != nil || l.size > body*1.12 || l.box.Width < width*.12 {
				continue
			}
			switch {
			case maxX(l.box) <= cut:
				left++
				leftEnd = math.Max(leftEnd, maxX(l.box))
			case l.box.X >= cut:
				right++
				rightStart = math.Min(rightStart, l.box.X)
			default:
				cross++
			}
		}
		if left >= 3 && right >= 3 && cross <= max(1, (left+right)/10) &&
			rightStart-leftEnd >= math.Max(15, body*1.4) {
			s := min(left, right)*4 - cross*5
			if s > score {
				score = s
				best = (leftEnd + rightStart) / 2
			}
		}
	}
	return best
}

func readingOrder(lines []*line, cut float64) []*line {
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].baseline != lines[j].baseline {
			return lines[i].baseline < lines[j].baseline
		}
		return lines[i].box.X < lines[j].box.X
	})
	if cut <= 0 {
		return lines
	}
	var out, left, right []*line
	zone := 0
	flush := func() {
		for _, l := range left {
			l.zone = zone
		}
		out = append(out, left...)
		zone++
		for _, l := range right {
			l.zone = zone
		}
		out = append(out, right...)
		zone++
		left, right = nil, nil
	}
	for _, l := range lines {
		switch {
		case l.box.X < cut && maxX(l.box) > cut:
			flush()
			l.zone = zone
			zone++
			out = append(out, l)
		case l.box.X >= cut:
			right = append(right, l)
		default:
			left = append(left, l)
		}
	}
	flush()
	return out
}

func headingLevel(l *line, body float64, sizes []float64) int {
	if len(l.text) > 200 {
		return 0
	}
	if len(l.tag) == 2 && l.tag[0] == 'H' && l.tag[1] >= '1' && l.tag[1] <= '6' {
		return int(l.tag[1] - '0')
	}
	if !strings.ContainsFunc(l.text, unicode.IsLetter) || _numericCellRE.MatchString(l.text) ||
		_fieldRE.MatchString(l.text) {
		return 0
	}
	if l.size >= body*1.15 {
		level := 1
		for _, s := range sizes {
			if s > l.size+.4 {
				level++
			}
		}
		return min(level, 6)
	}
	// Same-size bold lines without sentence-ending punctuation can be headings.
	if l.bold && strings.ToUpper(l.text) == l.text && len(l.text) < 90 &&
		_listRE.FindStringIndex(l.text) == nil &&
		!strings.HasSuffix(l.text, ".") &&
		!strings.HasSuffix(l.text, ":") {
		return min(len(sizes)+1, 6)
	}
	return 0
}

func (opts Options) classify(lines []*line, body float64, sizes []float64) []document.Block {
	var blocks []document.Block
	var pending *document.Block
	var prev *line
	flush := func() {
		if pending != nil {
			pending.Text = inlineText(pending.Inlines)
			blocks = append(blocks, *pending)
			pending = nil
		}
	}
	listBase := 0.0
	for _, l := range lines {
		if l.table != nil {
			flush()
			blocks = append(blocks, *l.table)
			prev = l
			continue
		}
		if h := headingLevel(l, body, sizes); h > 0 {
			flush()
			blocks = append(
				blocks,
				document.Block{
					Type:    "heading",
					Level:   h,
					Text:    l.text,
					Inlines: l.inlines,
					Box:     l.box,
					SpanIDs: spanIDs(l),
					Method:  "font-size-weight",
				},
			)
			prev = l
			continue
		}
		if loc := _listRE.FindStringSubmatchIndex(l.text); loc != nil {
			flush()
			marker := l.text[loc[2]:loc[3]]
			in := dropPrefix(l.inlines, loc[1])
			join := len(blocks) > 0 && blocks[len(blocks)-1].Type == "list" && prev != nil &&
				prev.zone == l.zone &&
				l.baseline-prev.baseline < math.Max(body*2.5, l.size*2.5)
			if !join {
				listBase = l.box.X
				blocks = append(
					blocks,
					document.Block{Type: "list", Box: l.box, Method: "marker-and-indentation"},
				)
			}
			last := &blocks[len(blocks)-1]
			depth := max(0, int(math.Round((l.box.X-listBase)/math.Max(12, body*1.6))))
			last.Items = append(
				last.Items,
				document.ListItem{
					Text:    inlineText(in),
					Inlines: in,
					Marker:  marker,
					Depth:   depth,
					Box:     l.box,
					SpanIDs: spanIDs(l),
				},
			)
			last.Box = union(last.Box, l.box)
			last.SpanIDs = appendSpanIDs(last.SpanIDs, l)
			prev = l
			continue
		}
		// An indented continuation directly after a list item belongs to that item.
		if pending == nil && prev != nil && len(blocks) > 0 &&
			blocks[len(blocks)-1].Type == "list" &&
			prev.zone == l.zone &&
			l.baseline-prev.baseline < l.size*1.65 {
			last := &blocks[len(blocks)-1]
			item := &last.Items[len(last.Items)-1]
			if l.box.X >= item.Box.X+body*.6 {
				item.Inlines = appendInline(item.Inlines, document.Inline{Text: " "})
				for _, s := range l.inlines {
					item.Inlines = appendInline(item.Inlines, s)
				}
				item.Text = inlineText(item.Inlines)
				item.Box = union(item.Box, l.box)
				item.SpanIDs = appendSpanIDs(item.SpanIDs, l)
				last.Box = union(last.Box, l.box)
				last.SpanIDs = appendSpanIDs(last.SpanIDs, l)
				prev = l
				continue
			}
		}
		// A first-line indent can be followed by a line aligned farther left.
		indent := prev != nil && math.Abs(l.box.X-prev.box.X) > body*1.5
		if indent && pending != nil && l.box.X < prev.box.X &&
			!strings.ContainsRune(".!?:", rune(prev.text[len(prev.text)-1])) {
			indent = false
		}
		newPara := pending == nil || prev == nil || prev.zone != l.zone ||
			l.baseline-prev.baseline > math.Max(l.size, prev.size)*1.9 ||
			l.baseline-prev.baseline < l.size*.4 ||
			indent ||
			_fieldRE.MatchString(l.text) ||
			math.Abs(l.size-prev.size) > body*.15
		if newPara {
			flush()
			pending = &document.Block{
				Type:   "paragraph",
				Box:    l.box,
				Method: "baseline-gap-and-alignment",
			}
		} else {
			pending.Inlines = appendInline(pending.Inlines, document.Inline{Text: " "})
		}
		for _, s := range l.inlines {
			pending.Inlines = appendInline(pending.Inlines, s)
		}
		pending.Box = union(pending.Box, l.box)
		pending.SpanIDs = appendSpanIDs(pending.SpanIDs, l)
		prev = l
	}
	flush()
	return blocks
}

func dropPrefix(in []document.Inline, bytes int) []document.Inline {
	out := append([]document.Inline(nil), in...)
	for len(out) > 0 && bytes > 0 {
		if len(out[0].Text) <= bytes {
			bytes -= len(out[0].Text)
			out = out[1:]
		} else {
			out[0].Text = out[0].Text[bytes:]
			bytes = 0
		}
	}
	return trimInlines(out)
}
