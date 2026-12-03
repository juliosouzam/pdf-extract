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
