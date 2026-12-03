package pageclass

import (
	"cmp"
	"math"
	"slices"
	"sort"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

const (
	maxPolygonPieces     = 256
	maxScratchRectangles = 100_000
	geometryEpsilon      = 1e-9
)

func validPageSize(w, h float64) bool { return w > 0 && h > 0 && !math.IsInf(w*h, 0) && w*h > 0 }

type polygon []document.Point

type rect struct {
	x0, y0, x1, y1 float64
}

type geometry struct {
	rects    []rect
	polygons []polygon
	bad      bool
}

func geometryAreaScratch(value geometry, width, height float64, scratch *areaScratch) (float64, bool) {
	if len(value.polygons) == 0 {
		// Oversize pages still get the exact union; only retention between
		// calls is bounded.
		if len(value.rects) > maxScratchRectangles {
			scratch = &areaScratch{}
		}
		return unionRectAreaScratch(value.rects, width, height, scratch), validPageSize(width, height) && !value.bad
	}
	if len(value.polygons)+len(value.rects) > maxPolygonPieces || value.bad {
		return 0, false
	}
	shapes := make([]polygon, 0, len(value.polygons)+len(value.rects))
	for _, r := range value.rects {
		shapes = append(shapes, polygon{
			{X: r.x0, Y: r.y0}, {X: r.x1, Y: r.y0},
			{X: r.x1, Y: r.y1}, {X: r.x0, Y: r.y1},
		})
	}
	shapes = append(shapes, value.polygons...)
	return unionPolygonArea(shapes, width, height)
}

func unionPolygonArea(shapes []polygon, width, height float64) (float64, bool) {
	if len(shapes) == 0 || !validPageSize(width, height) {
		return 0, validPageSize(width, height)
	}
	clipped := make([]polygon, 0, len(shapes))
	for _, shape := range shapes {
		shape = clipPolygon(shape, width, height)
		if len(shape) >= 3 && math.Abs(signedArea(shape)) > geometryEpsilon {
			clipped = append(clipped, shape)
		}
	}
	if len(clipped) == 0 {
		return 0, true
	}
	if len(clipped) > maxPolygonPieces {
		return 0, false
	}
	xs := make([]float64, 0, len(clipped)*4)
	edges := 0
	for _, shape := range clipped {
		edges += len(shape)
		for _, point := range shape {
			xs = append(xs, point.X)
		}
	}
	if edges > maxPolygonPieces {
		return 0, false
	}
	for i, first := range clipped {
		for _, second := range clipped[i+1:] {
			for j := range first {
				a, b := first[j], first[(j+1)%len(first)]
				for k := range second {
					c, d := second[k], second[(k+1)%len(second)]
					if x, ok := segmentIntersectionX(a, b, c, d); ok {
						xs = append(xs, x)
					}
				}
			}
		}
	}
	sort.Float64s(xs)
	xs = uniqueCoordinates(xs)
	area := 0.0
	for i := 0; i+1 < len(xs); i++ {
		a, b := xs[i], xs[i+1]
		if b-a <= geometryEpsilon {
			continue
		}
		span := b - a
		// Between consecutive vertex/intersection coordinates the total
		// covered height is linear, so the midpoint integral is exact.
		area += unionYLength(clipped, a+span/2) * span
	}
	return math.Min(width*height, math.Max(0, area)), true
}

type rectEvent struct {
	x, y0, y1 float64
	delta     int
}

type areaScratch struct {
	events []rectEvent
	ys     []float64
	cover  []int
	length []float64
}

func unionRectAreaScratch(rects []rect, width, height float64, scratch *areaScratch) float64 {
	if len(rects) == 0 || !validPageSize(width, height) {
		return 0
	}
	// Every rectangle contributes at most two x events. For adjoining
	// glyphs with the exact same vertical interval, only the exterior
	// edges change the covered length. Interior x coordinates still
	// partition the integral to preserve its floating-point additions.
	scratch.events = slices.Grow(scratch.events[:0], 2*len(rects))
	scratch.ys = slices.Grow(scratch.ys[:0], 2*len(rects))
	var pending rect
	flush := func() {
		scratch.events = append(scratch.events,
			rectEvent{x: pending.x0, y0: pending.y0, y1: pending.y1, delta: 1},
			rectEvent{x: pending.x1, y0: pending.y0, y1: pending.y1, delta: -1})
		scratch.ys = append(scratch.ys, pending.y0, pending.y1)
	}
	for _, r := range rects {
		r.x0, r.x1 = math.Max(0, r.x0), math.Min(width, r.x1)
		r.y0, r.y1 = math.Max(0, r.y0), math.Min(height, r.y1)
		if r.x1-r.x0 <= geometryEpsilon || r.y1-r.y0 <= geometryEpsilon {
			continue
		}
		if pending.y1 == pending.y0 {
			pending = r
			continue
		}
		if pending.y0 != r.y0 || pending.y1 != r.y1 || r.x0 > pending.x1 || r.x1 < pending.x0 {
			flush()
			pending = r
			continue
		}
		// Only these two endpoints can become interior sample positions.
		x0, x1 := max(pending.x0, r.x0), min(pending.x1, r.x1)
		left, right := min(pending.x0, r.x0), max(pending.x1, r.x1)
		if x0 != left && x0 != right {
			scratch.events = append(scratch.events, rectEvent{x: x0})
		}
		if x1 != x0 && x1 != left && x1 != right {
			scratch.events = append(scratch.events, rectEvent{x: x1})
		}
		pending.x0, pending.x1 = left, right
	}
	if pending.y0 != pending.y1 {
		flush()
	}
	events, ys := scratch.events, scratch.ys
	if len(events) == 0 {
		return 0
	}
	slices.Sort(ys)
	ys = slices.Compact(ys)
	slices.SortFunc(events, func(a, b rectEvent) int { return cmp.Compare(a.x, b.x) })
	if cap(scratch.cover) < len(ys)*4 {
		scratch.cover = make([]int, len(ys)*4)
	} else {
		scratch.cover = scratch.cover[:len(ys)*4]
		clear(scratch.cover)
	}
	if cap(scratch.length) < len(ys)*4 {
		scratch.length = make([]float64, len(ys)*4)
	} else {
		scratch.length = scratch.length[:len(ys)*4]
		clear(scratch.length)
	}
	tree := segmentTree{cover: scratch.cover, length: scratch.length, ys: ys}
	area := 0.0
	previousX := events[0].x
	for i := 0; i < len(events); {
		x := events[i].x
		area += tree.length[1] * (x - previousX)
		for i < len(events) && events[i].x == x {
			event := events[i]
			i++
			if event.delta == 0 {
				continue
			}
			start, _ := slices.BinarySearch(ys, event.y0)
			end, _ := slices.BinarySearch(ys, event.y1)
			tree.update(1, 0, len(ys)-1, start, end, event.delta)
		}
		previousX = x
	}
	return math.Min(width*height, math.Max(0, area))
}

type segmentTree struct {
	cover  []int
	length []float64
	ys     []float64
}

func (tree *segmentTree) update(node, left, right, queryLeft, queryRight, delta int) {
	if queryLeft >= right || queryRight <= left {
		return
	}
	if queryLeft <= left && right <= queryRight {
		tree.cover[node] += delta
		tree.pull(node, left, right)
		return
	}
	middle := (left + right) / 2
	tree.update(node*2, left, middle, queryLeft, queryRight, delta)
	tree.update(node*2+1, middle, right, queryLeft, queryRight, delta)
	tree.pull(node, left, right)
}

func (tree *segmentTree) pull(node, left, right int) {
	if tree.cover[node] > 0 {
		tree.length[node] = tree.ys[right] - tree.ys[left]
		return
	}
	if right-left == 1 {
		tree.length[node] = 0
		return
	}
	tree.length[node] = tree.length[node*2] + tree.length[node*2+1]
}

func unionYLength(shapes []polygon, x float64) float64 {
	intervals := make([][2]float64, 0, len(shapes)*2)
	for _, shape := range shapes {
		ys := make([]float64, 0, len(shape))
		for i, a := range shape {
			b := shape[(i+1)%len(shape)]
			if math.Abs(a.X-b.X) <= geometryEpsilon {
				continue
			}
			lo, hi := math.Min(a.X, b.X), math.Max(a.X, b.X)
			if x < lo || x >= hi {
				continue
			}
			t := (x - a.X) / (b.X - a.X)
			ys = append(ys, a.Y+t*(b.Y-a.Y))
		}
		sort.Float64s(ys)
		for i := 0; i+1 < len(ys); i += 2 {
			if ys[i+1]-ys[i] > geometryEpsilon {
				intervals = append(intervals, [2]float64{ys[i], ys[i+1]})
			}
		}
	}
	if len(intervals) == 0 {
		return 0
	}
	sort.Slice(intervals, func(i, j int) bool {
		if intervals[i][0] == intervals[j][0] {
			return intervals[i][1] < intervals[j][1]
		}
		return intervals[i][0] < intervals[j][0]
	})
	length := 0.0
	start, end := intervals[0][0], intervals[0][1]
	for _, interval := range intervals[1:] {
		if interval[0] > end+geometryEpsilon {
			length += end - start
			start, end = interval[0], interval[1]
		} else if interval[1] > end {
			end = interval[1]
		}
	}
	return length + end - start
}

func segmentIntersectionX(a, b, c, d document.Point) (float64, bool) {
	rX, rY := b.X-a.X, b.Y-a.Y
	sX, sY := d.X-c.X, d.Y-c.Y
	denominator := rX*sY - rY*sX
	if math.Abs(denominator) <= geometryEpsilon {
		return 0, false
	}
	qX, qY := c.X-a.X, c.Y-a.Y
	t := (qX*sY - qY*sX) / denominator
	u := (qX*rY - qY*rX) / denominator
	if t < -geometryEpsilon || t > 1+geometryEpsilon ||
		u < -geometryEpsilon || u > 1+geometryEpsilon {
		return 0, false
	}
	return a.X + t*rX, true
}

func clipPolygon(shape polygon, width, height float64) polygon {
	shape = clipAgainst(shape, func(point document.Point) bool { return point.X >= 0 }, func(a, b document.Point) document.Point {
		return intersectVertical(a, b, 0)
	})
	shape = clipAgainst(shape, func(point document.Point) bool { return point.X <= width }, func(a, b document.Point) document.Point {
		return intersectVertical(a, b, width)
	})
	shape = clipAgainst(shape, func(point document.Point) bool { return point.Y >= 0 }, func(a, b document.Point) document.Point {
		return intersectHorizontal(a, b, 0)
	})
	shape = clipAgainst(shape, func(point document.Point) bool { return point.Y <= height }, func(a, b document.Point) document.Point {
		return intersectHorizontal(a, b, height)
	})
	return shape
}

func clipAgainst(shape polygon, inside func(document.Point) bool, intersection func(document.Point, document.Point) document.Point) polygon {
	if len(shape) == 0 {
		return nil
	}
	out := make(polygon, 0, len(shape)+2)
	previous := shape[len(shape)-1]
	previousInside := inside(previous)
	for _, current := range shape {
		currentInside := inside(current)
		switch {
		case currentInside && previousInside:
			out = append(out, current)
		case currentInside:
			out = append(out, intersection(previous, current), current)
		case previousInside:
			out = append(out, intersection(previous, current))
		}
		previous, previousInside = current, currentInside
	}
	return out
}

func intersectVertical(a, b document.Point, x float64) document.Point {
	if math.Abs(b.X-a.X) <= geometryEpsilon {
		return document.Point{X: x, Y: a.Y}
	}
	t := (x - a.X) / (b.X - a.X)
	return document.Point{X: x, Y: a.Y + t*(b.Y-a.Y)}
}

func intersectHorizontal(a, b document.Point, y float64) document.Point {
	if math.Abs(b.Y-a.Y) <= geometryEpsilon {
		return document.Point{X: a.X, Y: y}
	}
	t := (y - a.Y) / (b.Y - a.Y)
	return document.Point{X: a.X + t*(b.X-a.X), Y: y}
}

func signedArea(shape polygon) float64 {
	area := 0.0
	for i, a := range shape {
		b := shape[(i+1)%len(shape)]
		area += a.X*b.Y - b.X*a.Y
	}
	return area / 2
}

func uniqueCoordinates(values []float64) []float64 {
	if len(values) == 0 {
		return nil
	}
	out := values[:1]
	for _, value := range values[1:] {
		if math.Abs(value-out[len(out)-1]) > geometryEpsilon {
			out = append(out, value)
		}
	}
	return out
}
