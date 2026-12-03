// Package pageclass determines OCR needs from native text and page geometry.
package pageclass

import (
	"math"
	"strings"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

type Result struct {
	Type         string
	OCRStatus    string
	TextAreaPct  *float64
	ImageAreaPct *float64
	Reason       string
}

// Classifier reuses bounded geometry scratch for one document. A classifier
// must not be shared by concurrent callers.
type Classifier struct {
	text  geometry
	image geometry
	area  areaScratch
}

// Classify gives image coverage above 90% priority over a searchable text
// layer. Only a confirmed mapping failure overrides the resulting OCR status.
func Classify(page *document.Page) Result {
	var classifier Classifier
	return classifier.Classify(page)
}

// Classify classifies one page using this classifier's reusable scratch.
func (classifier *Classifier) Classify(page *document.Page) Result {
	classifier.reset()
	if page.Pagination == "raster" {
		text, img := 0.0, 100.0
		return Result{Type: "scanned", OCRStatus: "required", TextAreaPct: &text, ImageAreaPct: &img, Reason: "imagem avulsa"}
	}
	logical := strings.HasPrefix(page.Pagination, "docx_")
	text := &classifier.text
	if !logical {
		if len(page.Spans) > maxScratchRectangles {
			text = &geometry{rects: make([]rect, 0, len(page.Spans))}
		} else if cap(text.rects) < len(page.Spans) {
			text.rects = make([]rect, 0, len(page.Spans))
		}
	}
	readable, unmapped := false, page.UnmappedText
	for _, span := range page.Spans {
		if span.Unmapped {
			unmapped = true
			continue
		}
		if strings.TrimSpace(span.Text) == "" {
			continue
		}
		readable = true
		if !logical {
			text.addBox(span.Box)
		}
	}
	hasImages := len(page.Images) > 0
	r := Result{OCRStatus: "none"}
	if !logical && !page.GeometryIncomplete && validPageSize(page.Width, page.Height) {
		r.TextAreaPct = classifier.percent(*text, page.Width, page.Height)
		image := &classifier.image
		if len(page.Images) > maxScratchRectangles {
			image = &geometry{}
		}
		imageGeometryInto(image, page.Images)
		r.ImageAreaPct = classifier.percent(*image, page.Width, page.Height)
	}
	switch {
	case hasImages && !readable:
		r.Type, r.OCRStatus, r.Reason = "scanned", "required", "página contém imagens sem texto nativo legível"
	case r.ImageAreaPct != nil && *r.ImageAreaPct > 90:
		r.Type, r.OCRStatus, r.Reason = "scanned", "required", "imagens ocupam mais de 90% da página"
	case logical && hasImages && readable:
		r.Type, r.OCRStatus, r.Reason = "mixed", "review", "texto e imagens no fluxo do DOCX"
	case !hasImages && (readable || unmapped):
		r.Type = "Text"
		if !logical && r.TextAreaPct == nil {
			r.OCRStatus, r.Reason = "review", "geometria do conteúdo indeterminada"
		}
	case hasImages && r.ImageAreaPct != nil && (*r.ImageAreaPct <= 30 || r.TextAreaPct != nil && *r.TextAreaPct >= 90):
		r.Type = "Text"
	case hasImages:
		r.Type, r.OCRStatus, r.Reason = "mixed", "review", "áreas de imagem para revisão"
		if r.ImageAreaPct == nil {
			r.Reason = "cobertura de imagem indeterminada"
		}
	case page.HasGraphics || page.GeometryIncomplete || page.Partial:
		r.OCRStatus, r.Reason = "review", "conteúdo sem texto ou geometria recuperável"
	}
	if unmapped {
		r.OCRStatus, r.Reason = "required", "texto nativo contém glifos sem mapeamento"
	}
	return r
}

func (classifier *Classifier) reset() {
	classifier.text.rects = classifier.text.rects[:0]
	classifier.text.polygons = classifier.text.polygons[:0]
	classifier.text.bad = false
	classifier.image.rects = classifier.image.rects[:0]
	clear(classifier.image.polygons) // Drop references to the previous page's footprints.
	classifier.image.polygons = classifier.image.polygons[:0]
	classifier.image.bad = false
}

func (classifier *Classifier) percent(g geometry, width, height float64) *float64 {
	if g.bad {
		return nil
	}
	area, known := geometryAreaScratch(g, width, height, &classifier.area)
	if !known || math.IsNaN(area) || math.IsInf(area, 0) {
		return nil
	}
	value := min(100, max(0, area/(width*height)*100))
	return &value
}

func (g *geometry) addBox(box document.Box) {
	r := rect{x0: box.X, y0: box.Y, x1: box.X + box.Width, y1: box.Y + box.Height}
	if !(r.x1 > r.x0 && r.y1 > r.y0) || math.IsInf(r.x0, 0) || math.IsInf(r.x1, 0) || math.IsInf(r.y0, 0) || math.IsInf(r.y1, 0) {
		g.bad = true
		return
	}
	g.rects = append(g.rects, r)
}

func imageGeometryInto(g *geometry, images []document.Image) {
	for _, img := range images {
		if len(img.Polygon) == 0 && img.Bounds != nil {
			g.addBox(*img.Bounds)
			continue
		}
		points := img.Polygon
		if len(points) < 3 || len(points) > maxPolygonPieces {
			g.bad = true
			break
		}
		x0, y0, x1, y1 := points[0].X, points[0].Y, points[0].X, points[0].Y
		orthogonal := true
		for j, p := range points {
			q := points[(j+1)%len(points)]
			if p.X != q.X && p.Y != q.Y {
				orthogonal = false
			}
			x0, y0, x1, y1 = min(x0, p.X), min(y0, p.Y), max(x1, p.X), max(y1, p.Y)
			if math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsInf(p.X, 0) || math.IsInf(p.Y, 0) {
				g.bad = true
				break
			}
		}
		if g.bad {
			break
		}
		// Footprints are convex: an orthogonal footprint is rectangular.
		if orthogonal {
			g.addBox(document.Box{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0})
			continue
		}
		g.polygons = append(g.polygons, points)
	}
}
