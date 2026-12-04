package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"net/url"
	"path"
	"strings"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

const (
	_pkgRel     = "http://schemas.openxmlformats.org/package/2006/relationships"
	_types      = "http://schemas.openxmlformats.org/package/2006/content-types"
	_rel        = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	_strictRel  = "http://purl.oclc.org/ooxml/officeDocument/relationships"
	_mainType   = "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"
	_xmlLimit   = 16 << 20
	_maxEntries = 8192
)

type relationship struct{ kind, target, mode string }

func (r relationship) is(local string) bool {
	return r.kind == _rel+"/"+local || r.kind == _strictRel+"/"+local
}

type parts map[string]*zip.File

func Extract(src io.ReaderAt, size int64, name string, expandedLimit int64) (*document.Document, error) {
	p, main, links, err := openPackage(src, size, expandedLimit)
	if err != nil {
		return nil, err
	}
	data, err := p.read(main, _xmlLimit)
	if err != nil {
		return nil, err
	}
	b := bodyReader{parts: p, main: main, links: links, limit: min(expandedLimit, 32<<20), mediaLimit: min(expandedLimit, 128<<20)}
	var pages []document.Page
	notes := make(map[int][]noteRef)
	b.emit = func(page document.Page, refs []noteRef) error {
		pages = append(pages, page)
		if len(refs) != 0 {
			notes[page.Number] = refs
		}
		return nil
	}
	if err := b.read(bytes.NewReader(data)); err != nil {
		return nil, fmt.Errorf("read %s: %w", main, err)
	}
	if len(pages) == 1 && len(b.sections) == 1 {
		pages[0].Pagination = "docx_logical"
	}
	if err := augmentPages(p, main, links, pages, b.sections, notes, b.mediaLimit, b.limit); err != nil {
		return nil, err
	}
	return &document.Document{Source: name, FormatVersion: "docx-flow/2", Pages: pages}, nil
}

func openPackage(src io.ReaderAt, size, expandedLimit int64) (parts, string, map[string]relationship, error) {
	if src == nil {
		return nil, "", nil, errors.New("nil DOCX source")
	}
	if err := checkDirectory(src, size); err != nil {
		return nil, "", nil, err
	}
	z, err := zip.NewReader(src, size)
	if err != nil {
		return nil, "", nil, err
	}
	if expandedLimit <= 0 || len(z.File) > _maxEntries {
		return nil, "", nil, errors.New("DOCX package exceeds configured limits")
	}
	p := make(parts, len(z.File))
	remaining := uint64(expandedLimit)
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() || !validPart(f.Name) || p[f.Name] != nil {
			return nil, "", nil, fmt.Errorf("invalid or duplicate DOCX part %q", f.Name)
		}
		if f.UncompressedSize64 > remaining {
			return nil, "", nil, errors.New("DOCX package exceeds expanded byte limit")
		}
		remaining -= f.UncompressedSize64
		p[f.Name] = f
	}
	main, err := p.mainPart()
	if err != nil {
		return nil, "", nil, err
	}
	rels := path.Join(path.Dir(main), "_rels", path.Base(main)+".rels")
	links := map[string]relationship{}
	if p[rels] != nil {
		links, err = p.relationships(rels)
		if err != nil {
			return nil, "", nil, err
		}
	}
	return p, main, links, nil
}

