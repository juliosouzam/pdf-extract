package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	pdfextract "github.com/juliosouzam/pdf-extract"
	"github.com/juliosouzam/pdf-extract/internal/document"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxAssetBytes = 512 << 20

func exportJSON(path string, doc *pdfextract.Document) error {
	assetDir := imageDirectory(path)
	assetMap := make(map[string]string)
	for i := range doc.Pages {
		for j := range doc.Pages[i].Images {
			image := &doc.Pages[i].Images[j]
			if image.Error != "" {
				continue
			}
			rel, err := exportImage(assetDir, image, assetMap)
			if err != nil {
				var readErr *imageReadError
				if !errors.As(err, &readErr) {
					return fmt.Errorf("exportar imagem %s: %w", image.ID, err)
				}
				image.Error = readErr.Error()
				doc.Pages[i].Metadata.Partial = true
				doc.Pages[i].Metadata.Warnings = append(doc.Pages[i].Metadata.Warnings,
					fmt.Sprintf("imagem %s: %v", image.ID, readErr))
				continue
			}
			image.Path = filepath.ToSlash(filepath.Join(filepath.Base(assetDir), rel))
		}
	}
	return atomicWriteStream(path, func(w io.Writer) error {
		if err := document.WriteIndentedJSON(w, doc); err != nil {
			return fmt.Errorf("serializar JSON: %w", err)
		}
		return nil
	})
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
		if target == "" || target == "-" {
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

func atomicWrite(path string, data []byte) error {
	return atomicWriteStream(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

func atomicWriteStream(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ocr-extract-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	buffered := bufio.NewWriterSize(tmp, 64<<10)
	writeErr := write(buffered)
	flushErr := buffered.Flush()
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, flushErr, closeErr); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0644); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func distinctPaths(input, output, layout, passwordFile string) error {
	paths := []string{input}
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
