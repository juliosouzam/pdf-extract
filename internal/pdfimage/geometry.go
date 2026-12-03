package pdfimage

import (
	"errors"
	"image"
	"image/draw"
	"math"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

// Coordinates in the export plane are source pixels along each of the two
// transformed image axes. This keeps intrinsic resolution, including in a
// rotated or sheared placement whose displayed units are PDF points.
type placement struct {
	sourceWidth, sourceHeight  int
	width, height              int
	origin, step, axisU, axisV document.Point
	det                        float64
	visible                    []document.Point // convex footprint in output pixel coordinates
	full                       bool
}

func newPlacement(width, height int, m [6]float64, visible []document.Point) (placement, error) {
	p := placement{sourceWidth: width, sourceHeight: height}
	if width < 1 || height < 1 || width > maxAxis || height > maxAxis || int64(width)*int64(height) > maxPixels {
		return p, errors.New("PDF image dimensions exceed limits")
	}
	for _, v := range m {
		if !finite(v) {
			return p, errors.New("non-finite PDF image transform")
		}
	}
	if len(visible) > 256 || len(visible) > 0 && len(visible) < 3 {
		return p, errors.New("invalid PDF image clip")
	}
	lu, lv := math.Hypot(m[0], m[1]), math.Hypot(m[2], m[3])
	if lu <= 0 || lv <= 0 || !finite(lu) || !finite(lv) {
		return p, errors.New("invalid PDF image axes")
	}
	p.axisU = document.Point{X: m[0] / lu, Y: m[1] / lu}
	p.axisV = document.Point{X: m[2] / lv, Y: m[3] / lv}
	u, v := p.axisU, p.axisV
	p.det = u.X*v.Y - u.Y*v.X
	if math.Abs(p.det) < 1e-12 {
		return p, errors.New("singular PDF image transform")
	}
	if len(visible) == 0 {
		visible = []document.Point{{X: m[4], Y: m[5]}, {X: m[4] + m[0], Y: m[5] + m[1]}, {X: m[4] + m[0] + m[2], Y: m[5] + m[1] + m[3]}, {X: m[4] + m[2], Y: m[5] + m[3]}}
	}
	p.visible = make([]document.Point, len(visible))
	left, top, right, bottom := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for i, pt := range visible {
		x, y := pt.X-m[4], pt.Y-m[5]
		fu, fv := (v.Y*x-v.X*y)/p.det/lu, (-u.Y*x+u.X*y)/p.det/lv
		if !finite(fu) || !finite(fv) {
			return p, errors.New("unrepresentable PDF image clip")
		}
		sx, sy := min(1, max(0, fu))*float64(width), min(1, max(0, fv))*float64(height)
		q := document.Point{X: u.X*sx + v.X*sy, Y: u.Y*sx + v.Y*sy}
		p.visible[i] = q
		left, top, right, bottom = min(left, q.X), min(top, q.Y), max(right, q.X), max(bottom, q.Y)
	}
	w, h := right-left, bottom-top
	if !(w > 0 && h > 0) {
		return p, errors.New("empty PDF image clip")
	}
	p.width, p.height = max(1, int(math.Ceil(w-1e-10))), max(1, int(math.Ceil(h-1e-10)))
	if p.width > 2*maxAxis || p.height > 2*maxAxis || int64(p.width)*int64(p.height) > maxPixels {
		return p, errors.New("transformed PDF image exceeds pixel limit")
	}
	p.origin = document.Point{X: left, Y: top}
	p.step = document.Point{X: w / float64(p.width), Y: h / float64(p.height)}
	var twiceArea float64
	for i := range p.visible {
		pt := &p.visible[i]
		pt.X = (pt.X - left) / p.step.X
		pt.Y = (pt.Y - top) / p.step.Y
	}
	for i, pt := range p.visible {
		next := p.visible[(i+1)%len(p.visible)]
		twiceArea += pt.X*next.Y - next.X*pt.Y
	}
	// A convex footprint equal to the entire output rectangle needs no mask.
	rectArea := float64(p.width) * float64(p.height)
	if math.Abs(math.Abs(twiceArea)*.5-rectArea) < 1e-8 {
		p.visible = nil
	}
	p.full = p.visible == nil && u.X == 1 && u.Y == 0 && v.X == 0 && v.Y == 1 && left == 0 && top == 0 && w == float64(width) && h == float64(height)
	return p, nil
}

func (p placement) render(src image.Image) (image.Image, error) {
	if src == nil || src.Bounds().Dx() != p.sourceWidth || src.Bounds().Dy() != p.sourceHeight {
		return nil, errors.New("PDF image pixels disagree with placement")
	}
	if p.full {
		return src, nil
	}
	pixels, ok := src.(*image.NRGBA)
	if !ok {
		pixels = image.NewNRGBA(src.Bounds())
		draw.Draw(pixels, pixels.Bounds(), src, src.Bounds().Min, draw.Src)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, p.width, p.height))
	for y := range p.height {
		begin, end := p.row(y)
		qy := p.origin.Y + (float64(y)+.5)*p.step.Y
		for x := begin; x < end; x++ {
			qx := p.origin.X + (float64(x)+.5)*p.step.X
			sx := int(math.Floor((p.axisV.Y*qx - p.axisV.X*qy) / p.det))
			sy := int(math.Floor((-p.axisU.Y*qx + p.axisU.X*qy) / p.det))
			sx = min(p.sourceWidth-1, max(0, sx)) + pixels.Rect.Min.X
			sy = min(p.sourceHeight-1, max(0, sy)) + pixels.Rect.Min.Y
			off := pixels.PixOffset(sx, sy)
			copy(dst.Pix[y*dst.Stride+4*x:][:4], pixels.Pix[off:off+4])
		}
	}
	return dst, nil
}

// A convex clip has just one visible span at a scanline. Leave all bytes
// outside the span zero, including the colour under transparent pixels.
func (p placement) row(y int) (int, int) {
	if len(p.visible) == 0 {
		return 0, p.width
	}
	at := float64(y) + .5
	left, right := math.Inf(1), math.Inf(-1)
	prev := p.visible[len(p.visible)-1]
	for _, next := range p.visible {
		if (prev.Y > at) != (next.Y > at) {
			x := prev.X + (at-prev.Y)*(next.X-prev.X)/(next.Y-prev.Y)
			left, right = min(left, x), max(right, x)
		}
		prev = next
	}
	if !(left < right) {
		return 0, 0
	}
	return max(0, int(math.Ceil(left-.5))), min(p.width, int(math.Ceil(right-.5)))
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
