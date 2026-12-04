package pdfraw

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
)

type xrefKind uint64

// These values are the entry type numbers defined by the PDF format.
const (
	_xrefFree xrefKind = iota
	_xrefInUse
	_xrefCompressed
)

type xrefEntry struct {
	kind                       xrefKind
	offset, gen, stream, index int
}
type objectStream struct {
	data          []byte
	first         int
	nums, offsets []int
}

// Document owns PDF indexes and lazily resolved object caches.
// A Document must not be used concurrently without external synchronization.
type Document struct {
	trailer       Dict
	data          []byte
	source        *sourceWindow
	opts          Options
	entries       map[int]xrefEntry
	objects       map[Ref]Value
	reading       map[Ref]bool
	decoded       map[*Stream][]byte
	decodedBytes  int64
	decodedSizes  map[int]int64
	objectStreams map[int]*objectStream
	security      *pdfSecurity
}

// Catalog resolves and returns the document catalog dictionary. Callers must
// treat the returned values as read-only and resolve references through the
// document. This exposes structural metadata without exposing page text.
func (d *Document) Catalog() (Dict, error) {
	if d == nil {
		return nil, errors.New("nil PDF document")
	}
	v, err := d.Resolve(d.trailer["Root"])
	if err != nil {
		return nil, err
	}
	catalog := AsDict(v)
	if catalog == nil {
		return nil, errors.New("PDF /Root is not a catalog dictionary")
	}
	return catalog, nil
}

func Open(path string, opts Options) (*Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return OpenFile(f, opts)
}

// OpenBytes parses a PDF held in data. The document takes ownership of data.
// Callers must not modify the slice after this function returns. This entry
// point lets bounded callers hash and parse a file in one read.
func OpenBytes(data []byte, opts Options) (*Document, error) {
	return openBytes(data, opts)
}

// OpenReaderAt indexes a PDF without taking a snapshot of the source. The
// caller owns the source and must keep its contents stable during extraction.
func OpenReaderAt(src io.ReaderAt, size int64, opts Options) (*Document, error) {
	if src == nil {
		return nil, errors.New("nil PDF ReaderAt")
	}
	opts, err := opts.normalized()
	if err != nil {
		return nil, err
	}
	if size < 0 || size > opts.MaxBytes || size > int64(int(^uint(0)>>1)) {
		return nil, fmt.Errorf("%w: PDF source exceeds configured byte limit", ErrLimit)
	}
	if size == 0 {
		return nil, errors.New("empty PDF source")
	}
	header, err := readAt(src, size, 0, min(size, 1024))
	if err != nil {
		return nil, fmt.Errorf("read PDF header: %w", err)
	}
	pdfHeader := bytes.Index(header, []byte("%PDF-"))
	if pdfHeader < 0 {
		return nil, errors.New("not a PDF: missing %PDF- header")
	}
	source := newSourceWindow(src, int(size))
	offset, err := findStartXRef(source)
	if err != nil {
		return nil, err
	}
	if pdfHeader > 0 && !hasXRefAt(parser{source: source, pos: offset}) && offset < int(size)-pdfHeader &&
		hasXRefAt(parser{source: source, pos: offset + pdfHeader}) {
		src = io.NewSectionReader(src, int64(pdfHeader), size-int64(pdfHeader))
		source = newSourceWindow(src, int(size)-pdfHeader)
	}
	d := &Document{
		source:        source,
		opts:          opts,
		trailer:       make(Dict),
		entries:       make(map[int]xrefEntry),
		objects:       make(map[Ref]Value),
		reading:       make(map[Ref]bool),
		decoded:       make(map[*Stream][]byte),
		decodedSizes:  make(map[int]int64),
		objectStreams: make(map[int]*objectStream),
	}
	if err = d.readXRefChain(offset, make(map[int]bool), 0); err != nil {
		return nil, err
	}
	if d.trailer["Encrypt"] != nil {
		if err := d.configureSecurity(opts.Password); err != nil {
			return nil, err
		}
	}
	d.opts.Password = ""
	if d.trailer["Root"] == nil {
		return nil, errors.New("PDF trailer has no /Root catalog")
	}
	d.ResetPageCache()
	return d, nil
}

