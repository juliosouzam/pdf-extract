package pdftext

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

const _maxCMapEntries = 65536

type codeSpace struct{ low, high []byte }
type cmap struct {
	unicode  map[string]string
	cids     map[string]int
	spaces   []codeSpace
	lengths  []int
	usesBase bool
	vertical bool
}

func parseCMap(data []byte) (*cmap, error) {
	c := &cmap{unicode: make(map[string]string), cids: make(map[string]int)}
	pos := 0
	read := func() (pdfraw.Value, error) { v, next, err := pdfraw.ParseValue(data, pos); pos = next; return v, err }
	var prev pdfraw.Value
	for {
		v, err := read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("CMap syntax: %w", err)
		}
		op, ok := v.(pdfraw.Keyword)
		if !ok {
			if name, yes := prev.(pdfraw.Name); yes && name == "WMode" {
				if n, yes := v.(float64); yes && n == 1 {
					c.vertical = true
				}
			}
			prev = v
			continue
		}
		if op == "usecmap" {
			c.usesBase = true
		}
		if op != "begincodespacerange" && op != "beginbfchar" && op != "beginbfrange" &&
			op != "begincidchar" &&
			op != "begincidrange" {
			prev = v
			continue
		}
		nf, ok := prev.(float64)
		if !ok || nf < 0 || nf > _maxCMapEntries || nf != float64(int(nf)) {
			return nil, errors.New("invalid CMap entry count")
		}
		for i := 0; i < int(nf); i++ {
			a, err := read()
			if err != nil {
				return nil, err
			}
			lo, ok := a.([]byte)
			if !ok || len(lo) < 1 || len(lo) > 4 {
				return nil, errors.New("invalid CMap source code")
			}
			b, err := read()
			if err != nil {
				return nil, err
			}
			switch op {
			case "begincodespacerange":
				hi, ok := b.([]byte)
				if !ok || len(hi) != len(lo) || codeNumber(hi) < codeNumber(lo) {
					return nil, errors.New("invalid CMap code space")
				}
				c.spaces = append(c.spaces, codeSpace{low: lo, high: hi})
			case "beginbfchar":
				dst, ok := b.([]byte)
				if !ok {
					return nil, errors.New("invalid CMap Unicode destination")
				}
				s, err := decodeUTF16BE(dst)
				if err != nil {
					return nil, err
				}
				c.unicode[string(lo)] = s
			case "begincidchar":
				cid, ok := b.(float64)
				if !ok || cid < 0 || cid > 65535 || cid != float64(int(cid)) {
					return nil, errors.New("invalid CMap CID")
				}
				c.cids[string(lo)] = int(cid)
			case "beginbfrange", "begincidrange":
				hi, ok := b.([]byte)
				if !ok || len(hi) != len(lo) || codeNumber(hi) < codeNumber(lo) {
					return nil, errors.New("invalid CMap source range")
				}
				delta := uint64(codeNumber(hi)) - uint64(codeNumber(lo))
				if delta >= _maxCMapEntries ||
					uint64(len(c.unicode)+len(c.cids))+delta+1 > _maxCMapEntries {
					return nil, errors.New("CMap mapping limit exceeded")
				}
				dst, err := read()
				if err != nil {
					return nil, err
				}
				for j := uint64(0); j <= delta; j++ {
					key := string(incrementBytes(lo, j))
					if op == "begincidrange" {
						cid, ok := dst.(float64)
						if !ok || cid < 0 || cid+float64(delta) > 65535 ||
							cid != float64(int(cid)) {
							return nil, errors.New("invalid CMap CID range")
						}
						c.cids[key] = int(cid) + int(j)
					} else {
						var out []byte
						switch d := dst.(type) {
						case []byte:
							out = incrementBytes(d, j)
						case pdfraw.Array:
							if uint64(len(d)) != delta+1 {
								return nil, errors.New("CMap range destination length mismatch")
							}
							var ok bool
							out, ok = d[int(j)].([]byte)
							if !ok {
								return nil, errors.New("invalid CMap range destination")
							}
						default:
							return nil, errors.New("invalid CMap range destination")
						}
						s, err := decodeUTF16BE(out)
						if err != nil {
							return nil, err
						}
						c.unicode[key] = s
					}
				}
			}
			if len(c.unicode)+len(c.cids) > _maxCMapEntries {
				return nil, errors.New("CMap mapping limit exceeded")
			}
		}
		prev = nil
	}
	lengths := make(map[int]bool)
	for k := range c.unicode {
		lengths[len(k)] = true
	}
	for k := range c.cids {
		lengths[len(k)] = true
	}
	for _, s := range c.spaces {
		lengths[len(s.low)] = true
	}
	for n := range lengths {
		c.lengths = append(c.lengths, n)
	}
	sort.Ints(c.lengths)
	return c, nil
}