func validPart(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00")
}
func targetPart(owner, target string) (string, error) {
	u, err := url.Parse(target)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || u.Path == "" || strings.HasPrefix(u.Path, "//") || strings.ContainsAny(u.Path, "\\\x00") {
		return "", fmt.Errorf("invalid internal DOCX target %q", target)
	}
	name := path.Join(path.Dir(owner), u.Path)
	if strings.HasPrefix(u.Path, "/") {
		name = path.Clean(strings.TrimPrefix(u.Path, "/"))
	}
	if !validPart(name) {
		return "", fmt.Errorf("DOCX target leaves package %q", target)
	}
	return name, nil
}
func (p parts) read(name string, limit int64) ([]byte, error) {
	f := p[name]
	if f == nil {
		return nil, fmt.Errorf("missing DOCX part %q", name)
	}
	if f.UncompressedSize64 > uint64(limit) {
		return nil, fmt.Errorf("DOCX part exceeds size limit: %s", name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
	if err == nil && uint64(len(data)) != f.UncompressedSize64 {
		err = errors.New("inconsistent expanded size")
	}
	if err != nil {
		return nil, fmt.Errorf("read DOCX part %q: %w", name, err)
	}
	return data, nil
}
func attr(e xml.StartElement, space, name string) string {
	for _, a := range e.Attr {
		if a.Name.Space == space && a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
func tokens(data []byte) iter.Seq2[xml.Token, error] {
	return readTokens(bytes.NewReader(data))
}

func readTokens(src io.Reader) iter.Seq2[xml.Token, error] {
	return func(yield func(xml.Token, error) bool) {
		d := xml.NewDecoder(src)
		depth, count := 0, 0
		for {
			tok, err := d.Token()
			if err == io.EOF {
				if count == 0 {
					yield(nil, errors.New("empty XML"))
				}
				return
			}
			if err != nil {
				yield(nil, err)
				return
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if depth == 0 && count > 0 || depth >= 128 || count >= 250000 {
					yield(nil, errors.New("invalid XML structure or XML element limit exceeded"))
					return
				}
				depth++
				count++
			case xml.EndElement:
				depth--
			case xml.Directive:
				yield(nil, errors.New("XML directives are unsupported"))
				return
			case xml.CharData:
				if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
					yield(nil, errors.New("unexpected text outside XML root"))
					return
				}
			}
			if !yield(tok, nil) {
				return
			}
		}
	}
}
func (p parts) metadata(name, space, root string, child func(xml.StartElement) error) error {
	data, err := p.read(name, _xmlLimit)
	if err != nil {
		return err
	}
	depth := 0
	for tok, err := range tokens(data) {
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 && (t.Name.Space != space || t.Name.Local != root) {
				return fmt.Errorf("unexpected root of %s", name)
			}
			if depth == 2 && t.Name.Space == space {
				if err := child(t); err != nil {
					return err
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	return nil
}
func (p parts) relationships(name string) (map[string]relationship, error) {
	out := make(map[string]relationship)
	err := p.metadata(name, _pkgRel, "Relationships", func(e xml.StartElement) error {
		if e.Name.Local != "Relationship" {
			return nil
		}
		id := attr(e, "", "Id")
		r := relationship{kind: attr(e, "", "Type"), target: attr(e, "", "Target"), mode: attr(e, "", "TargetMode")}
		if id == "" || r.kind == "" || r.target == "" || (r.mode != "" && r.mode != "Internal" && r.mode != "External") {
			return fmt.Errorf("invalid DOCX relationship in %s", name)
		}
		if _, ok := out[id]; ok {
			return fmt.Errorf("duplicate DOCX relationship %s", id)
		}
		out[id] = r
		return nil
	})
	return out, err
}
func (p parts) mainPart() (string, error) {
	links, err := p.relationships("_rels/.rels")
	if err != nil {
		return "", err
	}
	main := ""
	for _, link := range links {
		if !link.is("officeDocument") {
			continue
		}
		if main != "" || link.mode == "External" {
			return "", errors.New("invalid DOCX main document relationship")
		}
		main, err = targetPart("", link.target)
		if err != nil {
			return "", err
		}
	}
	if main == "" {
		return "", errors.New("no office document in package")
	}
	var typ string
	err = p.metadata("[Content_Types].xml", _types, "Types", func(e xml.StartElement) error {
		if e.Name.Local == "Override" && attr(e, "", "PartName") == "/"+main {
			typ = attr(e, "", "ContentType")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if typ != _mainType {
		return "", errors.New("office package does not contain a DOCX main document")
	}
	return main, nil
}

func mediaTypeForTarget(target string) string {
	switch strings.ToLower(path.Ext(target)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}
