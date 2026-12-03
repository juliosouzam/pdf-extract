package pdftext

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

type font struct {
	name            string
	subtype         string
	unicode         *cmap
	encoding        *cmap
	identity        bool
	composite       bool
	vertical        bool
	glyphNames      [256]string
	widths          map[int]float64
	defaultWidth    float64
	ascent, descent float64
	bold, italic    bool
	unknownEncoding bool
}
type decodedGlyph struct {
	text      string
	width     float64
	wordSpace bool
	unmapped  bool
}

func resolvedDict(doc *pdfraw.Document, v pdfraw.Value) (pdfraw.Dict, error) {
	v, err := doc.Resolve(v)
	if err != nil {
		return nil, err
	}
	return pdfraw.AsDict(v), nil
}
func resolvedArray(doc *pdfraw.Document, v pdfraw.Value) (pdfraw.Array, error) {
	v, err := doc.Resolve(v)
	if err != nil {
		return nil, err
	}
	return pdfraw.AsArray(v), nil
}

func loadFont(doc *pdfraw.Document, v pdfraw.Value, warn func(string)) (*font, error) {
	d, err := resolvedDict(doc, v)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, errors.New("font resource is not a dictionary")
	}
	f := &font{
		name:         pdfraw.AsName(d["BaseFont"]),
		subtype:      pdfraw.AsName(d["Subtype"]),
		widths:       make(map[int]float64),
		defaultWidth: 500,
		ascent:       718,
		descent:      -207,
	}
	if i := strings.IndexByte(f.name, '+'); i == 6 {
		f.name = f.name[i+1:]
	}
	if f.name == "" {
		f.name = "UnknownFont"
	}
	lower := strings.ToLower(f.name)
	f.bold = strings.Contains(lower, "bold") || strings.Contains(lower, "black") ||
		strings.Contains(lower, "demi") ||
		strings.Contains(lower, "heavy")
	f.italic = strings.Contains(lower, "italic") || strings.Contains(lower, "oblique")
	if strings.HasPrefix(f.name, "Times") {
		f.ascent, f.descent = 683, -217
	}
	if strings.HasPrefix(f.name, "Courier") {
		f.ascent, f.descent = 629, -157
		f.defaultWidth = 600
	}
	if u, ok := d["ToUnicode"]; ok {
		value, err := doc.Resolve(u)
		if err != nil {
			return nil, err
		}
		st, ok := value.(*pdfraw.Stream)
		if !ok {
			warn(fmt.Sprintf("font %s has an invalid ToUnicode stream", f.name))
		} else {
			data, err := doc.Decode(st)
			if err != nil {
				return nil, fmt.Errorf("font %s ToUnicode: %w", f.name, err)
			}
			f.unicode, err = parseCMap(data)
			if err != nil {
				return nil, fmt.Errorf("font %s ToUnicode: %w", f.name, err)
			}
			if f.unicode.usesBase {
				warn(
					fmt.Sprintf(
						"font %s ToUnicode uses an external base CMap; missing mappings are replaced",
						f.name,
					),
				)
			}
		}
	}
	f.composite = f.subtype == "Type0"
	descDict := d
	if f.composite {
		f.defaultWidth = 1000
		children, err := resolvedArray(doc, d["DescendantFonts"])
		if err != nil {
			return nil, err
		}
		if len(children) == 0 {
			return nil, fmt.Errorf("font %s has no DescendantFonts", f.name)
		}
		descDict, err = resolvedDict(doc, children[0])
		if err != nil {
			return nil, err
		}
		enc, err := doc.Resolve(d["Encoding"])
		if err != nil {
			return nil, err
		}
		name := pdfraw.AsName(enc)
		f.identity = name == "Identity-H" || name == "Identity-V"
		f.vertical = name == "Identity-V" || strings.HasSuffix(name, "-V")
		if st, ok := enc.(*pdfraw.Stream); ok {
			data, err := doc.Decode(st)
			if err != nil {
				return nil, err
			}
			f.encoding, err = parseCMap(data)
			if err != nil {
				return nil, err
			}
			if f.encoding.vertical || pdfraw.AsFloat(st.Dict["WMode"]) == 1 {
				f.vertical = true
			}
		} else if !f.identity {
			warn(
				fmt.Sprintf(
					"font %s uses unsupported predefined CMap %s; glyph widths may be approximate",
					f.name,
					name,
				),
			)
		}
		if f.unicode == nil {
			warn(
				fmt.Sprintf(
					"font %s is composite without ToUnicode; CIDs are not Unicode and will be replaced",
					f.name,
				),
			)
		}
		if n, ok := descDict["DW"].(float64); ok {
			f.defaultWidth = n
		}
		widths, err := resolvedArray(doc, descDict["W"])
		if err != nil {
			return nil, err
		}
		for i := 0; i < len(widths); {
			if i+1 >= len(widths) {
				return nil, fmt.Errorf("font %s invalid CID widths", f.name)
			}
			start, ok := widths[i].(float64)
			if !ok || start < 0 || start > 65535 || start != math.Trunc(start) {
				return nil, fmt.Errorf("font %s invalid CID width index", f.name)
			}
			next, err := doc.Resolve(widths[i+1])
			if err != nil {
				return nil, err
			}
			if a, ok := next.(pdfraw.Array); ok {
				if int(start)+len(a) > 65536 {
					return nil, fmt.Errorf("font %s width range exceeds CID limit", f.name)
				}
				for j, v := range a {
					n, ok := v.(float64)
					if !ok {
						return nil, fmt.Errorf("font %s invalid CID width", f.name)
					}
					f.widths[int(start)+j] = n
				}
				i += 2
			} else {
				end, ok := next.(float64)
				if !ok || end < start || end > 65535 || end != math.Trunc(end) ||
					i+2 >= len(widths) {
					return nil, fmt.Errorf("font %s invalid CID width range", f.name)
				}
				w, ok := widths[i+2].(float64)
				if !ok {
					return nil, fmt.Errorf("font %s invalid CID width value", f.name)
				}
				for c := int(start); c <= int(end); c++ {
					f.widths[c] = w
				}
				i += 3
			}
		}
	} else {
		knownCore := _coreWidths[f.name] != nil
		enc, err := doc.Resolve(d["Encoding"])
		if err != nil {
			return nil, err
		}
		encName := pdfraw.AsName(enc)
		var differences pdfraw.Array
		if ed := pdfraw.AsDict(enc); ed != nil {
			encName = pdfraw.AsName(ed["BaseEncoding"])
			differences, err = resolvedArray(doc, ed["Differences"])
			if err != nil {
				return nil, err
			}
		}
		if encName == "" && knownCore {
			encName = "StandardEncoding"
		}
		if arr, ok := _baseEncodings[encName]; ok {
			f.glyphNames = arr
		} else {
			f.unknownEncoding = true
			if f.unicode == nil {
				warn(
					fmt.Sprintf(
						"font %s has no supported encoding/ToUnicode; unknown glyphs are replaced",
						f.name,
					),
				)
			}
		}
		code := 0
		for _, item := range differences {
			switch v := item.(type) {
			case float64:
				if v < 0 || v > 255 || v != math.Trunc(v) {
					return nil, fmt.Errorf("font %s invalid Differences code", f.name)
				}
				code = int(v)
			case pdfraw.Name:
				if code < 0 || code > 255 {
					return nil, fmt.Errorf("font %s Differences exceeds 255", f.name)
				}
				f.glyphNames[code] = string(v)
				code++
			default:
				return nil, fmt.Errorf("font %s invalid Differences item", f.name)
			}
		}
		first := int(pdfraw.AsFloat(d["FirstChar"]))
		widths, err := resolvedArray(doc, d["Widths"])
		if err != nil {
			return nil, err
		}
		if first < 0 || first+len(widths) > 256 {
			return nil, fmt.Errorf("font %s invalid simple-font width range", f.name)
		}
		for i, v := range widths {
			n, ok := v.(float64)
			if !ok {
				return nil, fmt.Errorf("font %s invalid Widths value", f.name)
			}
			f.widths[first+i] = n
		}
		if f.subtype == "Type3" {
			warn(fmt.Sprintf("font %s is Type3; text bounds are approximate", f.name))
		}
	}
	fd, err := resolvedDict(doc, descDict["FontDescriptor"])
	if err != nil {
		return nil, err
	}
	if fd != nil {
		if n, ok := fd["Ascent"].(float64); ok {
			f.ascent = n
		}
		if n, ok := fd["Descent"].(float64); ok {
			f.descent = n
		}
		if n, ok := fd["MissingWidth"].(float64); ok && !f.composite {
			f.defaultWidth = n
		}
		if n, ok := fd["ItalicAngle"].(float64); ok && n != 0 {
			f.italic = true
		}
		flags := int(pdfraw.AsFloat(fd["Flags"]))
		if flags&(1<<18) != 0 {
			f.bold = true
		}
		if flags&(1<<6) != 0 {
			f.italic = true
		}
	}
	if f.ascent <= f.descent || math.IsNaN(f.ascent) || math.IsNaN(f.descent) {
		f.ascent, f.descent = 800, -200
	}
	if f.vertical {
		warn(
			fmt.Sprintf(
				"font %s uses vertical writing, which is not supported; text will be omitted",
				f.name,
			),
		)
	}
	return f, nil
}

