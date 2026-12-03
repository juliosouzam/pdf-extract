package pdfextract_test

import (
	"errors"
	"image/color"
	"image/png"
	"strings"
	"testing"

	pdfextract "github.com/juliosouzam/pdf-extract"
	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func TestEncryptedPDFLoad(t *testing.T) {
	for _, tt := range []struct {
		file, password string
		want           error
	}{
		{"encrypted-objstm.pdf", "", pdfextract.ErrPasswordRequired},
		{"encrypted-objstm.pdf", "wrong", pdfextract.ErrPasswordIncorrect},
		{"restricted-r3.pdf", "", pdfextract.ErrPermissionDenied},
	} {
		doc, err := (pdfextract.Options{Password: tt.password}).Load(testfixture.EncryptedPDF(t, tt.file))
		if doc != nil || !errors.Is(err, tt.want) || !errors.Is(err, pdfextract.ErrEncrypted) {
			t.Fatalf("%s: doc returned = %t, err = %v", tt.file, doc != nil, err)
		}
	}
	doc, err := (pdfextract.Options{Password: "user"}).Load(testfixture.EncryptedPDF(t, "encrypted-objstm.pdf"))
	if err != nil || len(doc.Pages) != 1 || !strings.Contains(doc.Pages[0].Markdown, "OBJSTREAM SECRET") || doc.Pages[0].NeedsOCR {
		t.Fatalf("user extraction: %v, %v", doc, err)
	}
	doc, err = (pdfextract.Options{Password: "test-owner"}).Load(testfixture.EncryptedPDF(t, "restricted-r3.pdf"))
	if err != nil || len(doc.Pages) != 1 || !strings.Contains(doc.Pages[0].Markdown, "Permission sample") || len(doc.Pages[0].Images) != 1 {
		t.Fatalf("owner extraction: %v, %v", doc, err)
	}
	r, err := doc.Pages[0].Images[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	im, decodeErr := png.Decode(r)
	if err = r.Close(); err != nil || decodeErr != nil {
		t.Fatalf("decode=%v close=%v", decodeErr, err)
	}
	pixel := color.NRGBAModel.Convert(im.At(0, 0))
	if pixel != (color.NRGBA{R: 255, A: 255}) {
		t.Fatalf("decrypted pixel = %v", pixel)
	}
}
