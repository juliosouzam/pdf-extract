package pageclass

import (
	"math"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/document"
)

func sameResult(left, right Result) bool {
	if left.Type != right.Type || left.OCRStatus != right.OCRStatus || left.Reason != right.Reason {
		return false
	}
	return equalFloatPtr(left.TextAreaPct, right.TextAreaPct) &&
		equalFloatPtr(left.ImageAreaPct, right.ImageAreaPct)
}

func equalFloatPtr(left, right *float64) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func deref(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}

func TestClassifyTextOnlyPage(t *testing.T) {
	page := document.Page{
		Width: 100, Height: 100,
		Spans:      []document.Span{{Text: "texto", Box: document.Box{X: 0, Y: 0, Width: 20, Height: 20}}},
		Pagination: "pdf",
	}
	got := Classify(&page)
	if got.Type != "Text" || got.OCRStatus != "none" {
		t.Fatalf("classification = %+v", got)
	}
	if got.TextAreaPct == nil || math.Abs(*got.TextAreaPct-4) > 1e-9 {
		t.Fatalf("text coverage = %v", *got.TextAreaPct)
	}
	if got.ImageAreaPct == nil || *got.ImageAreaPct != 0 {
		t.Fatalf("image coverage = %v", *got.ImageAreaPct)
	}
}

func TestClassifyImageOnlyPageRegardlessOfMargins(t *testing.T) {
	page := document.Page{
		Width: 100, Height: 100,
		Images:     []document.Image{{ID: "image-1", Bounds: &document.Box{X: 45, Y: 45, Width: 10, Height: 10}}},
		Pagination: "pdf",
	}
	got := Classify(&page)
	if got.Type != "scanned" || got.OCRStatus != "required" {
		t.Fatalf("classification = %+v", got)
	}
	if got.ImageAreaPct == nil || math.Abs(*got.ImageAreaPct-1) > 1e-9 {
		t.Fatalf("image coverage = %v", got.ImageAreaPct)
	}
}

func TestClassifyImageThresholds(t *testing.T) {
	tests := []struct {
		name, typ, status string
		imageWidth        float64
	}{
		{name: "just below thirty", typ: "Text", status: "none", imageWidth: 30 - 1e-10},
		{name: "thirty", typ: "Text", status: "none", imageWidth: 30},
		{name: "just above thirty", typ: "mixed", status: "review", imageWidth: 30 + 1e-10},
		{name: "between", typ: "mixed", status: "review", imageWidth: 40},
		{name: "just below ninety", typ: "mixed", status: "review", imageWidth: 90 - 1e-10},
		{name: "ninety", typ: "mixed", status: "review", imageWidth: 90},
		{name: "just above ninety", typ: "scanned", status: "required", imageWidth: 90 + 1e-10},
		{name: "above ninety", typ: "scanned", status: "required", imageWidth: 91},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			page := document.Page{
				Width: 100, Height: 100,
				Spans:      []document.Span{{Text: "texto", Box: document.Box{X: 0, Y: 0, Width: 50, Height: 100}}},
				Images:     []document.Image{{ID: "image-1", Bounds: &document.Box{X: 0, Y: 0, Width: test.imageWidth, Height: 100}}},
				Pagination: "pdf",
			}
			got := Classify(&page)
			if got.Type != test.typ || got.OCRStatus != test.status {
				t.Fatalf("classification = type=%s status=%s text=%v image=%v", got.Type, got.OCRStatus, deref(got.TextAreaPct), deref(got.ImageAreaPct))
			}
		})
	}
}

func TestImageUnionDoesNotDoubleCountOverlap(t *testing.T) {
	page := document.Page{
		Width: 100, Height: 100,
		Images: []document.Image{
			{ID: "a", Bounds: &document.Box{X: 0, Y: 0, Width: 60, Height: 100}},
			{ID: "b", Bounds: &document.Box{X: 40, Y: 0, Width: 60, Height: 100}},
		},
		Pagination: "pdf",
	}
	got := Classify(&page)
	if got.ImageAreaPct == nil || math.Abs(*got.ImageAreaPct-100) > 1e-6 {
		t.Fatalf("image coverage = %v", *got.ImageAreaPct)
	}
	if got.Type != "scanned" || got.OCRStatus != "required" {
		t.Fatalf("classification = type=%s status=%s text=%v image=%v", got.Type, got.OCRStatus, deref(got.TextAreaPct), deref(got.ImageAreaPct))
	}
}