func newSourceWindow(src io.ReaderAt, size int) *sourceWindow {
	return &sourceWindow{reader: src, size: size, data: make([]byte, 0, _sourceWindowSize)}
}

func findStartXRef(src *sourceWindow) (int, error) {
	marker := []byte("startxref")
	const blockSize = 64 << 10
	block := make([]byte, min(src.size, blockSize))
	for end := src.size; end > 0; {
		start := max(0, end-len(block))
		data := block[:end-start]
		n, err := src.reader.ReadAt(data, int64(start))
		if n != len(data) || (err != nil && err != io.EOF) {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return 0, fmt.Errorf("read PDF trailer: %w", err)
		}
		if i := bytes.LastIndex(data, marker); i >= 0 {
			p := parser{source: src, pos: start + i + len(marker)}
			v, err := p.value(0)
			if err != nil {
				return 0, fmt.Errorf("startxref: %w", err)
			}
			offset, err := integer(v)
			if err != nil || offset < 0 || offset >= src.size {
				return 0, errors.New("invalid startxref offset")
			}
			return offset, nil
		}
		if start == 0 {
			break
		}
		end = start + len(marker) - 1
	}
	return 0, errors.New("PDF has no startxref; repair the file before extracting")
}

func (d *Document) fileSize() int {
	if d.source != nil {
		return d.source.size
	}
	return len(d.data)
}

func readAt(src io.ReaderAt, size, offset, length int64) ([]byte, error) {
	if offset < 0 || length < 0 || offset > size || length > size-offset || length > int64(int(^uint(0)>>1)) {
		return nil, fmt.Errorf("read range outside PDF source")
	}
	data := make([]byte, int(length))
	if _, err := io.ReadFull(io.NewSectionReader(src, offset, length), data); err != nil {
		return nil, err
	}
	return data, nil
}