func codeNumber(s []byte) uint32 {
	var n uint32
	for _, b := range s {
		n = n<<8 | uint32(b)
	}
	return n
}
func incrementBytes(b []byte, n uint64) []byte {
	out := append([]byte(nil), b...)
	for i := len(out) - 1; i >= 0; i-- {
		n += uint64(out[i])
		out[i] = byte(n)
		n >>= 8
	}
	return out
}

func decodeUTF16BE(b []byte) (string, error) {
	if len(b)%2 != 0 {
		return "", errors.New("odd-length UTF-16BE CMap destination")
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.BigEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u)), nil
}

func (c *cmap) codeLen(b []byte, fallback int) int {
	if c != nil {
		for _, s := range c.spaces {
			n := len(s.low)
			if n <= len(b) {
				v := codeNumber(b[:n])
				if v >= codeNumber(s.low) && v <= codeNumber(s.high) {
					return n
				}
			}
		}
		for _, n := range c.lengths {
			if n <= len(b) {
				if _, ok := c.unicode[string(b[:n])]; ok {
					return n
				}
				if _, ok := c.cids[string(b[:n])]; ok {
					return n
				}
			}
		}
	}
	return min(fallback, len(b))
}

func glyphNameToUnicode(name string) string {
	name = strings.SplitN(name, ".", 2)[0]
	if s, ok := _glyphUnicode[name]; ok {
		return s
	}
	if strings.Contains(name, "_") {
		var out strings.Builder
		for _, n := range strings.Split(name, "_") {
			s := glyphNameToUnicode(n)
			if s == "" {
				return ""
			}
			out.WriteString(s)
		}
		return out.String()
	}
	if strings.HasPrefix(name, "uni") && len(name) > 3 && (len(name)-3)%4 == 0 {
		b := make([]byte, 0, (len(name)-3)/2)
		for i := 3; i < len(name); i += 4 {
			v, e := strconv.ParseUint(name[i:i+4], 16, 16)
			if e != nil {
				return ""
			}
			b = append(b, byte(v>>8), byte(v))
		}
		s, _ := decodeUTF16BE(b)
		return s
	}
	if strings.HasPrefix(name, "u") && len(name) >= 5 && len(name) <= 7 {
		v, e := strconv.ParseInt(name[1:], 16, 32)
		if e == nil && utf8.ValidRune(rune(v)) {
			return string(rune(v))
		}
	}
	return ""
}

func decodePDFString(b []byte) string {
	if len(b) >= 2 && b[0] == 0xfe && b[1] == 0xff {
		s, err := decodeUTF16BE(b[2:])
		if err == nil {
			return s
		}
		return string(utf8.RuneError)
	}
	if len(b) >= 3 && b[0] == 0xef && b[1] == 0xbb && b[2] == 0xbf {
		return strings.ToValidUTF8(string(b[3:]), "�")
	}
	high := []rune("•†‡…—–ƒ⁄‹›−‰„“”‘’‚™ﬁﬂŁŒŠŸŽıłœšž�")
	low := []rune("˘ˇˆ˙˝˛˚˜")
	var out strings.Builder
	for _, v := range b {
		switch {
		case v >= 0x18 && v <= 0x1f:
			out.WriteRune(low[v-0x18])
		case v >= 0x80 && v <= 0x9f:
			out.WriteRune(high[v-0x80])
		case v == 0xa0:
			out.WriteRune('€')
		default:
			out.WriteRune(rune(v))
		}
	}
	return out.String()
}
