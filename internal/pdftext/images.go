package pdftext

import (
	"fmt"
	"math"

	"github.com/juliosouzam/pdf-extract/internal/document"
	"github.com/juliosouzam/pdf-extract/internal/pdfraw"
)

func (e *extractor) captureImage(stream *pdfraw.Stream, resources pdfraw.Dict) error {
	point := func(x, y float64) (float64, float64) {
		return e.pagePoint(e.state.ctm.point(x, y))
	}
	x, y := point(0, 1)
	rx, ry := point(1, 1)
	dx, dy := point(0, 0)
	u, v, a, b := rx-x, ry-y, dx-x, dy-y
	transform := [6]float64{u, v, a, b, x, y}
	polygon := clipImagePolygon([]document.Point{
		{X: x, Y: y},
		{X: rx, Y: ry},
		{X: dx + u, Y: dy + v},
		{X: dx, Y: dy},
	}, e.out.Width, e.out.Height)
	if e.state.clipInitialized && len(e.state.clip) > 0 {
		polygon = clipConvexPolygon(polygon, e.state.clip)
	}
	if e.state.clipInitialized && !e.state.clipUncertain && len(e.state.clip) == 0 {
		return nil
	}
	if len(polygon) == 0 {
		return nil
	}
	e.hasPaint = true
	if e.imageCount >= _maxImageOccurrences {
		return fmt.Errorf("PDF image occurrence limit exceeded (%d)", _maxImageOccurrences)
	}
	if e.state.clipUncertain {
		e.imageCount++
		id := fmt.Sprintf("p%d-image-%d", e.page.Number, e.imageCount)
		image := document.NewImage(id, "image/png", 0, 0, nil)
		image.Error = "PDF clipping path is not measurable"
		image.SourceOrder = e.imageCount
		e.out.GeometryIncomplete = true
		e.out.Partial = true
		e.warn(image.Error)
		e.out.Images = append(e.out.Images, image)
		return nil
	}
	painted := document.Box{
		X:      x + min(0, u) + min(0, a),
		Y:      y + min(0, v) + min(0, b),
		Width:  math.Abs(u) + math.Abs(a),
		Height: math.Abs(v) + math.Abs(b),
	}
	if !(painted.Width > 0 && painted.Height > 0) ||
		math.IsNaN(painted.X) || math.IsNaN(painted.Y) ||
		math.IsInf(painted.Width, 0) || math.IsInf(painted.Height, 0) {
		e.out.GeometryIncomplete = true
		e.out.Partial = true
		e.warn("imagem PDF com geometria inválida não pôde ser exposta")
		return nil
	}
	e.imageCount++
	id := fmt.Sprintf("p%d-image-%d", e.page.Number, e.imageCount)
	image := e.imageExporter.Image(stream, resources, id, transform, polygon)
	image.Polygon = polygon
	image.SourceOrder = e.imageCount
	box := polygonBounds(polygon)
	image.Bounds = &box
	e.out.Images = append(e.out.Images, image)
	return nil
}

func pointInPage(e *extractor, transform matrix, x, y float64) document.Point {
	px, py := transform.point(x, y)
	dx, dy := e.pagePoint(px, py)
	return document.Point{X: dx, Y: dy}
}

func polygonBounds(polygon []document.Point) document.Box {
	if len(polygon) == 0 {
		return document.Box{}
	}
	left, top := polygon[0].X, polygon[0].Y
	right, bottom := left, top
	for _, point := range polygon[1:] {
		left, top = min(left, point.X), min(top, point.Y)
		right, bottom = max(right, point.X), max(bottom, point.Y)
	}
	return document.Box{X: left, Y: top, Width: right - left, Height: bottom - top}
}

