package testfixture

import (
	"testing"
)

// InlinePDF places one grayscale inline image after a line of native text.
func InlinePDF(t testing.TB) string {
	t.Helper()
	doc := pdfFile{}
	doc.add("<< /Type /Catalog /Pages 2 0 R >>")
	doc.add("<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 200 200] >>")
	doc.add("<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>")
	doc.add("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	doc.add(stream("", []byte("BT /F1 12 Tf 20 160 Td (Texto nativo) Tj ET\nq 8 0 0 8 20 125 cm BI /W 1 /H 1 /BPC 8 /CS /G ID \x00 EI Q")))
	return writeTemp(t, "inline.pdf", doc.bytes())
}
