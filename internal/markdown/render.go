// Package markdown renders the intermediate document as UTF-8 Markdown.
package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

type Options struct{ PageMarkers bool }

type inlineMode int

const (
	_bodyText inlineMode = iota + 1
	_headingText
)

var _special = strings.NewReplacer(
	"&",
	"&amp;",
	"\\",
	"\\\\",
	"`",
	"\\`",
	"*",
	"\\*",
	"_",
	"\\_",
	"[",
	"\\[",
	"]",
	"\\]",
	"<",
	"&lt;",
	">",
	"&gt;",
	"|",
	"\\|",
	"#",
	"\\#",
)
var _numericMarker = regexp.MustCompile(`^[0-9]+[.)]$`)
var _lineMarker = regexp.MustCompile(`^(\d+)([.)]) `)

var _urlEscape = strings.NewReplacer(">", "%3E", "<", "%3C", " ", "%20")

func Render(doc *document.Document, opts Options) string {
	if doc == nil {
		return ""
	}
	var out strings.Builder
	for _, page := range doc.Pages {
		if opts.PageMarkers {
			fmt.Fprintf(&out, "<!-- page: %d -->\n\n", page.Number)
		}
		renderPage(&out, &page)
	}
	if out.Len() == 0 {
		return ""
	}
	return strings.TrimRight(out.String(), "\n") + "\n"
}

// RenderPage renders one already laid-out page without a page marker. The
// returned string is independent of the other pages in the document.
func RenderPage(page *document.Page) string {
	if page == nil || len(page.Blocks) == 0 {
		return ""
	}
	var out strings.Builder
	renderPage(&out, page)
	return strings.TrimRight(out.String(), "\n") + "\n"
}

func renderPage(out *strings.Builder, page *document.Page) {
	for _, b := range page.Blocks {
		switch b.Type {
		case "heading":
			level := max(1, min(6, b.Level))
			out.WriteString(strings.Repeat("#", level))
			out.WriteByte(' ')
			out.WriteString(renderInlines(b.Inlines, b.Text, _headingText))
			out.WriteString("\n\n")
		case "list":
			for _, item := range b.Items {
				marker := "-"
				content := renderInlines(item.Inlines, item.Text, _bodyText)
				if _numericMarker.MatchString(item.Marker) {
					marker = item.Marker[:len(item.Marker)-1] + "."
				} else if len(item.Marker) > 1 && isASCIILetter(item.Marker[0]) {
					content = escape(item.Marker) + " " + content
				}
				depth := min(8, max(0, item.Depth))
				out.WriteString(strings.Repeat("    ", depth))
				out.WriteString(marker)
				out.WriteString(" ")
				out.WriteString(content)
				out.WriteString("\n")
			}
			out.WriteByte('\n')
		case "table":
			for i, row := range b.Rows {
				mode := _bodyText
				if i == 0 {
					mode = _headingText
				}
				out.WriteString("| ")
				for j, c := range row {
					if j > 0 {
						out.WriteString(" | ")
					}
					out.WriteString(renderInlines(c.Inlines, c.Text, mode))
				}
				out.WriteString(" |\n")
				if i == 0 {
					out.WriteString("|")
					for range row {
						out.WriteString(" --- |")
					}
					out.WriteByte('\n')
				}
			}
			out.WriteByte('\n')
		default:
			content := renderInlines(b.Inlines, b.Text, _bodyText)
			if strings.HasPrefix(content, "- ") || strings.HasPrefix(content, "+ ") {
				content = "\\" + content
			}
			content = _lineMarker.ReplaceAllString(content, "$1\\$2 ")
			out.WriteString(content)
			out.WriteString("\n\n")
		}
	}
}

func escape(s string) string {
	s = _special.Replace(s)
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", " "), "\n", " ")
	return s
}

func renderInlines(in []document.Inline, plain string, mode inlineMode) string {
	if len(in) == 0 {
		return escape(plain)
	}
	var out strings.Builder
	for _, s := range in {
		text := s.Text
		trimmed := strings.TrimFunc(text, unicode.IsSpace)
		if trimmed == "" {
			out.WriteString(text)
			continue
		}
		left := strings.TrimRightFunc(text, unicode.IsSpace)
		prefix := text[:len(text)-len(strings.TrimLeftFunc(text, unicode.IsSpace))]
		suffix := text[len(left):]
		out.WriteString(prefix)
		content := escape(trimmed)
		if s.Italic {
			content = "*" + content + "*"
		}
		if s.Bold && mode != _headingText {
			content = "**" + content + "**"
		}
		if strings.HasPrefix(s.URL, "https://") || strings.HasPrefix(s.URL, "http://") ||
			strings.HasPrefix(s.URL, "mailto:") {
			content = "[" + content + "](<" + _urlEscape.Replace(s.URL) + ">)"
		}
		out.WriteString(content)
		out.WriteString(suffix)
	}
	return out.String()
}

func isASCIILetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