func TestRectangleCoalescingDoesNotFillGaps(t *testing.T) {
	page := document.Page{
		Width: 100, Height: 100, Pagination: "pdf",
		Images: []document.Image{
			{ID: "a", Bounds: &document.Box{X: 0, Y: 0, Width: 20, Height: 100}},
			{ID: "b", Bounds: &document.Box{X: 30, Y: 0, Width: 20, Height: 100}},
		},
	}
	got := Classify(&page)
	if got.ImageAreaPct == nil || *got.ImageAreaPct != 40 {
		t.Fatalf("image coverage = %v", deref(got.ImageAreaPct))
	}
}

func TestRectangleCoalescingPreservesLegacyFloat64Bits(t *testing.T) {
	tests := []struct {
		name  string
		rects []rect
		want  float64
	}{
		{
			name: "clipped overlapping rectangles and separate row",
			rects: []rect{
				{x0: -0.375, y0: 0.125, x1: 2.875, y1: 4.625},
				{x0: 1.125, y0: 0.125, x1: 3.875, y1: 4.625},
				{x0: 3.875, y0: 0.125, x1: 5.125, y1: 4.625},
				{x0: 0.75, y0: 5.375, x1: 2.25, y1: 8.875},
			},
			want: 5.125*4.5 + 1.5*3.5,
		},
		{
			name: "adjoining rectangles in reverse order",
			rects: []rect{
				{x0: 2, y0: 0, x1: 3, y1: 1},
				{x0: 1, y0: 0, x1: 2, y1: 1},
			},
			want: 2,
		},
		{
			name: "gap smaller than geometry epsilon",
			rects: []rect{
				{x0: 0, y0: 0, x1: 1, y1: 1},
				{x0: 1 + 1e-10, y0: 0, x1: 2, y1: 1},
			},
			want: 1.9999999999,
		},
		{
			name: "individual strip narrower than geometry epsilon",
			rects: []rect{
				{x0: 0, y0: 0, x1: 1, y1: 1},
				{x0: 2, y0: 0, x1: 2 + 1e-10, y1: 1},
			},
			want: 1,
		},
		{
			name: "interior endpoint changes floating point integral",
			rects: []rect{
				{x0: 0, y0: 0, x1: 0.2, y1: 0.7},
				{x0: 0.2, y0: 0, x1: 2.3, y1: 0.7},
			},
			// Splitting the sum at x=0.2 yields one ULP less than a single strip.
			want: 1.6099999999999997,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, known := geometryAreaScratch(geometry{rects: tt.rects}, 10, 10, &areaScratch{})
			if !known || math.Float64bits(got) != math.Float64bits(tt.want) {
				t.Fatalf("area = %.17g (known %v), want %.17g", got, known, tt.want)
			}
		})
	}
}

func TestMixedRectangleAndPolygonKeepsExactArea(t *testing.T) {
	value := geometry{
		rects:    []rect{{x0: 0, y0: 0, x1: 10, y1: 10}},
		polygons: []polygon{{{X: 20, Y: 0}, {X: 30, Y: 0}, {X: 20, Y: 10}}},
	}
	got, known := geometryAreaScratch(value, 100, 100, &areaScratch{})
	want := 100.0 + 50.0
	if !known || math.Float64bits(got) != math.Float64bits(want) {
		t.Fatalf("mixed area bits got=%x want=%x values=%v/%v", math.Float64bits(got), math.Float64bits(want), got, want)
	}
}

func TestUnionAreaClipsAndHandlesPolygons(t *testing.T) {
	area, known := unionPolygonArea([]polygon{
		{{X: -10, Y: -10}, {X: 20, Y: -10}, {X: 20, Y: 20}, {X: -10, Y: 20}},
		{{X: 0, Y: 0}, {X: 10, Y: 0}, {X: 0, Y: 10}},
	}, 10, 10)
	if !known || math.Abs(area-100) > 1e-6 {
		t.Fatalf("union area = %v, want 100", area)
	}
}

func TestManyRepeatedTextBoxesUseExactRectangleUnion(t *testing.T) {
	spans := make([]document.Span, 5000)
	for i := range spans {
		spans[i] = document.Span{
			Text: "a",
			Box:  document.Box{X: 60, Y: 10, Width: 1, Height: 1},
		}
	}
	page := document.Page{
		Width: 100, Height: 100, Pagination: "pdf",
		Spans:  spans,
		Images: []document.Image{{ID: "image", Bounds: &document.Box{X: 0, Y: 0, Width: 40, Height: 100}}},
	}
	got := Classify(&page)
	if got.Type != "mixed" || got.OCRStatus != "review" {
		t.Fatalf("classification = %+v", got)
	}
	if got.TextAreaPct == nil || math.Abs(*got.TextAreaPct-0.01) > 1e-9 {
		t.Fatalf("text coverage = %v", got.TextAreaPct)
	}
	if got.ImageAreaPct == nil || math.Abs(*got.ImageAreaPct-40) > 1e-9 {
		t.Fatalf("image coverage = %v", *got.ImageAreaPct)
	}
}

