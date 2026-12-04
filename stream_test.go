package pdfextract_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	pdfextract "github.com/juliosouzam/pdf-extract"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func TestLoadStreamMatchesLoad(t *testing.T) {
	for _, name := range testfixture.PDFNames() {
		t.Run(name, func(t *testing.T) {
			path := testfixture.PDF(t, name)
			assertStreamMatchesLoad(t, path, pdfextract.Options{})
			assertStreamMatchesLoad(t, path, pdfextract.Options{OmitRunning: true, Columns: "1", DisableTables: true})
		})
	}
	t.Run("blank and mixed PDF pages", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "thresholds.pdf")
		if err := os.WriteFile(path, syntheticThresholdPDF(), 0600); err != nil {
			t.Fatal(err)
		}
		assertStreamMatchesLoad(t, path, pdfextract.Options{})
	})
	t.Run("inline PDF image", func(t *testing.T) {
		assertStreamMatchesLoad(t, testfixture.InlinePDF(t), pdfextract.Options{})
	})
	t.Run("DOCX", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "breaks.docx")
		writeDOCXFixture(t, path)
		assertStreamMatchesLoad(t, path, pdfextract.Options{})
	})
	t.Run("PNG", func(t *testing.T) {
		assertStreamMatchesLoad(t, rasterFixture(t, "png"), pdfextract.Options{})
	})
	t.Run("JPEG", func(t *testing.T) {
		assertStreamMatchesLoad(t, rasterFixture(t, "jpeg"), pdfextract.Options{})
	})
	t.Run("encrypted object stream", func(t *testing.T) {
		assertStreamMatchesLoad(t, testfixture.EncryptedPDF(t, "encrypted-objstm.pdf"), pdfextract.Options{Password: "user"})
	})
	t.Run("encrypted image", func(t *testing.T) {
		assertStreamMatchesLoad(t, testfixture.EncryptedPDF(t, "restricted-r3.pdf"), pdfextract.Options{Password: "test-owner"})
	})
}

func assertStreamMatchesLoad(t *testing.T, path string, o pdfextract.Options) {
	t.Helper()
	doc, err := o.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := o.LoadStream(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	for _, want := range doc.Pages {
		got, err := stream.Next()
		if err != nil {
			t.Fatalf("page %d: %v", want.Number, err)
		}
		if gotJSON, wantJSON := pageJSON(t, got), pageJSON(t, want); !bytes.Equal(gotJSON, wantJSON) {
			t.Fatalf("page %d differs\ngot  %s\nwant %s", want.Number, gotJSON, wantJSON)
		}
		for i, img := range want.Images {
			gotImage := got.Images[i]
			if !reflect.DeepEqual(img.Polygon, gotImage.Polygon) {
				t.Fatalf("page %d image %s: polygon differs", want.Number, img.ID)
			}
			a, aerr := readImage(img)
			b, berr := readImage(gotImage)
			if errorMessage(aerr) != errorMessage(berr) || !bytes.Equal(a, b) {
				t.Fatalf("page %d image %s: Load=%v LoadStream=%v bytes equal=%v",
					want.Number, img.ID, aerr, berr, bytes.Equal(a, b))
			}
		}
	}
	for range 2 {
		if _, err := stream.Next(); err != io.EOF {
			t.Fatalf("Next after last page = %v, want io.EOF", err)
		}
	}
}

func pageJSON(t *testing.T, p pdfextract.Page) []byte {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func errorMessage(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestStreamImageLifetime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "thresholds.pdf")
	if err := os.WriteFile(path, syntheticThresholdPDF(), 0600); err != nil {
		t.Fatal(err)
	}
	stream, err := pdfextract.LoadStream(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })

	page, err := stream.Next()
	if err != nil || len(page.Images) != 1 {
		t.Fatalf("first page image count = %d, error = %v", len(page.Images), err)
	}
	img := page.Images[0]
	want, err := readImage(img)
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			got, err := readImage(img)
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("concurrent Open: error = %v, equal = %v", err, bytes.Equal(got, want))
			}
		})
	}
	group.Wait()
	reader, err := img.Open()
	if err != nil {
		t.Fatal(err)
	}
	second, err := stream.Next()
	if err != nil || second.Number != 2 || len(second.Images) != 1 {
		t.Fatalf("second Next: page = %d, images = %d, error = %v", second.Number, len(second.Images), err)
	}
	assertExpiredImage(t, img, reader)
	if page.Markdown == "" || page.Number != 1 || page.Metadata.OCRStatus != "none" {
		t.Fatal("advancing the stream mutated the preceding page")
	}

	reader, err = second.Images[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
	}
	assertExpiredImage(t, second.Images[0], reader)
	if _, err := stream.Next(); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("Next after early Close = %v", err)
	}
}

func assertExpiredImage(t *testing.T, img pdfextract.Image, reader io.ReadCloser) {
	t.Helper()
	if r, err := img.Open(); !errors.Is(err, fs.ErrClosed) {
		if r != nil {
			_ = r.Close()
		}
		t.Fatalf("open expired image: %v", err)
	}
	if _, err := reader.Read(make([]byte, 1)); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("read expired image: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStreamOptionsAndTerminalError(t *testing.T) {
	path := testfixture.EncryptedPDF(t, "restricted-r3.pdf")
	if stream, err := pdfextract.LoadStream(path); stream != nil || !errors.Is(err, pdfextract.ErrPermissionDenied) {
		t.Fatalf("restricted PDF: stream = %v, error = %v", stream, err)
	}
	if stream, err := (pdfextract.Options{MaxBytes: 1}).LoadStream(path); stream != nil || err == nil {
		t.Fatalf("oversize input: stream = %v, error = %v", stream, err)
	}
	path = rasterFixture(t, "png")
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, stat.Size()/2); err != nil {
		t.Fatal(err)
	}
	stream, err := pdfextract.LoadStream(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	if _, err := stream.Next(); err == nil || err == io.EOF {
		t.Fatalf("truncated image Next error = %v", err)
	} else if _, again := stream.Next(); again != err {
		t.Fatalf("terminal error changed from %v to %v", err, again)
	}
}

func rasterFixture(t *testing.T, format string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "raster.dat")
	img := image.NewRGBA(image.Rect(0, 0, 8, 5))
	var buf bytes.Buffer
	var err error
	if format == "png" {
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