// OpenFile reads a PDF from the start of an already opened file.
func OpenFile(f *os.File, opts Options) (*Document, error) {
	opts, err := opts.normalized()
	if err != nil {
		return nil, err
	}
	if info, e := f.Stat(); e != nil {
		return nil, e
	} else if info.Size() > opts.MaxBytes {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", ErrLimit, opts.MaxBytes)
	}
	data, err := io.ReadAll(io.NewSectionReader(f, 0, opts.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > opts.MaxBytes {
		return nil, fmt.Errorf("%w: file exceeds %d bytes", ErrLimit, opts.MaxBytes)
	}
	return openBytes(data, opts)
}

// Resolve follows an indirect reference (or returns a direct value unchanged).
// Resolve follows indirect references. Returned containers and streams are
// read-only views of the document cache and must be copied before mutation.
func (d *Document) Resolve(v Value) (Value, error) {
	visited := make(map[Ref]bool)
	for depth := 0; depth <= _maxNesting; depth++ {
		r, ok := v.(Ref)
		if !ok {
			return v, nil
		}
		if visited[r] {
			return nil, fmt.Errorf("cyclic PDF reference %d %d R", r.Num, r.Gen)
		}
		visited[r] = true
		var err error
		v, err = d.get(r)
		if err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%w: indirect reference depth", ErrLimit)
}

// openBytes takes ownership of data; callers must not mutate it after the call.
func openBytes(data []byte, opts Options) (*Document, error) {
	var err error
	opts, err = opts.normalized()
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > opts.MaxBytes {
		return nil, fmt.Errorf("%w: encoded file bytes", ErrLimit)
	}
	head := data[:min(len(data), 1024)]
	pdfHeader := bytes.Index(head, []byte("%PDF-"))
	if pdfHeader < 0 {
		return nil, errors.New("not a PDF: missing %PDF- header")
	}
	// Prefer offsets relative to the PDF header only when the exact offset in
	// the original buffer is not a valid xref target. This preserves wrappers
	// whose producer stored absolute offsets while accepting the more common
	// MIME-wrapped form with PDF-relative offsets.
	i := bytes.LastIndex(data, []byte("startxref"))
	if i < 0 {
		return nil, errors.New("PDF has no startxref; repair the file before extracting")
	}
	v, _, err := ParseValue(data, i+len("startxref"))
	if err != nil {
		return nil, fmt.Errorf("startxref: %w", err)
	}
	offset, err := integer(v)
	if err != nil || offset < 0 || offset >= len(data) {
		return nil, errors.New("invalid startxref offset")
	}
	if pdfHeader > 0 && !hasXRefHeader(data, offset) && hasXRefHeader(data[pdfHeader:], offset) {
		data = data[pdfHeader:]
	}
	d := &Document{
		data:          data,
		opts:          opts,
		trailer:       make(Dict),
		entries:       make(map[int]xrefEntry),
		objects:       make(map[Ref]Value),
		reading:       make(map[Ref]bool),
		decoded:       make(map[*Stream][]byte),
		objectStreams: make(map[int]*objectStream),
	}
	if err = d.readXRefChain(offset, make(map[int]bool), 0); err != nil {
		return nil, err
	}
	if d.trailer["Encrypt"] != nil {
		if err := d.configureSecurity(opts.Password); err != nil {
			return nil, err
		}
	}
	d.opts.Password = ""
	if d.trailer["Root"] == nil {
		return nil, errors.New("PDF trailer has no /Root catalog")
	}
	return d, nil
}

// hasXRefHeader probes only the declared offset. Once the origin is chosen,
// the regular parser validates the section and its entire revision chain.
func hasXRefHeader(data []byte, offset int) bool {
	if offset < 0 || offset >= len(data) {
		return false
	}
	return hasXRefAt(parser{data: data, pos: offset})
}

func hasXRefAt(p parser) bool {
	word, err := p.word()
	if err != nil {
		return false
	}
	if word == "xref" {
		return true
	}
	if _, err := parseNonnegative(word); err != nil {
		return false
	}
	generation, err := p.word()
	if err != nil {
		return false
	}
	g, err := parseNonnegative(generation)
	if err != nil || g > 65535 {
		return false
	}
	obj, err := p.word()
	return err == nil && obj == "obj"
}

func (d *Document) readXRefChain(offset int, seen map[int]bool, depth int) error {
	if depth > 100 {
		return fmt.Errorf("%w: too many incremental xref revisions", ErrLimit)
	}
	if seen[offset] {
		return errors.New("cyclic /Prev chain in PDF xref")
	}
	seen[offset] = true
	entries, trailer, err := d.readXRefSection(offset)
	if err != nil {
		return fmt.Errorf("xref at %d: %w", offset, err)
	}
	// Hybrid-reference PDFs place compressed entries in a supplemental stream.
	if raw := trailer["XRefStm"]; raw != nil {
		supp, err := integer(raw)
		if err != nil || supp < 0 || supp >= d.fileSize() {
			return errors.New("invalid /XRefStm offset")
		}
		if supp == offset {
			return errors.New("self-referential /XRefStm")
		}
		more, _, err := d.readXRefStream(supp)
		if err != nil {
			return fmt.Errorf("supplemental xref stream: %w", err)
		}
		for n, e := range more {
			entries[n] = e
		}
	}
	for n, e := range entries {
		// Newest revision wins, including free entries that invalidate old data.
		if _, exists := d.entries[n]; !exists {
			if len(d.entries) >= d.opts.MaxObjects {
				return fmt.Errorf("%w: xref objects", ErrLimit)
			}
			d.entries[n] = e
		}
	}
	for k, v := range trailer {
		if _, ok := d.trailer[k]; !ok {
			d.trailer[k] = v
		}
	}
	if prev := trailer["Prev"]; prev != nil {
		p, err := integer(prev)
		if err != nil || p < 0 || p >= d.fileSize() {
			return errors.New("invalid /Prev xref offset")
		}
		return d.readXRefChain(p, seen, depth+1)
	}
	return nil
}

func (d *Document) readXRefSection(offset int) (map[int]xrefEntry, Dict, error) {
	if offset < 0 || offset >= d.fileSize() {
		return nil, nil, errors.New("xref offset outside file")
	}
	p := parser{data: d.data, source: d.source, pos: offset}
	entries, trailer, err := d.parseXRefSection(&p, offset)
	if p.err != nil {
		return nil, nil, p.err
	}
	return entries, trailer, err
}

func (d *Document) parseXRefSection(p *parser, offset int) (map[int]xrefEntry, Dict, error) {
	w, err := p.word()
	if err != nil {
		return nil, nil, err
	}
	if w != "xref" {
		return d.readXRefStream(offset)
	}
	entries := make(map[int]xrefEntry)
	for {
		w, err = p.word()
		if err != nil {
			return nil, nil, err
		}
		if w == "trailer" {
			v, err := p.value(0)
			if err != nil {
				return nil, nil, err
			}
			t, ok := v.(Dict)
			if !ok {
				return nil, nil, errors.New("xref trailer is not a dictionary")
			}
			return entries, t, nil
		}
		first, err := parseNonnegative(w)
		if err != nil {
			return nil, nil, fmt.Errorf("xref subsection start: %w", err)
		}
		w, err = p.word()
		if err != nil {
			return nil, nil, err
		}
		count, err := parseNonnegative(w)
		if err != nil {
			return nil, nil, fmt.Errorf("xref subsection count: %w", err)
		}
		if count > d.opts.MaxObjects || first > 2147483647-count {
			return nil, nil, fmt.Errorf("%w: xref subsection size", ErrLimit)
		}
		for n := 0; n < count; n++ {
			o, err := p.word()
			if err != nil {
				return nil, nil, err
			}
			off, err := parseNonnegative(o)
			if err != nil {
				return nil, nil, err
			}
			g, err := p.word()
			if err != nil {
				return nil, nil, err
			}
			gen, err := parseNonnegative(g)
			if err != nil || gen > 65535 {
				return nil, nil, errors.New("invalid xref generation")
			}
			flag, err := p.word()
			if err != nil {
				return nil, nil, err
			}
			kind := _xrefFree
			if flag == "n" {
				kind = _xrefInUse
			} else if flag != "f" {
				return nil, nil, fmt.Errorf("invalid xref status %q", flag)
			}
			if _, ok := entries[first+n]; !ok && len(entries) >= d.opts.MaxObjects {
				return nil, nil, fmt.Errorf("%w: xref entries", ErrLimit)
			}
			entries[first+n] = xrefEntry{kind: kind, offset: off, gen: gen}
		}
	}
}

func parseNonnegative(s string) (int, error) {
	if !isUnsignedIntegerToken(s) {
		return 0, fmt.Errorf("invalid unsigned PDF integer %q", s)
	}
	n, e := strconv.ParseUint(s, 10, 31)
	return int(n), e
}

func (d *Document) readXRefStream(offset int) (map[int]xrefEntry, Dict, error) {
	v, err := d.parseIndirect(offset, nil)
	if err != nil {
		return nil, nil, err
	}
	st, ok := v.(*Stream)
	if !ok || AsName(st.Dict["Type"]) != "XRef" {
		return nil, nil, errors.New("startxref does not point to an xref table or /XRef stream")
	}
	widths := AsArray(st.Dict["W"])
	if len(widths) != 3 {
		return nil, nil, errors.New("xref stream requires /W with 3 widths")
	}
	var w [3]int
	stride := 0
	for i, v := range widths {
		n, e := integer(v)
		if e != nil || n < 0 || n > 8 {
			return nil, nil, errors.New("invalid /W widths")
		}
		w[i] = n
		stride += n
	}
	if stride == 0 {
		return nil, nil, errors.New("zero-length xref entries")
	}
	size, e := integer(st.Dict["Size"])
	if e != nil || size < 1 {
		return nil, nil, errors.New("invalid xref /Size")
	}
	index := AsArray(st.Dict["Index"])
	if st.Dict["Index"] == nil {
		index = Array{float64(0), float64(size)}
	}
	if len(index)%2 != 0 || len(index) == 0 {
		return nil, nil, errors.New("invalid xref /Index")
	}
	data, err := d.Decode(st)
	if err != nil {
		return nil, nil, err
	}
	entries := make(map[int]xrefEntry)
	pos := 0
	for i := 0; i < len(index); i += 2 {
		first, e := integer(index[i])
		if e != nil || first < 0 {
			return nil, nil, errors.New("invalid xref /Index start")
		}
		count, e := integer(index[i+1])
		if e != nil || count < 0 || count > d.opts.MaxObjects || first > 2147483647-count {
			return nil, nil, fmt.Errorf("%w: xref /Index count", ErrLimit)
		}
		if count > (len(data)-pos)/stride {
			return nil, nil, errors.New("truncated xref stream")
		}
		for j := 0; j < count; j++ {
			var f [3]uint64
			if w[0] == 0 {
				f[0] = uint64(_xrefInUse)
			}
			for k := range w {
				for b := 0; b < w[k]; b++ {
					f[k] = (f[k] << 8) | uint64(data[pos])
					pos++
				}
			}
			if f[1] > 2147483647 || f[2] > 2147483647 {
				return nil, nil, errors.New("xref field outside supported integer range")
			}
			e := xrefEntry{kind: xrefKind(f[0])}
			switch e.kind {
			case _xrefFree:
				e.gen = int(f[2])
			case _xrefInUse:
				e.offset = int(f[1])
				e.gen = int(f[2])
				if e.gen > 65535 {
					return nil, nil, errors.New("invalid xref stream generation")
				}
			case _xrefCompressed:
				e.stream = int(f[1])
				e.index = int(f[2])
			default:
				return nil, nil, fmt.Errorf("unsupported xref entry type %d", f[0])
			}
			if _, ok := entries[first+j]; !ok && len(entries) >= d.opts.MaxObjects {
				return nil, nil, fmt.Errorf("%w: xref stream entries", ErrLimit)
			}
			entries[first+j] = e
		}
	}
	if pos != len(data) {
		return nil, nil, errors.New("xref stream has unexpected trailing data")
	}
	return entries, st.Dict, nil
}

func (d *Document) get(r Ref) (Value, error) {
	if v, ok := d.objects[r]; ok {
		return v, nil
	}
	if d.reading[r] {
		return nil, fmt.Errorf("cyclic object/stream reference %d %d R", r.Num, r.Gen)
	}
	if len(d.reading) > _maxNesting {
		return nil, fmt.Errorf("%w: object resolution depth", ErrLimit)
	}
	e, ok := d.entries[r.Num]
	if !ok || e.kind == _xrefFree {
		return nil, fmt.Errorf("missing/free object %d %d R", r.Num, r.Gen)
	}
	if e.kind == _xrefInUse && e.gen != r.Gen || e.kind == _xrefCompressed && r.Gen != 0 {
		return nil, fmt.Errorf("generation mismatch for %d %d R", r.Num, r.Gen)
	}
	d.reading[r] = true
	defer delete(d.reading, r)
	var v Value
	var err error
	if e.kind == _xrefInUse {
		v, err = d.parseIndirect(e.offset, &r)
	} else {
		v, err = d.compressedObject(r, e)
	}
	if err != nil {
		return nil, fmt.Errorf("object %d %d: %w", r.Num, r.Gen, err)
	}
	if d.security != nil && e.kind == _xrefInUse {
		v, err = d.security.decryptIndirect(v, r)
		if err != nil {
			return nil, fmt.Errorf("decrypt object %d %d: %w", r.Num, r.Gen, err)
		}
	}
	d.objects[r] = v
	return v, nil
}

func (d *Document) parseIndirect(offset int, want *Ref) (Value, error) {
	if offset < 0 || offset >= d.fileSize() {
		return nil, errors.New("object offset outside file")
	}
	p := parser{data: d.data, source: d.source, pos: offset}
	value, err := d.parseIndirectValue(&p, want)
	if p.err != nil {
		return nil, p.err
	}
	return value, err
}

func (d *Document) parseIndirectValue(p *parser, want *Ref) (Value, error) {
	ns, e := p.word()
	if e != nil {
		return nil, e
	}
	n, e := parseNonnegative(ns)
	if e != nil {
		return nil, e
	}
	gs, e := p.word()
	if e != nil {
		return nil, e
	}
	g, e := parseNonnegative(gs)
	if e != nil || g > 65535 {
		return nil, errors.New("bad indirect object generation")
	}
	r := Ref{Num: n, Gen: g}
	if want != nil && *want != r {
		return nil, fmt.Errorf(
			"xref points to %d %d obj instead of %d %d",
			r.Num,
			r.Gen,
			want.Num,
			want.Gen,
		)
	}
	word, e := p.word()
	if e != nil || word != "obj" {
		return nil, errors.New("missing indirect object header")
	}
	v, e := p.value(0)
	if e != nil {
		return nil, e
	}
	word, e = p.word()
	if e != nil {
		return nil, e
	}
	if word == "stream" {
		dict, ok := v.(Dict)
		if !ok {
			return nil, errors.New("stream has no dictionary")
		}
		// The stream keyword is followed by an EOL, never arbitrary token data.
		for p.more(p.pos) && (p.at(p.pos) == ' ' || p.at(p.pos) == '\t') {
			p.pos++
		}
		if !p.more(p.pos) {
			return nil, errors.New("truncated stream")
		}
		switch p.at(p.pos) {
		case '\r':
			p.pos++
			if p.more(p.pos) && p.at(p.pos) == '\n' {
				p.pos++
			}
		case '\n':
			p.pos++
		default:
			return nil, errors.New("stream keyword must be followed by a newline")
		}
		lengthValue := dict["Length"]
		if _, ok := lengthValue.(Ref); ok {
			if want == nil {
				return nil, errors.New("xref stream /Length must be direct")
			}
			lengthValue, e = d.Resolve(lengthValue)
			if e != nil {
				return nil, fmt.Errorf("stream /Length: %w", e)
			}
		}
		length, e := integer(lengthValue)
		if e != nil || length < 0 || length > d.fileSize()-p.pos {
			return nil, errors.New("invalid or missing stream /Length")
		}
		st := &Stream{Dict: dict}
		if d.source == nil {
			st.Data = d.data[p.pos : p.pos+length]
		} else {
			src, offset := d.source, p.pos
			st.offset, st.encodedSize = offset, length
			st.load = func() ([]byte, error) {
				return readAt(src.reader, int64(src.size), int64(offset), int64(length))
			}
		}
		p.pos += length
		word, e = p.word()
		if e != nil || word != "endstream" {
			return nil, errors.New("stream /Length does not end at endstream")
		}
		v = st
		word, e = p.word()
		if e != nil {
			return nil, e
		}
	}
	if word != "endobj" {
		return nil, fmt.Errorf("expected endobj, got %q", word)
	}
	return v, nil
}

func (d *Document) compressedObject(r Ref, e xrefEntry) (Value, error) {
	os, ok := d.objectStreams[e.stream]
	if !ok {
		v, err := d.get(Ref{Num: e.stream, Gen: 0})
		if err != nil {
			return nil, err
		}
		st, ok := v.(*Stream)
		if !ok || AsName(st.Dict["Type"]) != "ObjStm" {
			return nil, errors.New("compressed object container is not /ObjStm")
		}
		n, er := integer(st.Dict["N"])
		if er != nil || n < 1 || n > d.opts.MaxObjects {
			return nil, fmt.Errorf("%w: invalid object stream /N", ErrLimit)
		}
		first, er := integer(st.Dict["First"])
		if er != nil || first < 0 {
			return nil, errors.New("invalid object stream /First")
		}
		data, err := d.Decode(st)
		if err != nil {
			return nil, err
		}
		if first > len(data) {
			return nil, errors.New("object stream /First outside data")
		}
		os = &objectStream{data: data, first: first, nums: make([]int, n), offsets: make([]int, n)}
		p := parser{data: data[:first]}
		for i := 0; i < n; i++ {
			w, err := p.word()
			if err != nil {
				return nil, err
			}
			num, err := parseNonnegative(w)
			if err != nil {
				return nil, err
			}
			w, err = p.word()
			if err != nil {
				return nil, err
			}
			off, err := parseNonnegative(w)
			if err != nil {
				return nil, err
			}
			if off > len(data)-first || i > 0 && off <= os.offsets[i-1] {
				return nil, errors.New("invalid object stream offsets")
			}
			os.nums[i] = num
			os.offsets[i] = off
		}
		if skip(p.data, p.pos) != first {
			return nil, errors.New("unexpected data in object stream header")
		}
		d.objectStreams[e.stream] = os
	}
	if e.index < 0 || e.index >= len(os.nums) || os.nums[e.index] != r.Num {
		return nil, errors.New("object stream index does not match xref")
	}
	start := os.first + os.offsets[e.index]
	end := len(os.data)
	if e.index+1 < len(os.nums) {
		end = os.first + os.offsets[e.index+1]
	}
	v, pos, err := ParseValue(os.data[start:end], 0)
	if err != nil {
		return nil, err
	}
	if skip(os.data[start:end], pos) != end-start {
		return nil, errors.New("unexpected trailing compressed object data")
	}
	return v, nil
}
