package pdftext

import (
	"math"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

// PDF permits closed line paths as well as re for rectangular clipping.
// Keep a bounded convex contour; compound/curved paths remain explicitly
// unknown. A moveto alone paints nothing, even after a closed contour.
type drawingPath struct {
	points      []document.Point
	start       document.Point
	pendingMove bool
	complex     bool
}

func (p *drawingPath) reset() {
	*p = drawingPath{points: p.points[:0]}
}
func (p *drawingPath) moveTo(pt document.Point) {
	p.start = pt
	p.pendingMove = true
}
func (p *drawingPath) close() { p.pendingMove = true }

func (p *drawingPath) lineTo(pt document.Point) {
	if p.complex {
		return
	}
	if p.pendingMove {
		if len(p.points) > 0 {
			p.complex = true
			return
		}
		p.points = append(p.points, p.start)
		p.pendingMove = false
	}
	if len(p.points) == 0 || p.points[len(p.points)-1] != pt {
		if len(p.points) >= 256 {
			p.complex = true
			return
		}
		p.points = append(p.points, pt)
	}
}
func (p *drawingPath) curveTo(pt document.Point) { p.complex = true; p.start = pt }
func (p *drawingPath) hasSegments() bool         { return len(p.points) > 1 || p.complex }

func (e *extractor) applyPendingClip() {
	// Intersection with an already empty clip is empty for every path.
	if e.state.clipInitialized && !e.state.clipUncertain && len(e.state.clip) == 0 {
		return
	}
	points := e.path.points
	if len(points) > 1 && points[len(points)-1] == points[0] {
		points = points[:len(points)-1]
	}
	if e.path.complex || !convexPath(points) {
		e.state.clipInitialized = true
		e.state.clipUncertain = true
		e.cacheClipRect()
		return
	}
	var clipped []document.Point
	if len(points) >= 3 && polygonSignedArea(points) != 0 {
		clipped = clipImagePolygon(points, e.out.Width, e.out.Height)
		if len(e.state.clip) > 0 {
			clipped = clipConvexPolygon(clipped, e.state.clip)
		}
	}
	e.state.clip = clipped
	e.state.clipInitialized = true
	if len(clipped) == 0 {
		e.state.clipUncertain = false
	}
	e.cacheClipRect()
}

// Keep the original extrema instead of recomputing max = min + width.
type clipRectangle struct {
	left, top, right, bottom float64
	known                    bool
}

func (e *extractor) cacheClipRect() {
	e.state.rectClip = clipRectangle{}
	p := e.state.clip
	if e.state.clipUncertain || len(p) != 4 {
		return
	}
	a, b, c, d := p[0], p[1], p[2], p[3]
	horizontal := a.Y == b.Y && b.X == c.X && c.Y == d.Y && d.X == a.X
	vertical := a.X == b.X && b.Y == c.Y && c.X == d.X && d.Y == a.Y
	if !horizontal && !vertical || a.X == c.X || a.Y == c.Y {
		return
	}
	// If coordinate cancellation makes the orientation indeterminate,
	// defer to precisely the same polygon calculation as image clipping.
	area, turn := polygonSignedArea(p), cross(a, b, c)
	if !(area > 0 && turn > 0 || area < 0 && turn < 0) {
		return
	}
	e.state.rectClip = clipRectangle{left: min(a.X, c.X), top: min(a.Y, c.Y), right: max(a.X, c.X), bottom: max(a.Y, c.Y), known: true}
}

func (e *extractor) glyphOutsideClip(xmin, ymin, xmax, ymax float64) bool {
	s := &e.state
	if !s.clipInitialized || s.clipUncertain {
		return false
	}
	if len(s.clip) == 0 {
		return true
	}
	r := s.rectClip
	if r.known && xmin > r.left && ymin > r.top && xmax < r.right && ymax < r.bottom {
		return false
	}
	corners := [4]document.Point{{X: xmin, Y: ymin}, {X: xmax, Y: ymin}, {X: xmax, Y: ymax}, {X: xmin, Y: ymax}}
	// Border contacts, tiny edges and non-rectangular clips keep the
	// original half-plane tolerance. Scratch belongs to this extractor;
	// image occurrences and the saved graphics state never reference it.
	return len(clipWithBuffers(corners[:], s.clip, e.clipWork[0][:0], e.clipWork[1][:0])) == 0
}

// Every vertex of a convex contour lies on the same side of each edge.
// This also rejects self-crossing contours with consistent local turns.
func convexPath(points []document.Point) bool {
	if len(points) < 3 {
		return true
	}
	sign := 0
	for i, a := range points {
		b := points[(i+1)%len(points)]
		for _, q := range points {
			if q == a || q == b {
				continue
			}
			left, right := (b.X-a.X)*(q.Y-a.Y), (b.Y-a.Y)*(q.X-a.X)
			cross := left - right
			if math.IsNaN(cross) || math.IsInf(cross, 0) {
				return false
			}
			if math.Abs(cross) <= 1e-14*(math.Abs(left)+math.Abs(right)) {
				continue
			}
			current := 1
			if cross < 0 {
				current = -1
			}
			if sign != 0 && sign != current {
				return false
			}
			sign = current
		}
	}
	return true
}
