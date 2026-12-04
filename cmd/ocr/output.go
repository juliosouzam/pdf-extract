package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	pdfextract "github.com/juliosouzam/pdf-extract"
)

const maxAssetBytes = 512 << 20

// stagedOutput uses a temporary file alongside the destination so publication
// can rename it atomically after the complete extraction succeeds.
type stagedOutput struct {
	destination string
	temporary   string
	file        *os.File
	buffer      *bufio.Writer
}

func stageOutput(path string) (*stagedOutput, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, ".ocr-extract-*")
	if err != nil {
		return nil, err
	}
	return &stagedOutput{
		destination: path,
		temporary:   f.Name(),
		file:        f,
		buffer:      bufio.NewWriterSize(f, 64<<10),
	}, nil
}

func (s *stagedOutput) Write(p []byte) (int, error) {
	return s.buffer.Write(p)
}

func (s *stagedOutput) seal() error {
	err := errors.Join(s.buffer.Flush(), s.file.Close())
	s.file = nil
	s.buffer = nil
	if err != nil {
		return err
	}
	return os.Chmod(s.temporary, 0644)
}

func (s *stagedOutput) discard() {
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
	if s.temporary != "" {
		_ = os.Remove(s.temporary)
		s.temporary = ""
	}
}

func publishOutputs(outputs ...*stagedOutput) error {
	for _, out := range outputs {
		if out != nil {
			if err := out.seal(); err != nil {
				return fmt.Errorf("salvar %s: %w", out.destination, err)
			}
		}
	}
	for _, out := range outputs {
		if out != nil {
			if err := os.Rename(out.temporary, out.destination); err != nil {
				return fmt.Errorf("publicar %s: %w", out.destination, err)
			}
			out.temporary = ""
		}
	}
	return nil
}

type layoutWriter struct {
	encoder *jsontext.Encoder
}

func newLayoutWriter(w io.Writer, info pdfextract.StreamInfo) (*layoutWriter, error) {
	e := jsontext.NewEncoder(w, json.DefaultOptionsV1(), jsontext.Multiline(true), jsontext.WithIndent("  "))
	for _, token := range []jsontext.Token{
		jsontext.BeginObject,
		jsontext.String("source"), jsontext.String(info.Source),
		jsontext.String("format"), jsontext.String(info.Format),
		jsontext.String("format_version"), jsontext.String(info.FormatVersion),
		jsontext.String("pages"), jsontext.BeginArray,
	} {
		if err := e.WriteToken(token); err != nil {
			return nil, err
		}
	}
	return &layoutWriter{encoder: e}, nil
}

func (w *layoutWriter) writePage(page pdfextract.Page) error {
	return jsonv2.MarshalEncode(w.encoder, page)
}

func (w *layoutWriter) finish() error {
	if err := w.encoder.WriteToken(jsontext.EndArray); err != nil {
		return err
	}
	return w.encoder.WriteToken(jsontext.EndObject)
}

func ensureAssetDir(path string) error {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("diretório de imagens é um link simbólico: %s", path)
	}
	if err := os.MkdirAll(path, 0755); err != nil {
		return fmt.Errorf("criar diretório de imagens: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("verificar diretório de imagens: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("diretório de imagens inválido: %s", path)
	}
	return nil
}

// imageReadError distinguishes unavailable source data from failures to publish
// to the destination. Only the first kind belongs in a partial document.
type imageReadError struct{ err error }

func (e *imageReadError) Error() string { return e.err.Error() }
func (e *imageReadError) Unwrap() error { return e.err }

type imageSource struct{ reader io.Reader }

func (s imageSource) Read(p []byte) (int, error) {
	n, err := s.reader.Read(p)
	if err != nil && err != io.EOF {
		return n, &imageReadError{err}
	}
	return n, err
}

func exportImage(dir string, img *pdfextract.Image, known map[string]string) (string, error) {
	r, err := img.Open()
	if err != nil {
		return "", &imageReadError{err}
	}
	defer func() {
		if r != nil {
			_ = r.Close()
		}
	}()
	if err := ensureAssetDir(dir); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".image-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(imageSource{r}, maxAssetBytes+1))
	srcErr := r.Close()
	r = nil
	if err := f.Close(); err != nil {
		return "", err
	}
	if copyErr != nil {
		return "", copyErr
	}
	if srcErr != nil {
		return "", &imageReadError{srcErr}
	}
	if n > maxAssetBytes {
		return "", &imageReadError{errors.New("imagem excede o limite de exportação")}
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if rel, ok := known[digest]; ok {
		return rel, nil
	}
	name := digest + extension(img.MediaType)
	dst := filepath.Join(dir, name)
	if err := os.Chmod(tmp, 0644); err != nil {
		return "", err
	}
	// Link publishes immutable content without replacing another writer's
	// file. The JSON is renamed only after every referenced file exists.
	if err := os.Link(tmp, dst); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if err := verifyExistingAsset(dst, digest, n); err != nil {
			return "", err
		}
	}
	known[digest] = name
	return name, nil
}

