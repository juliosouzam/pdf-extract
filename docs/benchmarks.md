# Extraction benchmarks

These measurements were taken on December 3, 2026, using an Apple M5 with 10 logical CPUs and 24 GiB RAM, macOS 26.6.2 and Go 1.27.0 on arm64. They measure the native extraction implementation and the time required to produce usable Markdown. Workload size, output detail and concurrency differ across the experiments.

## Native PDFs in a resident process

Of 2,044 local PDFs, 28 distinct files contained native text and passed two independent image checks. Poppler found zero painted images on every page, and QPDF found zero embedded image objects. The documents totalled 37,205,582 bytes and 4,164 pages, with page counts ranging from 2 to 427 and a median of 154.5. The corpus manifest's SHA-256 was `b563527709fef40a402cf02f547961c03884903b96caefa1e6c25364ba664598`.

A resident process first read the whole corpus once, then cycled through the same file paths for five minutes, completing the last call in progress. Only one engine ran at a time on a warm filesystem cache. Go used `pdfextract.Load`, `GOMAXPROCS=1`, `GOGC=100` and `GOMEMLIMIT=3GiB`. Rust used PDF Inspector 1.27.0 in release mode with `RAYON_NUM_THREADS=1`, `ProcessMode::Full`, page markers and OCR disabled. Both paths materialized native Markdown for the complete document. The Go API additionally returns per-glyph spans, IDs, layout blocks and image metadata. [PDF Inspector API at the measured revision](https://github.com/firecrawl/pdf-inspector/blob/2e490045545f842167f2af52331ef55ab77b9819/docs/rust-api.md)

| Five-minute run, all 28 files | pdf-extract | PDF Inspector |
| --- | ---: | ---: |
| Distinct files returning Markdown | 27 | 28 |
| Measured elapsed time | 300.29 s | 305.04 s |
| Calls / calls returning Markdown | 1,499 / 1,445 | 347 / 347 |
| Outputs per elapsed second | 4.81 | 1.14 |
| Peak process RSS, including warmup | 498.8 MiB | 177.1 MiB |

With the supplied credential, one 194-page PDF permitted accessibility and denied general text export. Go returned `ErrPermissionDenied` on each of its 54 attempts at that file. The Inspector produced Markdown for it.

### Equal-work comparison

The following table takes the first 12 complete passes in each engine's recorded run and restricts both to the same 27 PDFs that produced Markdown. Each engine contributed 324 timed calls. Throughput divides the number of calls by their total API time. The timer covers reading the file, extracting all pages and building Markdown. Checksums and result logging follow the timed call. Percentiles use nearest rank.

| Metric | pdf-extract | PDF Inspector |
| --- | ---: | ---: |
| PDFs per second | 4.85 | 1.12 |
| Median latency per PDF | 195.7 ms | 437.2 ms |
| p95 latency per PDF | 527.1 ms | 3,509.4 ms |

In the 427-page document, Go returned 1,067,563 positioned spans. In a separate profile with the document still held after garbage collection, it retained 215.3 MiB of Go heap. RSS in the table measures the entire process and includes its allocator and temporary work.

## Mixed PDFs through the CLI

A frozen random sample of 500 distinct PDFs contained 3,319,946,280 input bytes. Four CLI processes ran concurrently, with one Go worker and a 3 GiB Go memory target per process. Each document started a new CLI process, ran `extract -page-markers -require-complete`, and wrote Markdown to disk. The timed workload used the default extraction limits. The sample manifest's SHA-256 was `2a68dca30d4e3a051d3657d72f39df0694a8b4d624924ffb24658d074d7a858c`.

| Result | Measurement |
| --- | ---: |
| Elapsed batch time | 24.80 s |
| Complete / partial / error | 75 / 401 / 24 |
| Attempts per second | 20.16 |
| Documents with output per second | 19.19 |
| Pages returned | 57,522 |
| p95 process latency across all attempts | 617.4 ms |

A partial result includes the available native text and the affected page numbers. The same 476 Markdown outputs, diagnostics and page counts were verified using a single CLI worker.

## Reproduce a benchmark from a fresh checkout

The included two-page synthetic report exercises the public `Load` API. The generator runs before the benchmark timer. The benchmark reports latency and allocations on the machine that runs it.

```sh
GOMAXPROCS=1 CGO_ENABLED=0 GOPROXY=off go test -run '^$' -bench '^BenchmarkLoadNativeReport$' -benchmem -count=5 .
```

Across five runs on the machine above, the median was **0.469 ms/op**, 866,620 B/op and 4,216 allocations/op.

The real-document corpora were local inputs. The generated report is a separate, reproducible workload.

## Page-by-page extraction

Measured on December 4, 2026, using an Apple M5 with 10 logical CPUs and 24 GiB RAM, macOS 26.6.2, and Go 1.27.0 on arm64. Each mode ran in its own process with a warm filesystem cache, `GOMAXPROCS=1`, `GOGC=100`, `GOMEMLIMIT=3GiB`, and a `CGO_ENABLED=0` build. The cases ran sequentially. Each process read one document five times, discarded the output after hashing, and ran a GC cycle before each timed read.

The native case is the 427-page, 4,329,261-byte PDF from the native corpus above. The mixed PDFs have 16 and 256 pages, 22 lines of native text per page, and one distinct uncompressed 256 × 256 RGB image per page. They are 3,179,392 and 50,872,914 bytes. The 91,422-byte DOCX uses explicit page breaks and 112 short paragraphs per page. In the image-reading cases, the consumer opened, hashed and closed each image on its page. Both modes produced matching page counts, Markdown checksums and, where read, image checksums.

A separate parity run compared the serialized page output of both modes on the 28-file native corpus. The 27 readable PDFs produced identical JSON for all 3,970 pages. The remaining file returned the same copy-permission error in both modes.

| Input | Image reads | Peak RSS, Load → Stream | Sampled live heap, Load → Stream |
| --- | --- | ---: | ---: |
| Mixed PDF, 16 pages | Metadata only | 18.9 → 12.4 MiB | 7.8 → 1.1 MiB |
| Mixed PDF, 16 pages | All images | 38.6 → 15.3 MiB | 7.8 → 1.1 MiB |
| Mixed PDF, 256 pages | Metadata only | 160.7 → 15.8 MiB | 121.4 → 1.2 MiB |
| Mixed PDF, 256 pages | All images | 288.4 → 16.4 MiB | 121.4 → 1.2 MiB |
| Native PDF, 427 pages | No images in source | 335.0 → 36.7 MiB | 215.7 → 4.1 MiB |
| Text DOCX, 256 pages | No images in source | 64.8 → 11.8 MiB | 19.0 → 0.5 MiB |

RSS is the process maximum across the five timed reads. Live heap is the highest post-GC sample from a separate read at page 1, 64, 128, or 256, where available. The `Load` consumer held the returned document throughout that read. The `LoadStream` consumer processed one page and its images before advancing.

| Input | Image reads | First page, Load → Stream | Total time, Load → Stream | Pages/s, Load → Stream | Allocated MiB/read, Load → Stream |
| --- | --- | ---: | ---: | ---: | ---: |
| Mixed PDF, 16 pages | Metadata only | 7.7 → 4.3 ms | 7.7 → 10.6 ms | 2,087 → 1,513 | 10.7 → 14.7 |
| Mixed PDF, 16 pages | All images | 8.1 → 4.5 ms | 85.8 → 91.2 ms | 187 → 175 | 41.1 → 48.6 |
| Mixed PDF, 256 pages | Metadata only | 99.2 → 64.8 ms | 99.4 → 170.7 ms | 2,576 → 1,500 | 158.9 → 211.6 |
| Mixed PDF, 256 pages | All images | 98.5 → 65.5 ms | 1,360.5 → 1,444.7 ms | 188 → 177 | 645.3 → 754.2 |
| Native PDF, 427 pages | No images in source | 676.5 → 457.0 ms | 677.0 → 1,166.1 ms | 631 → 366 | 520.3 → 1,078.9 |
| Text DOCX, 256 pages | No images in source | 50.1 → 33.8 ms | 51.0 → 81.4 ms | 5,022 → 3,147 | 84.0 → 96.6 |

Times and allocation volumes are medians per read. The first-page timer starts before opening the document. The total timer includes full iteration and any image reads. Throughput divides each document's page count by its median total time. The preparatory passes increased total allocation and processing time in these cases. Performance coverage is limited to the listed inputs. DOCX media and standalone PNG and JPEG have correctness coverage.

## Streaming CLI

The before and after CLI binaries processed the same 256-page mixed PDF and 256-page text DOCX described above. The PDF run used `-layout-json out.json` and exported all 256 images. Both workloads wrote Markdown to stdout with `-page-markers`. The stdin runs redirected the corresponding file to `-input -`.

The comparison used the same Apple M5, macOS 26.6.2, Go 1.27.0 arm64 and runtime settings as the library measurements above. Each case ran five times in separate processes, sequentially, with a warm filesystem cache and fresh output directories. Timings are medians from process launch to the first Markdown byte and process exit. Peak RSS is the highest `/usr/bin/time -l` measurement across the five runs. Pages per second uses the median elapsed time.

| Input | Mode | First Markdown | Total | Pages/s | Peak RSS |
| --- | --- | ---: | ---: | ---: | ---: |
| Mixed PDF with JSON and images | Previous CLI, path | 1,826 ms | 1,830 ms | 140 | 287.1 MiB |
| Mixed PDF with JSON and images | Streaming CLI, path | 79 ms | 1,846 ms | 139 | 16.3 MiB |
| Mixed PDF with JSON and images | Streaming CLI, stdin | 183 ms | 3,089 ms | 83 | 24.3 MiB |
| Text DOCX | Previous CLI, path | 74 ms | 77 ms | 3,326 | 75.6 MiB |
| Text DOCX | Streaming CLI, path | 65 ms | 145 ms | 1,771 | 11.8 MiB |
| Text DOCX | Streaming CLI, stdin | 51 ms | 117 ms | 2,183 | 11.6 MiB |

Markdown, diagnostics, JSON and asset bytes matched the previous CLI, with the expected source name `stdin` in layouts from redirected input. The PDF wrote 200.6 MiB of final JSON and sidecar files. The largest staged JSON sample was 152.2 MiB for the previous CLI, 152.1 MiB for the streaming CLI by path, and 152.5 MiB for stdin. The stdin input temporary reached 48.5 MiB for PDF and 91,422 bytes for DOCX. All input temporaries were removed by process exit. The DOCX workload sent its results to stdout. PNG and JPEG are covered by correctness tests for both paths and stdin.
