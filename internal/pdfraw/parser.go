package pdfraw

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
)

const (
	_maxNesting        = 100
	_maxContainerItems = 1000000
)

// ParseValue parses one PDF value at offset. Content-stream operators are
// returned as Keyword. Literal and hex strings are byte strings, not Unicode.
// Comments and whitespace are skipped. At end of input it returns io.EOF.
func ParseValue(data []byte, offset int) (Value, int, error) {
	if offset < 0 || offset > len(data) {
		return nil, offset, fmt.Errorf("invalid PDF offset %d", offset)
	}
	p := parser{data: data, pos: offset}
	v, err := p.value(0)
	return v, p.pos, err
}

type parser struct {
	data []byte
	pos  int
}

func white(b byte) bool {
	return b == 0 || b == '\t' || b == '\n' || b == '\f' || b == '\r' || b == ' '
}
func delimiter(b byte) bool {
	switch b {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return white(b)
}
func skip(data []byte, pos int) int {
	for pos < len(data) {
		if white(data[pos]) {
			pos++
			continue
		}
		if data[pos] == '%' {
			for pos < len(data) && data[pos] != '\r' && data[pos] != '\n' {
				pos++
			}
			continue
		}
		break
	}
	return pos
}
func (p *parser) word() (string, error) {
	p.pos = skip(p.data, p.pos)
	if p.pos == len(p.data) {
		return "", io.EOF
	}
	start := p.pos
	for p.pos < len(p.data) && !delimiter(p.data[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		return "", fmt.Errorf("unexpected byte %q at %d", p.data[p.pos], p.pos)
	}
	return string(p.data[start:p.pos]), nil
}

func (p *parser) value(depth int) (Value, error) {
	if depth > _maxNesting {
		return nil, fmt.Errorf("%w: object nesting exceeds %d", ErrLimit, _maxNesting)
	}
	p.pos = skip(p.data, p.pos)
	if p.pos == len(p.data) {
		return nil, io.EOF
	}
	switch p.data[p.pos] {
	case '/':
		p.pos++
		start := p.pos
		for p.pos < len(p.data) && !delimiter(p.data[p.pos]) {
			p.pos++
		}
		name := p.data[start:p.pos]
		out := make([]byte, 0, len(name))
		for i := 0; i < len(name); i++ {
			if name[i] != '#' {
				out = append(out, name[i])
				continue
			}
			if i+2 >= len(name) {
				return nil, fmt.Errorf("truncated name escape at %d", start+i)
			}
			var b [1]byte
			if _, err := hex.Decode(b[:], name[i+1:i+3]); err != nil {
				return nil, fmt.Errorf("invalid name escape: %w", err)
			}
			out = append(out, b[0])
			i += 2
		}
		return Name(out), nil
	case '(':
		return p.literal()
	case '<':
		if p.pos+1 < len(p.data) && p.data[p.pos+1] == '<' {
			p.pos += 2
			d := make(Dict)
			for count := 0; ; count++ {
				if count > _maxContainerItems {
					return nil, fmt.Errorf("%w: dictionary too large", ErrLimit)
				}
				p.pos = skip(p.data, p.pos)
				if p.pos+1 < len(p.data) && p.data[p.pos] == '>' && p.data[p.pos+1] == '>' {
					p.pos += 2
					return d, nil
				}
				k, err := p.value(depth + 1)
				if err != nil {
					return nil, fmt.Errorf("dictionary key: %w", err)
				}
				name, ok := k.(Name)
				if !ok {
					return nil, fmt.Errorf("dictionary key is not a name at %d", p.pos)
				}
				v, err := p.value(depth + 1)
				if err != nil {
					return nil, fmt.Errorf("dictionary value /%s: %w", name, err)
				}
				d[string(name)] = v
			}
		}
		p.pos++
		nibbles := make([]byte, 0)
		for p.pos < len(p.data) && p.data[p.pos] != '>' {
			b := p.data[p.pos]
			p.pos++
			if white(b) {
				continue
			}
			if !isHex(b) {
				return nil, fmt.Errorf("invalid hex-string digit %q", b)
			}
			nibbles = append(nibbles, b)
		}
		if p.pos == len(p.data) {
			return nil, errors.New("unterminated PDF hex string")
		}
		p.pos++
		if len(nibbles)%2 != 0 {
			nibbles = append(nibbles, '0')
		}
		out := make([]byte, len(nibbles)/2)
		_, err := hex.Decode(out, nibbles)
		return out, err
	case '[':
		p.pos++
		a := make(Array, 0)
		for {
			if len(a) >= _maxContainerItems {
				return nil, fmt.Errorf("%w: array too large", ErrLimit)
			}
			p.pos = skip(p.data, p.pos)
			if p.pos < len(p.data) && p.data[p.pos] == ']' {
				p.pos++
				return a, nil
			}
			v, err := p.value(depth + 1)
			if err != nil {
				return nil, fmt.Errorf("array value: %w", err)
			}
			a = append(a, v)
		}
	case ']', '>', ')', '{', '}':
		return nil, fmt.Errorf("unexpected PDF delimiter %q at %d", p.data[p.pos], p.pos)
	default:
		w, err := p.word()
		if err != nil {
			return nil, err
		}
		switch w {
		case "null":
			return nil, nil
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		if isNumber(w) {
			n, err := strconv.ParseFloat(w, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return nil, fmt.Errorf("invalid PDF number %q", w)
			}
			// References require two nonnegative integers followed by R. Restore
			// the cursor on any other lookahead (content operators use numbers).
			end := p.pos
			if n >= 0 && n <= 2147483647 && math.Trunc(n) == n && isIntegerToken(w) {
				w2, e2 := p.word()
				if e2 == nil && isUnsignedIntegerToken(w2) {
					g, e := strconv.ParseUint(w2, 10, 16)
					if e == nil {
						w3, e3 := p.word()
						if e3 == nil && w3 == "R" {
							return Ref{Num: int(n), Gen: int(g)}, nil
						}
					}
				}
			}
			p.pos = end
			return n, nil
		}
		return Keyword(w), nil
	}
}

func isHex(
	b byte,
) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}
func isUnsignedIntegerToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range s {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
func isIntegerToken(s string) bool {
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	return isUnsignedIntegerToken(s)
}
func isNumber(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '+' || s[0] == '-' {
		s = s[1:]
	}
	digits, dots := 0, 0
	for i := range s {
		switch {
		case s[i] == '.':
			dots++
			if dots > 1 {
				return false
			}
		case s[i] >= '0' && s[i] <= '9':
			digits++
		default:
			return false
		}
	}
	return digits > 0
}

func (p *parser) literal() ([]byte, error) {
	p.pos++
	out := make([]byte, 0)
	depth := 1
	for p.pos < len(p.data) {
		b := p.data[p.pos]
		p.pos++
		switch b {
		case '(':
			depth++
			if depth > _maxNesting {
				return nil, fmt.Errorf("%w: literal string nesting", ErrLimit)
			}
			out = append(out, b)
		case ')':
			depth--
			if depth == 0 {
				return out, nil
			}
			out = append(out, b)
		case '\r':
			if p.pos < len(p.data) && p.data[p.pos] == '\n' {
				p.pos++
			}
			out = append(out, '\n')
		case '\\':
			if p.pos >= len(p.data) {
				return nil, errors.New("unterminated PDF string escape")
			}
			e := p.data[p.pos]
			p.pos++
			switch e {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case '\r':
				if p.pos < len(p.data) && p.data[p.pos] == '\n' {
					p.pos++
				}
			case '\n': // A backslash-newline continues the literal string.
			default:
				if e >= '0' && e <= '7' {
					v := int(e - '0')
					for n := 1; n < 3 && p.pos < len(p.data) && p.data[p.pos] >= '0' && p.data[p.pos] <= '7'; n++ {
						v = v*8 + int(p.data[p.pos]-'0')
						p.pos++
					}
					out = append(out, byte(v))
				} else {
					out = append(out, e)
				}
			}
		default:
			out = append(out, b)
		}
	}
	return nil, errors.New("unterminated PDF literal string")
}