func TestMoreThanRetentionCapStillComputesExactCoverage(t *testing.T) {
	spans := make([]document.Span, maxScratchRectangles+1)
	for i := range spans {
		spans[i] = document.Span{Text: "x", Box: document.Box{X: 60, Y: 10, Width: 1, Height: 1}}
	}
	page := document.Page{
		Width: 100, Height: 100, Pagination: "pdf", Spans: spans,
		Images: []document.Image{{ID: "image", Bounds: &document.Box{X: 0, Y: 0, Width: 40, Height: 100}}},
	}
	got := Classify(&page)
	if got.Type != "mixed" || got.OCRStatus != "review" {
		t.Fatalf("classification = %+v", got)
	}
	if got.TextAreaPct == nil || math.Float64bits(*got.TextAreaPct) != math.Float64bits(0.01) {
		t.Fatalf("text coverage = %v", deref(got.TextAreaPct))
	}
	if got.ImageAreaPct == nil || math.Float64bits(*got.ImageAreaPct) != math.Float64bits(40) {
		t.Fatalf("image coverage = %v", deref(got.ImageAreaPct))
	}
}

func TestPolygonBudgetLeavesCoverageUnknown(t *testing.T) {
	images := make([]document.Image, 257)
	triangle := []document.Point{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 0, Y: 1}}
	for i := range images {
		images[i] = document.Image{ID: "polygon", Polygon: triangle}
	}
	page := document.Page{
		Width: 100, Height: 100, Pagination: "pdf",
		Spans:  []document.Span{{Text: "texto", Box: document.Box{Width: 100, Height: 100}}},
		Images: images,
	}
	got := Classify(&page)
	if got.ImageAreaPct != nil || got.OCRStatus != "review" || got.Type != "mixed" {
		t.Fatalf("classification = %+v", got)
	}
}

func TestUnknownImageGeometryRequiresReview(t *testing.T) {
	page := document.Page{
		Width: 100, Height: 100, Pagination: "pdf",
		Spans:  []document.Span{{Text: "texto", Box: document.Box{Width: 100, Height: 100}}},
		Images: []document.Image{{ID: "unknown"}},
	}
	got := Classify(&page)
	if got.ImageAreaPct != nil || got.OCRStatus != "review" {
		t.Fatalf("classification = %+v", got)
	}
}

func TestUnmappedTextRequiresOCR(t *testing.T) {
	page := document.Page{
		Width: 100, Height: 100,
		Spans:        []document.Span{{Text: "texto", Box: document.Box{Width: 100, Height: 100}}},
		UnmappedText: true,
		Pagination:   "pdf",
	}
	got := Classify(&page)
	if got.Type != "Text" || got.OCRStatus != "required" {
		t.Fatalf("classification = %+v", got)
	}
	if got.Reason == "" {
		t.Fatal("missing reason")
	}
}

func TestLiteralReplacementCharacterDoesNotImplyUnmappedText(t *testing.T) {
	page := document.Page{
		Width: 100, Height: 100, Pagination: "pdf",
		Spans: []document.Span{{Text: "literal �", Box: document.Box{Width: 100, Height: 100}}},
	}
	got := Classify(&page)
	if got.OCRStatus != "none" || got.Type != "Text" {
		t.Fatalf("classification = %+v", got)
	}
}

func TestGraphicsWithoutTextRequireReview(t *testing.T) {
	page := document.Page{Width: 100, Height: 100, HasGraphics: true, Pagination: "pdf"}
	got := Classify(&page)
	if got.OCRStatus != "review" || got.Type != "" {
		t.Fatalf("classification = %+v", got)
	}
}

func TestLogicalDocumentUsesPresenceOnly(t *testing.T) {
	page := document.Page{
		Pagination: "docx_logical",
		Spans:      []document.Span{{Text: "texto"}},
		Images:     []document.Image{{ID: "image-1"}},
	}
	got := Classify(&page)
	if got.Type != "mixed" || got.OCRStatus != "review" {
		t.Fatalf("classification = %+v", got)
	}
	if got.TextAreaPct != nil || got.ImageAreaPct != nil {
		t.Fatalf("unexpected areas = %+v", got)
	}
}

