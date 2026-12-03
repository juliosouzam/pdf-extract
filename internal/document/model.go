// Package document defines the intermediate representation shared by native PDF
// extraction, layout reconstruction and output renderers. Coordinates are PDF
// points (1/72 inch), relative to the displayed page's top-left corner.
package document

type Box struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type Span struct {
	Unmapped bool    `json:"unmapped,omitempty"`
	ID       string  `json:"id"`
	Text     string  `json:"text"`
	Box      Box     `json:"box"`
	Font     string  `json:"font"`
	FontSize float64 `json:"font_size"`
	Baseline float64 `json:"baseline"`
	Angle    float64 `json:"angle,omitempty"`
	Bold     bool    `json:"bold,omitempty"`
	Italic   bool    `json:"italic,omitempty"`
	Order    int     `json:"source_order"`
	MCID     int     `json:"mcid"`
	Source   string  `json:"source,omitempty"`
	Tag      string  `json:"tag,omitempty"`
}

type Inline struct {
	Text   string `json:"text"`
	Bold   bool   `json:"bold,omitempty"`
	Italic bool   `json:"italic,omitempty"`
	URL    string `json:"url,omitempty"`
}

type ListItem struct {
	Text    string   `json:"text"`
	Inlines []Inline `json:"inlines,omitempty"`
	Marker  string   `json:"marker"`
	Depth   int      `json:"depth"`
	Box     Box      `json:"box"`
	SpanIDs []string `json:"span_ids"`
}

type Cell struct {
	Text    string   `json:"text"`
	Inlines []Inline `json:"inlines,omitempty"`
	Box     Box      `json:"box"`
	SpanIDs []string `json:"span_ids"`
}

type Block struct {
	Type    string     `json:"type"`
	Level   int        `json:"level,omitempty"`
	Text    string     `json:"text,omitempty"`
	Inlines []Inline   `json:"inlines,omitempty"`
	Items   []ListItem `json:"items,omitempty"`
	Rows    [][]Cell   `json:"rows,omitempty"`
	Box     Box        `json:"box"`
	SpanIDs []string   `json:"span_ids,omitempty"`
	Method  string     `json:"method"`
}

// Page carries native extraction and geometry into the layout and classification stages.
type Page struct {
	Number             int
	Width, Height      float64
	Rotation           int
	Pagination         string
	Spans              []Span
	Blocks             []Block
	Images             []Image
	Warnings           []string
	BlankNative        bool
	Partial            bool
	GeometryIncomplete bool
	UnmappedText       bool
	HasGraphics        bool
}

type Document struct {
	Source        string   `json:"source"`
	FormatVersion string   `json:"format_version"`
	Pages         []Page   `json:"pages"`
	Warnings      []string `json:"warnings,omitempty"`
}