func (f *font) decodeInto(b []byte, warn func(string), out []decodedGlyph) []decodedGlyph {
	out = out[:0]
	for len(b) > 0 {
		n := 1
		if f.composite {
			n = 2
			if f.unicode != nil {
				n = f.unicode.codeLen(b, n)
			} else if f.encoding != nil {
				n = f.encoding.codeLen(b, n)
			}
		}
		if n > len(b) {
			n = len(b)
		}
		code := b[:n]
		b = b[n:]
		value := int(codeNumber(code))
		text := ""
		unmapped := false
		if f.unicode != nil {
			text = f.unicode.unicode[string(code)]
		}
		if text == "" && !f.composite && value < 256 {
			text = glyphNameToUnicode(f.glyphNames[value])
		}
		if text == "" {
			unmapped = true
			text = "�"
			warn(fmt.Sprintf("unmapped character(s) in font %s were replaced with U+FFFD", f.name))
		}
		widthCode := value
		if f.composite && !f.identity && f.encoding != nil {
			if cid, ok := f.encoding.cids[string(code)]; ok {
				widthCode = cid
			}
		}
		width, ok := f.widths[widthCode]
		if !ok {
			width = f.defaultWidth
			if !f.composite && value < 256 {
				if ws := _coreWidths[f.name]; ws != nil {
					if v, ok := ws[f.glyphNames[value]]; ok {
						width = v
					}
				}
			}
		}
		out = append(out, decodedGlyph{text: text, width: width, wordSpace: len(code) == 1 && code[0] == 32, unmapped: unmapped})
	}
	return out
}