func TestRasterWithoutExplicitGeometryIsScanned(t *testing.T) {
	page := document.Page{
		Width: 200, Height: 100, Pagination: "raster",
		Images: []document.Image{{ID: "image-1"}},
	}
	got := Classify(&page)
	if got.Type != "scanned" || got.OCRStatus != "required" {
		t.Fatalf("classification = %+v", got)
	}
	if got.ImageAreaPct == nil || *got.ImageAreaPct != 100 {
		t.Fatalf("image coverage = %v", got.ImageAreaPct)
	}
}

func TestUnmappedSpansDoNotContributeReadableArea(t *testing.T) {
	page := &document.Page{Pagination: "pdf", Width: 100, Height: 100,
		Spans: []document.Span{{Text: "�", Unmapped: true, Box: document.Box{Width: 100, Height: 100}}},
	}
	r := Classify(page)
	if r.OCRStatus != "required" || r.Type != "Text" || r.TextAreaPct == nil || *r.TextAreaPct != 0 {
		t.Fatalf("unmapped only: %+v", r)
	}
}

func TestSearchableTextThresholdAndRectangleTiles(t *testing.T) {
	var imgs []document.Image
	for x := 0; x < 40; x++ {
		left := float64(x)
		imgs = append(imgs, document.Image{Polygon: []document.Point{{X: left, Y: 0}, {X: left + 1, Y: 0}, {X: left + 1, Y: 100}, {X: left, Y: 100}}})
	}
	page := document.Page{Pagination: "pdf", Width: 100, Height: 100, Images: imgs, Spans: []document.Span{{Text: "a", Box: document.Box{Width: 90, Height: 100}}}}
	r := Classify(&page)
	if r.Type != "Text" || r.OCRStatus != "none" || r.ImageAreaPct == nil || *r.ImageAreaPct != 40 || r.TextAreaPct == nil || *r.TextAreaPct != 90 {
		t.Fatalf("coverage: %+v", r)
	}
}

func TestClassifierReusesScratchWithoutChangingResults(t *testing.T) {
	page := document.Page{Pagination: "pdf", Width: 1000, Height: 1000}
	page.Spans = make([]document.Span, 5000)
	for i := range page.Spans {
		page.Spans[i] = document.Span{
			Text: "x",
			Box:  document.Box{X: float64(i % 100), Y: float64(i / 100), Width: 1, Height: 1},
		}
	}
	page.Images = []document.Image{{Bounds: &document.Box{X: 400, Y: 0, Width: 400, Height: 1000}}}

	var reusable Classifier
	first := reusable.Classify(&page)
	eventCapacity := cap(reusable.area.events)
	coordinateCapacity := cap(reusable.area.ys)
	second := reusable.Classify(&page)
	if !sameResult(first, second) {
		t.Fatalf("reused classifier changed result: first=%+v second=%+v", first, second)
	}
	if cap(reusable.area.events) != eventCapacity || cap(reusable.area.ys) != coordinateCapacity {
		t.Fatalf("scratch capacity changed: events %d/%d ys %d/%d", cap(reusable.area.events), eventCapacity, cap(reusable.area.ys), coordinateCapacity)
	}
	fresh := Classify(&page)
	if !sameResult(first, fresh) {
		t.Fatalf("wrapper differs from reusable result: reusable=%+v fresh=%+v", first, fresh)
	}
	if !equalFloatPtr(first.TextAreaPct, fresh.TextAreaPct) || !equalFloatPtr(first.ImageAreaPct, fresh.ImageAreaPct) {
		t.Fatalf("percentages differ: reusable=%+v fresh=%+v", first, fresh)
	}
}

func TestSeparateClassifiersCanRunConcurrently(t *testing.T) {
	page := document.Page{Pagination: "pdf", Width: 100, Height: 100,
		Spans:  []document.Span{{Text: "x", Box: document.Box{Width: 50, Height: 100}}},
		Images: []document.Image{{Bounds: &document.Box{X: 50, Y: 0, Width: 40, Height: 100}}}}
	want := Classify(&page)
	results := make(chan Result, 8)
	for range 8 {
		go func() {
			var classifier Classifier
			results <- classifier.Classify(&page)
		}()
	}
	for range 8 {
		if got := <-results; !sameResult(got, want) {
			t.Fatalf("concurrent classifier result differs: got=%+v want=%+v", got, want)
		}
	}
}
