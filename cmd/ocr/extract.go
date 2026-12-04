package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	pdfextract "github.com/juliosouzam/pdf-extract"
)

var errPartialExtraction = errors.New("extração parcial")

type extractFlags struct {
	input, output, layout, passwordFile string
	pages                               string
	pageMarkers                         bool
	requireComplete                     bool
	columns                             string
	keepRunning                         bool
	tables                              bool
	maxBytes, maxDecoded                int64
}

func runExtract(args []string, stdin io.Reader, stdout, stderr io.Writer) (err error) {
	flags, err := parseExtractFlags(args, stderr)
	if err != nil {
		return err
	}
	if err := validateExtractFlags(flags); err != nil {
		return err
	}
	selection, err := parsePageSelection(flags.pages)
	if err != nil {
		return err
	}
	if err := distinctPaths(flags.input, flags.output, flags.layout, flags.passwordFile); err != nil {
		return err
	}
	inputPath, outputPath := flags.input, flags.output
	if outputPath == "-" {
		outputPath = ""
	}
	if inputPath == "-" {
		inputPath = ""
		if err := protectStdin(stdin, outputPath, flags.layout, flags.passwordFile); err != nil {
			return err
		}
	}
	if flags.layout != "" {
		if err := protectAssetDirectory(flags.layout, inputPath, outputPath, flags.passwordFile); err != nil {
			return err
		}
	}
	password, err := readPasswordFile(flags.passwordFile)
	if err != nil {
		return err
	}
	options := pdfextract.Options{
		Columns:         flags.columns,
		OmitRunning:     !flags.keepRunning,
		DisableTables:   !flags.tables,
		MaxBytes:        flags.maxBytes << 20,
		MaxDecodedBytes: flags.maxDecoded << 20,
		Password:        password,
	}
	var stream *pdfextract.PageStream
	if flags.input == "-" {
		stream, err = options.LoadStreamReader("stdin", stdin)
	} else {
		stream, err = options.LoadStream(flags.input)
	}
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := stream.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	return writeExtract(flags, stream, selection, stdout, stderr)
}

func writeExtract(
	flags extractFlags, stream *pdfextract.PageStream, selection pageSelection, stdout, stderr io.Writer,
) error {
	md := markdownOutput{dst: stdout, markers: flags.pageMarkers}
	var markdownFile, layoutFile *stagedOutput
	if flags.output != "-" {
		var err error
		markdownFile, err = stageOutput(flags.output)
		if err != nil {
			return fmt.Errorf("salvar Markdown: %w", err)
		}
		defer markdownFile.discard()
		md.dst = markdownFile
	}
	var layout *layoutWriter
	var assets map[string]string
	var assetDir string
	if flags.layout != "" {
		var err error
		layoutFile, err = stageOutput(flags.layout)
		if err != nil {
			return fmt.Errorf("salvar JSON: %w", err)
		}
		defer layoutFile.discard()
		layout, err = newLayoutWriter(layoutFile, stream.Info())
		if err != nil {
			return fmt.Errorf("serializar JSON: %w", err)
		}
		assetDir = imageDirectory(flags.layout)
		assets = make(map[string]string)
	}
	diagnostics := extractionDiagnostics{dst: stderr}
	lastPage, selected := 0, 0
	for {
		page, err := stream.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		lastPage = page.Number
		if !selection.includes(page.Number) {
			continue
		}
		if layout != nil {
			if err := exportPageImages(assetDir, &page, assets); err != nil {
				return err
			}
			if err := layout.writePage(page); err != nil {
				return fmt.Errorf("serializar JSON: %w", err)
			}
		}
		if err := md.writePage(page); err != nil {
			return fmt.Errorf("salvar Markdown: %w", err)
		}
		selected++
		diagnostics.add(page)
	}
	if err := selection.validate(lastPage); err != nil {
		return err
	}
	if err := md.finish(); err != nil {
		return fmt.Errorf("salvar Markdown: %w", err)
	}
	if layout != nil {
		if err := layout.finish(); err != nil {
			return fmt.Errorf("serializar JSON: %w", err)
		}
	}
	if err := publishOutputs(layoutFile, markdownFile); err != nil {
		return err
	}
	return diagnostics.finish(flags.requireComplete, selected, md.written)
}

func parseExtractFlags(args []string, stderr io.Writer) (extractFlags, error) {
	var out extractFlags
	fs := flag.NewFlagSet("extract", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&out.input, "input", "", "arquivo PDF, DOCX, PNG ou JPEG; - lê da entrada padrão (obrigatório)")
	fs.StringVar(&out.output, "output", "-", "Markdown de saída; - envia para stdout")
	fs.StringVar(&out.layout, "layout-json", "", "JSON por página e diretório de imagens ao lado")
	fs.StringVar(&out.passwordFile, "password-file", "", "arquivo local com a senha do PDF")
	fs.StringVar(&out.pages, "pages", "", "páginas, por exemplo 1,3-5; vazio extrai todas")
	fs.BoolVar(&out.pageMarkers, "page-markers", false, "incluir comentários Markdown com número da página")
	fs.BoolVar(&out.requireComplete, "require-complete", false, "retornar código 3 se houver OCR necessário, revisão ou omissão")
	fs.StringVar(&out.columns, "columns", "auto", "ordem de leitura: auto, 1 ou 2 colunas")
	fs.BoolVar(&out.keepRunning, "keep-running", true, "manter cabeçalhos e rodapés repetidos")
	fs.BoolVar(&out.tables, "tables", true, "inferir tabelas simples")
	fs.Int64Var(&out.maxBytes, "max-file-mb", 128, "limite do arquivo de entrada em MiB")
	fs.Int64Var(&out.maxDecoded, "max-decoded-mb", 256, "limite de dados decodificados em MiB")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Uso: ocr extract -input arquivo [-output documento.md] [-layout-json documento.json]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return out, err
		}
		return out, errReported
	}
	if fs.NArg() != 0 {
		return out, fmt.Errorf("extract: argumentos posicionais inesperados: %v", fs.Args())
	}
	return out, nil
}

