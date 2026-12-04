package pdfextract_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pdfextract "github.com/juliosouzam/pdf-extract"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func TestLoadStreamReaderMatchesLoadAndReportsInfo(t *testing.T) {
	tests := []struct {
		name   string
		format string
		data   func(*testing.T) []byte
	}{
		{"report.pdf", "pdf", func(t *testing.T) []byte {
			return readFile(t, testfixture.PDF(t, "01-relatorio-nativo.pdf"))
		}},
		{"document.docx", "docx", func(t *testing.T) []byte {
			path := filepath.Join(t.TempDir(), "document.docx")
			writeDOCXFixture(t, path)
			return readFile(t, path)
		}},
		{"image.png", "png", func(t *testing.T) []byte {
			return readFile(t, rasterFixture(t, "png"))
		}},
		{"image.jpeg", "jpeg", func(t *testing.T) []byte {
			return readFile(t, rasterFixture(t, "jpeg"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			data := tt.data(t)
			path := filepath.Join(t.TempDir(), tt.name)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			want, err := pdfextract.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			reader := &trackingReader{Reader: bytes.NewReader(data)}
			stream, err := pdfextract.Options{}.LoadStreamReader(filepath.Join("uploads", tt.name), reader)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stream.Close() })
			if reader.closed {
				t.Fatal("LoadStreamReader closed the caller reader")
			}
			info := stream.Info()
			if info.Source != tt.name || info.Format != tt.format || info.FormatVersion != "document-pages/1" {
				t.Fatalf("stream info = %+v", info)
			}
			for _, expected := range want.Pages {
				page, err := stream.Next()
				if err != nil {
					t.Fatalf("page %d: %v", expected.Number, err)
				}
				if gotJSON, wantJSON := pageJSON(t, page), pageJSON(t, expected); !bytes.Equal(gotJSON, wantJSON) {
					t.Fatalf("page %d differs\ngot  %s\nwant %s", expected.Number, gotJSON, wantJSON)
				}
				for i, image := range expected.Images {
					got, gotErr := readImage(page.Images[i])
					wantBytes, wantErr := readImage(image)
					if errorMessage(gotErr) != errorMessage(wantErr) || !bytes.Equal(got, wantBytes) {
						t.Fatalf("page %d image %s differs", expected.Number, image.ID)
					}
				}
			}
			if _, err := stream.Next(); err != io.EOF {
				t.Fatalf("stream end = %v", err)
			}
			if reader.closed {
				t.Fatal("LoadStreamReader closed the caller reader at EOF")
			}
		})
	}
}

func TestLoadStreamReaderBoundsAndCleansTemporaryFile(t *testing.T) {
	isolatedStreamTempDir(t)
	data := readFile(t, testfixture.PDF(t, "01-relatorio-nativo.pdf"))
	reader := &trackingReader{Reader: bytes.NewReader(data)}
	stream, err := (pdfextract.Options{MaxBytes: int64(len(data))}).LoadStreamReader("report.pdf", reader)
	if err != nil {
		t.Fatal(err)
	}
	if got := streamTempCount(t); got != 1 {
		t.Fatalf("temporary files while stream is open = %d", got)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if got := streamTempCount(t); got != 0 {
		t.Fatalf("temporary files after Close = %d", got)
	}
	if reader.closed {
		t.Fatal("caller reader was closed")
	}

	stream, err = pdfextract.LoadStreamReader("report.pdf", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for {
		_, err = stream.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := streamTempCount(t); got != 0 {
		t.Fatalf("temporary files after EOF = %d", got)
	}

	if stream, err := (pdfextract.Options{MaxBytes: int64(len(data) - 1)}).LoadStreamReader("report.pdf", bytes.NewReader(data)); stream != nil || err == nil {
		t.Fatalf("overflow result = stream %v, error %v", stream, err)
	}
	if got := streamTempCount(t); got != 0 {
		t.Fatalf("temporary files after overflow = %d", got)
	}
}

func TestLoadStreamReaderPropagatesReaderErrorAndLeavesReaderOpen(t *testing.T) {
	isolatedStreamTempDir(t)
	reader := &lateErrorReader{data: []byte("partial document")}
	stream, err := pdfextract.LoadStreamReader("broken.pdf", reader)
	if stream != nil || !errors.Is(err, errLateReader) {
		t.Fatalf("stream = %v, error = %v", stream, err)
	}
	if reader.closed {
		t.Fatal("caller reader was closed after read error")
	}
	if got := streamTempCount(t); got != 0 {
		t.Fatalf("temporary files after reader error = %d", got)
	}
}

func TestLoadStreamReaderRejectsNilReader(t *testing.T) {
	if stream, err := pdfextract.LoadStreamReader("empty.pdf", nil); stream != nil || err == nil {
		t.Fatalf("nil reader result = stream %v, error %v", stream, err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLoadStreamReaderCleansFailedExtraction(t *testing.T) {
	isolatedStreamTempDir(t)
	if stream, err := pdfextract.LoadStreamReader("", strings.NewReader("invalid document")); stream != nil || err == nil {
		t.Fatalf("invalid document: stream=%v err=%v", stream, err)
	}
	stream, err := pdfextract.LoadStreamReader("", strings.NewReader("\x89PNG\r\n\x1a\n"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	if stream.Info().Source != "stream" {
		t.Fatalf("default stream source = %q", stream.Info().Source)
	}
	if _, err := stream.Next(); err == nil || err == io.EOF {
		t.Fatalf("expected raster decode error: %v", err)
	}
	if n := streamTempCount(t); n != 0 {
		t.Fatalf("temporary files after failed extraction = %d", n)
	}
}

func isolatedStreamTempDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
}

func streamTempCount(t *testing.T) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(os.TempDir(), "pdf-extract-stream-*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

var errLateReader = errors.New("late reader error")

type trackingReader struct {
	io.Reader
	closed bool
}

func (r *trackingReader) Close() error {
	r.closed = true
	return nil
}

type lateErrorReader struct {
	data   []byte
	closed bool
}

func (r *lateErrorReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, errLateReader
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, errLateReader
}

func (r *lateErrorReader) Close() error {
	r.closed = true
	return errors.New("unexpected close")
}
