# pdf-extract

[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![Runtime dependencies](https://img.shields.io/badge/dependencies-standard%20library-2F6F44)](go.mod)
[![GitHub Actions CI](https://img.shields.io/badge/GitHub%20Actions-CI-2088FF?logo=githubactions&logoColor=white)](.github/workflows/ci.yml)
[![Race-tested](https://img.shields.io/badge/tests-race%20detector-2F6F44)](#testing)
[![Version v0.1.0](https://img.shields.io/badge/version-v0.1.0-4459A9)](#versions)

**pdf-extract** is a native document extraction library and CLI written entirely in Go. It turns PDF and DOCX files into ordered pages of Markdown, inventories the images on each page, and flags pages that need OCR. It also accepts individual PNG and JPEG files. The parser, layout analysis, image handling and Markdown renderer use the Go standard library. The CLI builds as a single executable with `CGO_ENABLED=0`.

## Quick start

Build the CLI from a checkout with Go 1.27 or later.

```sh
make build
./bin/ocr extract -input report.pdf -output report.md
```

The Go API exposes individual pages through `doc.Pages`. To use a local checkout from another module, add it as a requirement and point Go to the checkout directory.

```sh
go mod edit -require=github.com/juliosouzam/pdf-extract@v0.1.0
go mod edit -replace=github.com/juliosouzam/pdf-extract=../pdf-extract
```

```go
package main

import (
	"fmt"
	"log"
	"os"

	pdfextract "github.com/juliosouzam/pdf-extract"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: read-document FILE")
	}
	doc, err := pdfextract.Load(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	for _, page := range doc.Pages {
		fmt.Printf("## Page %d\n\n%s\n", page.Number, page.Markdown)
		if page.NeedsOCR {
			log.Printf("page %d needs OCR", page.Number)
		}
		for _, img := range page.Images {
			log.Printf("page %d: %s, %s, %d × %d pixels",
				page.Number, img.ID, img.MediaType, img.Width, img.Height)
		}
	}
}
```

`Load` identifies the format from the file contents and takes a bounded snapshot. To read an image, call `img.Open()` and close the returned `io.ReadCloser`. Each call returns an independent reader, including after the source file has been moved. `img.Error` explains an unsupported occurrence. Decoding errors can also surface when the image is opened or read.

### Read one page at a time

`LoadStream` and `Options.LoadStream` read PDF, DOCX, PNG and JPEG from an open file. Keep the source contents stable until the stream closes. `Next()` yields one page in source order. For PDFs and DOCX, the first call prepares information shared across pages so the stream can preserve layout and pagination.

```go
func extract(path string, markdown io.Writer, saveImage func(int, string, io.Reader) error) error {
    stream, err := pdfextract.LoadStream(path)
    if err != nil {
        return err
    }
    defer stream.Close()

    for {
        page, err := stream.Next()
        if err == io.EOF {
            return nil
        }
        if err != nil {
            return err
        }
        if _, err := io.WriteString(markdown, page.Markdown+"\n"); err != nil {
            return err
        }
        for _, img := range page.Images {
            if img.Error != "" {
                continue
            }
            reader, err := img.Open()
            if err != nil {
                return err
            }
            copyErr := saveImage(page.Number, img.ID, reader)
            if err := errors.Join(copyErr, reader.Close()); err != nil {
                return err
            }
        }
    }
}
```

Read each image within the `saveImage` callback. The page number and image ID can be used to choose its destination. The next `Next()` or `Close()` expires usable images and their open readers, which then report `fs.ErrClosed`. Markdown and page metadata stay usable for as long as you keep them. The stream releases its file at EOF or a fatal error. Call `Close()` when stopping early.

For an upload or another sequential input, use `LoadStreamReader(name, r)` or `Options.LoadStreamReader(name, r)` with an `io.Reader`. The loader copies the input to a private temporary file up to the configured input limit, then opens it for random-access extraction. The stream removes that file on completion, error or early close. The caller owns the original reader, including any deadlines and closing it. `stream.Info()` reports the source name, detected format and page contract version.

## Page contract

| Go field | JSON field | What it contains |
| --- | --- | --- |
| `page.Number` | `number` | Original page number, starting at 1. |
| `page.Markdown` | `markdown` | Native text in reading order, with inferred headings, paragraphs, lists and supported tables. Image-only pages have empty Markdown. |
| `page.Images` | `images` | Image occurrences in source order, including repeated uses of the same image. Dimensions are in pixels. Placement uses the page's units. |
| `page.NeedsOCR` | `needs_ocr` | True when `metadata.ocr_status` is `required`. |
| `page.Metadata` | `metadata` | Page type, OCR status and reason, pagination, geometry, coverage, text spans, layout blocks, warnings and partial-result status. |

**OCR routing.** The library reports `none`, `review` or `required`. The caller runs any subsequent OCR. In PDFs, image-only pages and pages with more than 90% image coverage require OCR. With at most 90% image coverage, a page with readable text is classified as `Text` when images cover at most 30% or readable text covers at least 90%. Intermediate mixed coverage is marked for review. Confirmed unmapped glyphs require OCR. Recovered native text stays in the Markdown even on a scanned page. A structurally blank page has JSON type `null` and OCR status `none`.

**Pagination and limits.** PDFs use physical pages and displayed-page coordinates. DOCX uses recorded Word pagination and explicit breaks, falling back to a logical page where needed. Standalone PNG and JPEG files each produce a single scanned page. Unsupported image codecs, complex clipping paths and other omissions are reported on the affected page or image. The default limits are 128 MiB of input and 256 MiB of expanded data.

## CLI

```sh
./bin/ocr extract -input report.pdf -pages 1,3-5 -page-markers
./bin/ocr extract -input report.docx -output report.md -layout-json report.json
./bin/ocr extract -input protected.pdf -password-file owner.txt -output report.md -require-complete
./bin/ocr extract -input - -page-markers < report.pdf
```

The CLI publishes Markdown page by page to stdout by default. A fatal error or an out-of-range `-pages` selection discovered at the end may leave Markdown already written there. File destinations are each published by atomic rename after extraction and page-range validation. `-input -` reads stdin to EOF before opening the document. `-pages` preserves the original page numbers.

`-layout-json` writes JSON and exports image assets as it processes each page. Assets use relative paths in a sibling `report.images/` directory. The CLI places OCR and review notices next to their page and reports affected numbers on stderr. The API and JSON keep operational notices in metadata.

With `-require-complete`, exit code **3** means the available output was written and at least one selected page needs OCR, review or attention to an omission. Exit codes **0**, **1** and **2** indicate success, an extraction or I/O error, and invalid arguments respectively. Run `./bin/ocr extract -h` for the full set of options.

For encrypted PDFs, the supported handler is Standard V2/R3 with 128-bit RC4. Use `pdfextract.Options{Password: password}.Load(path)` or the local `-password-file` option. Owner credentials authorize extraction. User credentials follow the PDF's content-copy permission. Use `errors.Is` with `pdfextract.ErrEncrypted`, `ErrPasswordRequired`, `ErrPasswordIncorrect`, `ErrPermissionDenied` or `ErrUnsupportedCipher` to distinguish outcomes. Strict FIPS mode reports this legacy cipher as unsupported.

## Benchmarks

Measured on an Apple M5 with 24 GiB RAM, macOS 26.6.2 and Go 1.27.0, with a warm filesystem cache.

| Workload | Measured result |
| --- | --- |
| 28 native PDFs, 4,164 pages, one resident Go worker, five minutes | 27 of 28 files returned Markdown. **4.81 outputs/s** across repeated reads, **498.8 MiB** peak process RSS. The remaining file denied extraction with the available credential. |
| The 27 files with Markdown from both libraries, 12 complete passes each | **4.85 PDFs/s** for pdf-extract and **1.12 PDFs/s** for PDF Inspector 1.27.0. The respective p95 latencies were **527 ms** and **3.51 s**. |
| 500 mixed PDFs, four concurrent CLI processes | **476 outputs in 24.80 s** (**19.19 outputs/s**), comprising 75 complete and 401 partial documents. The remaining 24 inputs returned errors. |

The included two-page synthetic benchmark measured **0.469 ms/op**. Its reproduction command, the real-corpus timing boundaries and memory measurements are in the [benchmark notes](docs/benchmarks.md).

In a 256-page mixed PDF benchmark that opened every image, `LoadStream` reduced peak RSS from **288.4 MiB to 16.4 MiB**. Median total time increased from **1.36 s to 1.44 s**. [Page-by-page measurements](docs/benchmarks.md#page-by-page-extraction)

With the same PDF and `-layout-json`, the streaming CLI reduced peak RSS from **287.1 MiB to 16.3 MiB** when reading by path. [CLI measurements](docs/benchmarks.md#streaming-cli)

## Testing

```sh
CGO_ENABLED=0 GOPROXY=off go build -mod=readonly ./...
CGO_ENABLED=0 GOPROXY=off go test -mod=readonly -count=1 ./...
go test -race -count=1 ./...
go vet ./...
golangci-lint run
```

Tests generate their own synthetic files in temporary directories. They cover native text and Unicode, reading order, page classification, image reopening, encrypted PDFs and CLI output. CI runs the standard-library build and tests, race detection, formatting, vet and lint. A compiler toolchain for cgo is required for the Go race detector. [CI workflow](.github/workflows/ci.yml)

## Versions

| Git tag | Minimum Go | Document format |
| --- | --- | --- |
| `v0.1.0` | 1.27 | `document-pages/1` |

Git tags identify source versions. `Document.FormatVersion` identifies the serialized page contract. Use `git tag --list 'v*' --sort=-version:refname` to list versions in a checkout.