func clipImagePolygon(input []document.Point, width, height float64) []document.Point {
	polygon := input
	for _, edge := range []struct {
		inside    func(document.Point) bool
		intersect func(document.Point, document.Point) document.Point
	}{
		{func(p document.Point) bool { return p.X >= 0 }, func(a, b document.Point) document.Point { return clipVertical(a, b, 0) }},
		{func(p document.Point) bool { return p.X <= width }, func(a, b document.Point) document.Point { return clipVertical(a, b, width) }},
		{func(p document.Point) bool { return p.Y >= 0 }, func(a, b document.Point) document.Point { return clipHorizontal(a, b, 0) }},
		{func(p document.Point) bool { return p.Y <= height }, func(a, b document.Point) document.Point { return clipHorizontal(a, b, height) }},
	} {
		if len(polygon) == 0 {
			break
		}
		var clipped []document.Point
		previous := polygon[len(polygon)-1]
		previousInside := edge.inside(previous)
		for _, current := range polygon {
			currentInside := edge.inside(current)
			switch {
			case currentInside && previousInside:
				clipped = append(clipped, current)
			case currentInside:
				clipped = append(clipped, edge.intersect(previous, current), current)
			case previousInside:
				clipped = append(clipped, edge.intersect(previous, current))
			}
			previous, previousInside = current, currentInside
		}
		polygon = clipped
	}
	return polygon
}

func clipVertical(a, b document.Point, x float64) document.Point {
	denom := b.X - a.X
	if denom == 0 {
		return document.Point{X: x, Y: a.Y}
	}
	t := (x - a.X) / denom
	return document.Point{X: x, Y: a.Y + t*(b.Y-a.Y)}
}

func clipHorizontal(a, b document.Point, y float64) document.Point {
	denom := b.Y - a.Y
	if denom == 0 {
		return document.Point{X: a.X, Y: y}
	}
	t := (y - a.Y) / denom
	return document.Point{X: a.X + t*(b.X-a.X), Y: y}
}

func clipConvexPolygon(subject, clip []document.Point) []document.Point {
	return clipWithBuffers(subject, clip, nil, nil)
}

func clipWithBuffers(subject, clip, output, other []document.Point) []document.Point {
	if len(subject) == 0 || len(clip) < 3 {
		return nil
	}
	orientation := 1.0
	if polygonSignedArea(clip) < 0 {
		orientation = -1
	}
	polygon := subject
	for i, edgeStart := range clip {
		edgeEnd := clip[(i+1)%len(clip)]
		inside := func(point document.Point) bool {
			return orientation*cross(edgeStart, edgeEnd, point) >= -1e-9
		}
		intersect := func(a, b document.Point) document.Point {
			rx, ry := b.X-a.X, b.Y-a.Y
			sx, sy := edgeEnd.X-edgeStart.X, edgeEnd.Y-edgeStart.Y
			denom := rx*sy - ry*sx
			if denom == 0 {
				return a
			}
			qx, qy := edgeStart.X-a.X, edgeStart.Y-a.Y
			t := (qx*sy - qy*sx) / denom
			return document.Point{X: a.X + t*(b.X-a.X), Y: a.Y + t*(b.Y-a.Y)}
		}
		clipped := output[:0]
		previous := polygon[len(polygon)-1]
		previousInside := inside(previous)
		for _, current := range polygon {
			currentInside := inside(current)
			switch {
			case currentInside && previousInside:
				clipped = append(clipped, current)
			case currentInside:
				clipped = append(clipped, intersect(previous, current), current)
			case previousInside:
				clipped = append(clipped, intersect(previous, current))
			}
			previous, previousInside = current, currentInside
		}
		polygon = clipped
		output, other = other, clipped
		if len(polygon) == 0 {
			return nil
		}
	}
	return polygon
}

func polygonSignedArea(polygon []document.Point) float64 {
	area := 0.0
	for i, point := range polygon {
		next := polygon[(i+1)%len(polygon)]
		area += point.X*next.Y - next.X*point.Y
	}
	return area / 2
}

func cross(a, b, point document.Point) float64 {
	return (b.X-a.X)*(point.Y-a.Y) - (b.Y-a.Y)*(point.X-a.X)
}
