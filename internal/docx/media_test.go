package docx

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io"
	"sync"
	"testing"
)

func TestMakeMediaKeepsOriginalPNGLazyAndReopenable(t *testing.T) {
	want := testMediaPNG(t)
	_, file := zipMediaFile(t, "word/media/figure.png", want)
	imageRef := makeMedia("page-1-image-1", file, mediaTransform{}, 1<<20)
	if imageRef.Error != "" || imageRef.MediaType != "image/png" || imageRef.Width != 4 || imageRef.Height != 3 {
		t.Fatalf("image metadata = %+v", imageRef)
	}
	for range 2 {
		reader, err := imageRef.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(reader)
		closeErr := reader.Close()
		if err != nil || closeErr != nil || !bytes.Equal(got, want) {
			t.Fatalf("read image: err=%v close=%v equal=%v", err, closeErr, bytes.Equal(got, want))
		}
	}
}

func TestMakeMediaTransformsCropFlipAndRotation(t *testing.T) {
	data := testMediaPNG(t)
	_, file := zipMediaFile(t, "word/media/figure.png", data)
	imageRef := makeMedia("page-1-image-1", file, mediaTransform{
		Left: .25, Right: .25, Rotation: 90, FlipH: true,
	}, 1<<20)
	if imageRef.Error != "" {
		t.Fatalf("unexpected transform error: %s", imageRef.Error)
	}
	if imageRef.MediaType != "image/png" || imageRef.Width != 3 || imageRef.Height != 2 {
		t.Fatalf("transformed metadata = %+v", imageRef)
	}
	reader, err := imageRef.Open()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(reader)
	closeErr := reader.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("decode transformed image: %v, close=%v", err, closeErr)
	}
	if got := decoded.Bounds().Size(); got != (image.Point{X: 3, Y: 2}) {
		t.Fatalf("transformed size = %v", got)
	}
	if got := color.NRGBAModel.Convert(decoded.At(0, 0)).(color.NRGBA); got.A == 0 {
		t.Fatalf("transformed alpha = %#v", got)
	}
}

func TestMakeMediaRejectsInvalidAndUnsupportedImages(t *testing.T) {
	_, invalidFile := zipMediaFile(t, "word/media/broken.bin", []byte("not an image"))
	invalid := makeMedia("broken", invalidFile, mediaTransform{}, 1<<20)
	if invalid.Error == "" {
		t.Fatal("invalid media did not retain an error")
	}
	if _, err := invalid.Open(); err == nil {
		t.Fatal("invalid media opened successfully")
	}

	_, validFile := zipMediaFile(t, "word/media/figure.png", testMediaPNG(t))
	unsupported := makeMedia("rotated", validFile, mediaTransform{Rotation: 17}, 1<<20)
	if unsupported.Error == "" {
		t.Fatal("unsupported rotation did not retain an error")
	}
	if _, err := unsupported.Open(); err == nil {
		t.Fatal("unsupported rotation opened successfully")
	}

	missing := makeMedia("missing", nil, mediaTransform{}, 1<<20)
	if missing.Error == "" {
		t.Fatal("missing media did not retain an error")
	}
}

func TestMakeMediaKeepsGIFPassthrough(t *testing.T) {
	var source bytes.Buffer
	frame := image.NewPaletted(image.Rect(0, 0, 3, 2), []color.Color{color.Black, color.RGBA{R: 255, A: 255}})
	frame.SetColorIndex(1, 0, 1)
	if err := gif.Encode(&source, frame, nil); err != nil {
		t.Fatal(err)
	}
	want := source.Bytes()
	_, file := zipMediaFile(t, "word/media/animated.gif", want)
	imageRef := makeMedia("gif", file, mediaTransform{}, 1<<20)
	if imageRef.Error != "" || imageRef.MediaType != "image/gif" || imageRef.Width != 3 || imageRef.Height != 2 {
		t.Fatalf("GIF metadata = %+v", imageRef)
	}
	reader, err := imageRef.Open()
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	closeErr := reader.Close()
	if err != nil || closeErr != nil || !bytes.Equal(got, want) {
		t.Fatalf("GIF passthrough: read=%v close=%v equal=%v", err, closeErr, bytes.Equal(got, want))
	}
}

func TestMakeMediaRejectsAnimatedGIFTransform(t *testing.T) {
	frames := &gif.GIF{
		Image: []*image.Paletted{
			testGIFFrame(0),
			testGIFFrame(1),
		},
		Delay: []int{1, 1},
	}
	var source bytes.Buffer
	if err := gif.EncodeAll(&source, frames); err != nil {
		t.Fatal(err)
	}
	_, file := zipMediaFile(t, "word/media/animated.gif", source.Bytes())
	imageRef := makeMedia("animated", file, mediaTransform{Rotation: 90}, 1<<20)
	if imageRef.Error != "" {
		t.Fatalf("animated GIF metadata error: %s", imageRef.Error)
	}
	reader, err := imageRef.Open()
	if err == nil {
		if reader != nil {
			_ = reader.Close()
		}
		t.Fatal("animated GIF transform opened successfully")
	}
}

func TestMakeMediaReportsTruncatedImageAfterValidHeader(t *testing.T) {
	data := testMediaPNG(t)
	if len(data) < 16 {
		t.Fatal("PNG fixture unexpectedly short")
	}
	truncated := data[:len(data)-8]
	_, file := zipMediaFile(t, "word/media/truncated.png", truncated)
	imageRef := makeMedia("truncated", file, mediaTransform{}, 1<<20)
	if imageRef.Error != "" {
		t.Fatalf("header should be readable before Open: %s", imageRef.Error)
	}
	reader, err := imageRef.Open()
	if err == nil {
		if reader != nil {
			_ = reader.Close()
		}
		t.Fatal("truncated PNG opened successfully")
	}
}

func TestMakeMediaOpensConcurrently(t *testing.T) {
	_, file := zipMediaFile(t, "word/media/figure.png", testMediaPNG(t))
	imageRef := makeMedia("concurrent", file, mediaTransform{}, 1<<20)
	const readers = 8
	var wait sync.WaitGroup
	errs := make(chan error, readers)
	for range readers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			reader, err := imageRef.Open()
			if err != nil {
				errs <- err
				return
			}
			_, readErr := io.Copy(io.Discard, reader)
			closeErr := reader.Close()
			if readErr != nil {
				errs <- readErr
			} else if closeErr != nil {
				errs <- closeErr
			}
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func testMediaPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(20 * x), G: uint8(40 * y), B: 120, A: uint8(80 + 30*x)})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func testGIFFrame(index uint8) *image.Paletted {
	frame := image.NewPaletted(image.Rect(0, 0, 3, 2), []color.Color{color.Black, color.RGBA{R: 255, A: 255}})
	frame.SetColorIndex(int(index%3), 0, 1)
	return frame
}

func zipMediaFile(t *testing.T, name string, data []byte) (*zip.Reader, *zip.File) {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return reader, reader.File[0]
}