func exportPageImages(assetDir string, page *pdfextract.Page, known map[string]string) error {
	for i := range page.Images {
		image := &page.Images[i]
		if image.Error != "" {
			continue
		}
		rel, err := exportImage(assetDir, image, known)
		if err != nil {
			var readErr *imageReadError
			if !errors.As(err, &readErr) {
				return fmt.Errorf("exportar imagem %s: %w", image.ID, err)
			}
			image.Error = readErr.Error()
			page.Metadata.Partial = true
			page.Metadata.Warnings = append(page.Metadata.Warnings,
				fmt.Sprintf("imagem %s: %v", image.ID, readErr))
			continue
		}
		image.Path = filepath.ToSlash(filepath.Join(filepath.Base(assetDir), rel))
	}
	return nil
}

func verifyExistingAsset(path, digest string, n int64) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != n {
		return fmt.Errorf("arquivo de imagem existente tem tipo ou tamanho incompatível: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	actual, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, actual) {
		return fmt.Errorf("imagem existente mudou durante a exportação: %s", path)
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, n+1)); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return fmt.Errorf("imagem existente tem conteúdo diferente: %s", path)
	}
	return nil
}

func imageDirectory(layout string) string {
	dir := strings.TrimSuffix(layout, filepath.Ext(layout)) + ".images"
	if dir == layout {
		return layout + ".images"
	}
	return dir
}

func protectAssetDirectory(layout string, targets ...string) error {
	dir := imageDirectory(layout)
	root, err := resolvedPath(dir)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if target == "" {
			continue
		}
		absolute, err := resolvedPath(target)
		if err != nil {
			return err
		}
		if absolute == root || strings.HasPrefix(absolute, root+string(filepath.Separator)) {
			return fmt.Errorf("saída %q não pode ficar dentro do diretório de imagens", target)
		}
	}
	return nil
}

// protectStdin rejects a redirected regular file when a CLI destination refers
// to the same file. Pipes and terminals have no stable file identity.
func protectStdin(stdin io.Reader, targets ...string) error {
	f, ok := stdin.(*os.File)
	if !ok {
		return nil
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	for _, target := range targets {
		if target == "" {
			continue
		}
		other, err := os.Stat(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if os.SameFile(info, other) {
			return fmt.Errorf("entrada stdin e saída referem-se ao mesmo arquivo: %s", target)
		}
	}
	return nil
}

func resolvedPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	current := abs
	for {
		if _, err := os.Lstat(current); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		} else if err == nil {
			real, err := filepath.EvalSymlinks(current)
			if err != nil {
				return "", err
			}
			rel, err := filepath.Rel(current, abs)
			if err != nil {
				return "", err
			}
			if rel == "." {
				return real, nil
			}
			return filepath.Join(real, rel), nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return abs, nil
		}
		current = parent
	}
}

func extension(mediaType string) string {
	mediaType = strings.TrimSpace(strings.SplitN(mediaType, ";", 2)[0])
	switch strings.ToLower(mediaType) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

func distinctPaths(input, output, layout, passwordFile string) error {
	paths := make([]string, 0, 4)
	if input != "" && input != "-" {
		paths = append(paths, input)
	}
	if passwordFile != "" {
		paths = append(paths, passwordFile)
	}
	if output != "-" {
		paths = append(paths, output)
	}
	if layout != "" {
		paths = append(paths, layout)
	}
	for i := range paths {
		for j := 0; j < i; j++ {
			a, err := resolvedPath(paths[i])
			if err != nil {
				return err
			}
			b, err := resolvedPath(paths[j])
			if err != nil {
				return err
			}
			if a == b {
				return fmt.Errorf("entrada e saídas devem ter caminhos distintos: %s", paths[i])
			}
			ai, ae := os.Stat(a)
			bi, be := os.Stat(b)
			if ae == nil && be == nil && os.SameFile(ai, bi) {
				return fmt.Errorf("entrada e saídas referem-se ao mesmo arquivo: %s", paths[i])
			}
		}
	}
	return nil
}
