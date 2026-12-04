package pdfraw

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/juliosouzam/pdf-extract/internal/testfixture"
)

func TestR3DecryptsStringsAndFilteredStreams(t *testing.T) {
	for _, tt := range []struct {
		name, password, title, body string
		compressedInfo              bool
	}{
		{"encrypted-objstm.pdf", "user", "OBJSTREAM SECRET TITLE", "OBJSTREAM SECRET", true},
		{"restricted-r3.pdf", "test-owner", "Restricted fixture", "Permission sample", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := testfixture.EncryptedPDF(t, tt.name)
			doc, err := Open(path, Options{Password: tt.password})
			if err != nil {
				t.Fatal(err)
			}
			if doc.opts.Password != "" {
				t.Fatal("document retained its authentication password")
			}
			info, err := doc.Resolve(doc.trailer["Info"])
			if err != nil {
				t.Fatal(err)
			}
			if got := string(AsDict(info)["Title"].([]byte)); got != tt.title {
				t.Fatalf("title = %q", got)
			}
			infoRef := doc.trailer["Info"].(Ref)
			if compressed := doc.entries[infoRef.Num].kind == _xrefCompressed; compressed != tt.compressedInfo {
				t.Fatalf("Info compressed = %t, want %t", compressed, tt.compressedInfo)
			}
			pages, err := doc.Pages()
			if err != nil || len(pages) != 1 {
				t.Fatalf("pages = %d, err = %v", len(pages), err)
			}
			stream, err := doc.Resolve(pages[0].Contents)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := doc.Decode(stream.(*Stream))
			if err != nil || !bytes.Contains(decoded, []byte(tt.body)) {
				t.Fatalf("content = %q, err = %v", decoded, err)
			}
		})
	}
}

func TestR3ReaderAtDecryptsStreamPayloadOnDemand(t *testing.T) {
	path := testfixture.EncryptedPDF(t, "restricted-r3.pdf")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := OpenReaderAt(bytes.NewReader(data), int64(len(data)), Options{Password: "test-owner"})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := doc.Pages()
	if err != nil || len(pages) != 1 {
		t.Fatalf("pages = %d, err = %v", len(pages), err)
	}
	streamValue, err := doc.Resolve(pages[0].Contents)
	if err != nil {
		t.Fatal(err)
	}
	stream := streamValue.(*Stream)
	if stream.Data != nil {
		t.Fatal("encrypted stream payload loaded before Decode")
	}
	decoded, err := doc.Decode(stream)
	if err != nil || !bytes.Contains(decoded, []byte("Permission sample")) {
		t.Fatalf("decoded = %q, err = %v", decoded, err)
	}
}

func TestR3PermissionsAndPasswordErrors(t *testing.T) {
	for _, tt := range []struct {
		name, password string
		want           error
	}{
		{"encrypted-objstm.pdf", "", ErrPasswordRequired},
		{"encrypted-objstm.pdf", "wrong", ErrPasswordIncorrect},
		{"restricted-r3.pdf", "", ErrPermissionDenied},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := testfixture.EncryptedPDF(t, tt.name)
			if _, err := Open(path, Options{Password: tt.password}); !errors.Is(err, tt.want) || !errors.Is(err, ErrEncrypted) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestUnsupportedEncryptionRevision(t *testing.T) {
	path := testfixture.EncryptedPDF(t, "restricted-r3.pdf")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Replace(data, []byte("/R 3"), []byte("/R 4"), 1)
	if bytes.Equal(data, other) {
		t.Fatal("fixture is missing encryption revision")
	}
	if _, err := OpenBytes(other, Options{}); !errors.Is(err, ErrUnsupportedCipher) || !errors.Is(err, ErrEncrypted) {
		t.Fatalf("unsupported revision = %v", err)
	}
}

func TestEncryptedObjectByteBudget(t *testing.T) {
	s := pdfSecurity{remaining: 4}
	if _, err := s.decryptIndirect(Array{[]byte("ab"), []byte("cde")}, Ref{Num: 1}); !errors.Is(err, ErrLimit) {
		t.Fatalf("oversized payload = %v", err)
	}
	if s.remaining != 4 {
		t.Fatal("failed object consumed a partial budget")
	}
	stream := &Stream{Dict: Dict{"Type": Name("XRef")}, Data: []byte("clear xref bytes")}
	value, err := s.decryptIndirect(stream, Ref{Num: 2})
	if err != nil || string(value.(*Stream).Data) != "clear xref bytes" || s.remaining != 4 {
		t.Fatal("xref stream was decrypted")
	}
}
