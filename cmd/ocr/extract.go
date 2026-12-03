package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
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

func runExtract(args []string, stdout, stderr io.Writer) error {
	flags, err := parseExtractFlags(args, stderr)
	if err != nil {
		return err
	}
	if err := validateExtractFlags(flags); err != nil {
		return err
	}
	if err := distinctPaths(flags.input, flags.output, flags.layout, flags.passwordFile); err != nil {
		return err
	}
	if flags.layout != "" {
		if err := protectAssetDirectory(flags.layout, flags.input, flags.output, flags.passwordFile); err != nil {
			return err
		}
	}
	password, err := readPasswordFile(flags.passwordFile)
	if err != nil {
		return err
	}
	doc, err := (pdfextract.Options{
		Columns:         flags.columns,
		OmitRunning:     !flags.keepRunning,
		DisableTables:   !flags.tables,
		MaxBytes:        flags.maxBytes << 20,
		MaxDecodedBytes: flags.maxDecoded << 20,
		Password:        password,
	}).Load(flags.input)
	if err != nil {
		return err
	}
	selected, err := selectPages(flags.pages, doc.Pages)
	if err != nil {
		return err
	}
	selectedDoc := copyDocument(doc, selected)
	if flags.layout != "" {
		if err := exportJSON(flags.layout, selectedDoc); err != nil {
			return err
		}
	}
	markdown := renderMarkdown(selectedDoc.Pages, flags.pageMarkers)
	if flags.output == "-" {
		if _, err := io.WriteString(stdout, markdown); err != nil {
			return err
		}
	} else if err := atomicWrite(flags.output, []byte(markdown)); err != nil {
		return fmt.Errorf("salvar Markdown: %w", err)
	}
	partial := writeDiagnostics(stderr, selectedDoc.Warnings, selectedDoc.Pages)
	if len(partial) != 0 {
		err := fmt.Errorf("%w nas páginas %v", errPartialExtraction, partial)
		if flags.requireComplete {
			return err
		}
		_, _ = fmt.Fprintln(stderr, err)
		return nil
	}
	_, _ = fmt.Fprintf(stderr, "Extração concluída: %d página(s), %d bytes de Markdown.\n", len(selectedDoc.Pages), len(markdown))
	return nil
}

func parseExtractFlags(args []string, stderr io.Writer) (extractFlags, error) {
	var out extractFlags
	fs := flag.NewFlagSet("extract", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&out.input, "input", "", "arquivo PDF, DOCX, PNG ou JPEG (obrigatório)")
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

func copyDocument(doc *pdfextract.Document, selected map[int]bool) *pdfextract.Document {
	out := *doc
	out.Pages = make([]pdfextract.Page, 0, len(doc.Pages))
	for _, page := range doc.Pages {
		if selected != nil && !selected[page.Number] {
			continue
		}
		page.Images = append([]pdfextract.Image{}, page.Images...)
		out.Pages = append(out.Pages, page)
	}
	return &out
}

func renderMarkdown(pages []pdfextract.Page, markers bool) string {
	var out strings.Builder
	for _, page := range pages {
		if markers {
			fmt.Fprintf(&out, "<!-- page: %d -->\n\n", page.Number)
		}
		if page.NeedsOCR {
			fmt.Fprintf(&out, "> Página %d — OCR necessário.\n\n", page.Number)
		} else if page.Metadata.OCRStatus == "review" {
			fmt.Fprintf(&out, "> Página %d — revisão de conteúdo visual recomendada.\n\n", page.Number)
		}
		out.WriteString(page.Markdown)
		if page.Markdown != "" && !strings.HasSuffix(page.Markdown, "\n") {
			out.WriteByte('\n')
		}
		if page.Markdown != "" {
			out.WriteByte('\n')
		}
	}
	return strings.TrimRight(out.String(), "\n") + "\n"
}

func writeDiagnostics(w io.Writer, documentWarnings []string, pages []pdfextract.Page) []int {
	for _, warning := range documentWarnings {
		_, _ = fmt.Fprintf(w, "aviso: %s\n", warning)
	}
	var required, review, partial []int
	for _, page := range pages {
		if page.Metadata.Partial {
			partial = append(partial, page.Number)
		}
		if page.NeedsOCR {
			required = append(required, page.Number)
		}
		if page.Metadata.OCRStatus == "review" {
			review = append(review, page.Number)
		}
		for _, warning := range page.Metadata.Warnings {
			_, _ = fmt.Fprintf(w, "aviso, página %d: %s\n", page.Number, warning)
		}
	}
	if len(required) > 0 {
		_, _ = fmt.Fprintf(w, "OCR necessário nas páginas %v.\n", required)
	}
	if len(review) > 0 {
		_, _ = fmt.Fprintf(w, "Revisão visual recomendada nas páginas %v.\n", review)
	}
	return partial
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

func selectPages(spec string, pages []pdfextract.Page) (map[int]bool, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	maxPage := 0
	for _, page := range pages {
		maxPage = max(maxPage, page.Number)
	}
	selected := make(map[int]bool)
	for _, raw := range strings.Split(spec, ",") {
		part := strings.TrimSpace(raw)
		ends := strings.Split(part, "-")
		if len(ends) > 2 {
			return nil, fmt.Errorf("intervalo de página inválido %q", raw)
		}
		start, err := strconv.Atoi(strings.TrimSpace(ends[0]))
		if err != nil {
			return nil, fmt.Errorf("página inválida %q", raw)
		}
		end := start
		if len(ends) == 2 {
			end, err = strconv.Atoi(strings.TrimSpace(ends[1]))
			if err != nil {
				return nil, fmt.Errorf("intervalo de página inválido %q", raw)
			}
		}
		if start < 1 || end < start || end > maxPage {
			return nil, fmt.Errorf("intervalo %q fora do documento (1-%d)", raw, maxPage)
		}
		for page := start; page <= end; page++ {
			selected[page] = true
		}
	}
	return selected, nil
}
