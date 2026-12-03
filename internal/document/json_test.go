package document

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"testing"
)

type layoutFailWriter struct {
	limit int
	wrote int
}

func (w *layoutFailWriter) Write(p []byte) (int, error) {
	if w.wrote >= w.limit {
		return 0, errors.New("layout writer failed")
	}
	n := min(len(p), w.limit-w.wrote)
	w.wrote += n
	return n, nil
}

func TestWriteIndentedJSONPropagatesWriterFailures(t *testing.T) {
	doc := &Document{Source: "fixture", FormatVersion: "layout/1", Pages: []Page{{Number: 1}}}
	var expected bytes.Buffer
	if err := WriteIndentedJSON(&expected, doc); err != nil {
		t.Fatal(err)
	}
	if expected.Len() < 2 {
		t.Fatal("fixture unexpectedly empty")
	}
	w := &layoutFailWriter{limit: expected.Len() / 2}
	if err := WriteIndentedJSON(w, doc); err == nil {
		t.Fatal("accepted a writer that stopped accepting bytes")
	}
	if w.wrote == 0 {
		t.Fatal("writer failure was not reached")
	}
	if err := WriteIndentedJSON(io.Discard, doc); err != nil {
		t.Fatal(err)
	}
}

func TestWriteIndentedJSONRejectsShortWriter(t *testing.T) {
	doc := &Document{Source: "fixture", FormatVersion: "layout/1"}
	w := &layoutFailWriter{limit: 1 << 30}
	if _, err := io.WriteString(w, ""); err != nil {
		t.Fatal(err)
	}
	if err := WriteIndentedJSON(shortWriter{writer: w}, doc); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("error = %v, want io.ErrShortWrite", err)
	}
}

func TestWriteIndentedJSONEdgeValuesMatchV1(t *testing.T) {
	doc := &Document{
		Source:        "<>&\u2028\u2029\x00\"\\",
		FormatVersion: "layout/1",
		Pages: []Page{{
			Number: 1,
			Width:  math.Copysign(0, -1),
			Height: math.MaxFloat64,
			Spans:  []Span{{ID: "long", Text: string(bytes.Repeat([]byte("x"), 8192)), Box: Box{X: math.Copysign(0, -1), Y: -1.25, Width: math.SmallestNonzeroFloat64, Height: math.MaxFloat64}}},
		}},
	}
	legacy, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	legacy = append(legacy, '\n')
	var got bytes.Buffer
	if err := WriteIndentedJSON(&got, doc); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), legacy) {
		t.Fatal("edge-value output differs from encoding/json v1")
	}

	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		doc.Pages[0].Width = value
		wantErr := func() error { _, err := json.MarshalIndent(doc, "", "  "); return err }()
		gotErr := WriteIndentedJSON(io.Discard, doc)
		if (wantErr == nil) != (gotErr == nil) {
			t.Fatalf("non-finite value %v error mismatch: legacy=%v stream=%v", value, wantErr, gotErr)
		}
		var legacyValue, streamValue *json.UnsupportedValueError
		if !errors.As(wantErr, &legacyValue) || !errors.As(gotErr, &streamValue) || legacyValue.Error() != streamValue.Error() {
			t.Fatalf("numeric error contract changed: %v vs %v", wantErr, gotErr)
		}
	}
}

type shortWriter struct{ writer io.Writer }

func (w shortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return 1, nil
}