func validateExtractFlags(flags extractFlags) error {
	if flags.input == "" {
		return errors.New("extract: informe -input com o caminho do documento")
	}
	if flags.output == "" {
		return errors.New("-output vazio")
	}
	if flags.layout == "-" {
		return errors.New("-layout-json deve ser um arquivo")
	}
	if flags.columns != "auto" && flags.columns != "1" && flags.columns != "2" {
		return errors.New("-columns deve ser auto, 1 ou 2")
	}
	if flags.maxBytes < 1 || flags.maxBytes > 2048 || flags.maxDecoded < 1 || flags.maxDecoded > 2048 {
		return errors.New("os limites devem ficar entre 1 e 2048 MiB")
	}
	return nil
}

type extractionDiagnostics struct {
	dst                       io.Writer
	required, review, partial []int
}

func (d *extractionDiagnostics) add(page pdfextract.Page) {
	if page.Metadata.Partial {
		d.partial = append(d.partial, page.Number)
	}
	if page.NeedsOCR {
		d.required = append(d.required, page.Number)
	}
	if page.Metadata.OCRStatus == "review" {
		d.review = append(d.review, page.Number)
	}
	for _, warning := range page.Metadata.Warnings {
		_, _ = fmt.Fprintf(d.dst, "aviso, página %d: %s\n", page.Number, warning)
	}
}

func (d *extractionDiagnostics) finish(requireComplete bool, selected int, markdownBytes int64) error {
	if len(d.required) > 0 {
		_, _ = fmt.Fprintf(d.dst, "OCR necessário nas páginas %v.\n", d.required)
	}
	if len(d.review) > 0 {
		_, _ = fmt.Fprintf(d.dst, "Revisão visual recomendada nas páginas %v.\n", d.review)
	}
	if len(d.partial) != 0 {
		err := fmt.Errorf("%w nas páginas %v", errPartialExtraction, d.partial)
		if requireComplete {
			return err
		}
		_, _ = fmt.Fprintln(d.dst, err)
		return nil
	}
	_, _ = fmt.Fprintf(d.dst, "Extração concluída: %d página(s), %d bytes de Markdown.\n", selected, markdownBytes)
	return nil
}

func readPasswordFile(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("ler arquivo de senha: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("o arquivo de senha deve ser um arquivo regular")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("ler arquivo de senha: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("arquivo de senha inválido")
	}
	limited := io.LimitReader(f, 4097)
	b, err := io.ReadAll(limited)
	if err != nil {
		return "", fmt.Errorf("ler arquivo de senha: %w", err)
	}
	if len(b) > 4096 {
		return "", errors.New("arquivo de senha inválido ou maior que 4096 bytes")
	}
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
		if len(b) > 0 && b[len(b)-1] == '\r' {
			b = b[:len(b)-1]
		}
	}
	return string(b), nil
}

type pageRange struct {
	start, end int
	label      string
}

type pageSelection struct {
	ranges []pageRange
	next   int
}

func parsePageSelection(spec string) (pageSelection, error) {
	var selection pageSelection
	if strings.TrimSpace(spec) == "" {
		return selection, nil
	}
	for _, raw := range strings.Split(spec, ",") {
		part := strings.TrimSpace(raw)
		first, last, isRange := strings.Cut(part, "-")
		start, err := strconv.Atoi(strings.TrimSpace(first))
		if err != nil {
			return pageSelection{}, fmt.Errorf("página inválida %q", raw)
		}
		end := start
		if isRange {
			end, err = strconv.Atoi(strings.TrimSpace(last))
			if err != nil {
				return pageSelection{}, fmt.Errorf("intervalo de página inválido %q", raw)
			}
		}
		if start < 1 || end < start {
			return pageSelection{}, fmt.Errorf("intervalo de página inválido %q", raw)
		}
		selection.ranges = append(selection.ranges, pageRange{start: start, end: end, label: raw})
	}
	slices.SortStableFunc(selection.ranges, func(a, b pageRange) int { return a.start - b.start })
	return selection, nil
}

func (s *pageSelection) includes(page int) bool {
	if len(s.ranges) == 0 {
		return true
	}
	for s.next < len(s.ranges) && s.ranges[s.next].end < page {
		s.next++
	}
	return s.next < len(s.ranges) && s.ranges[s.next].start <= page
}

func (s pageSelection) validate(lastPage int) error {
	for _, interval := range s.ranges {
		if interval.end > lastPage {
			return fmt.Errorf("intervalo %q fora do documento (1-%d)", interval.label, lastPage)
		}
	}
	return nil
}
