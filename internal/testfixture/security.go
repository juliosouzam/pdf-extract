package testfixture

// This file builds two tiny Standard R3 fixtures. The encryption vectors are
// fixed values captured from the original synthetic fixtures. The only runtime
// crypto left here is object-level RC4, which protects the strings and streams
// assembled below.

import (
	"bytes"
	"crypto/md5"
	"crypto/rc4"
	"encoding/hex"
	"fmt"
	"testing"
)

type securityVector struct {
	id, owner, user, key string
	permissions          int
	title, body          string
	compressedInfo       bool
	withImage            bool
}

func EncryptedPDF(t testing.TB, name string) string {
	t.Helper()
	v, ok := securityVectorFor(name)
	if !ok {
		t.Fatalf("unknown encrypted fixture %q", name)
	}
	return writeTemp(t, name, buildSecurityPDF(v))
}

func securityVectorFor(name string) (securityVector, bool) {
	switch name {
	case "encrypted-objstm.pdf":
		return securityVector{
			id:          "fa9e07a69e600ddc465a6666d773e02a",
			owner:       "0ba3835f88f90388e74e54584125ce142be0de24c6b0d37746e075b891756671",
			user:        "d934e014f6978cce515b19e2dec410f100000000000000000000000000000000",
			key:         "a6febb7cd881891c1046e61809a436ec",
			permissions: -1028, title: "OBJSTREAM SECRET TITLE", body: "OBJSTREAM SECRET", compressedInfo: true,
		}, true
	case "restricted-r3.pdf":
		return securityVector{
			id:          "8ad6c2593f675daa136a7907ab900406",
			owner:       "b5333f43d8db8609354ad5d021e6cf6703629b68c1e41255865ff1de3284b3d2",
			user:        "bc6d4ef7ab0fcc6ef8ef5421654650b300000000000000000000000000000000",
			key:         "493e4c6ea746a4ba8e88fb33753bd22a",
			permissions: -1044, title: "Restricted fixture", body: "Permission sample", withImage: true,
		}, true
	default:
		return securityVector{}, false
	}
}

func buildSecurityPDF(v securityVector) []byte {
	keyBytes, err := hex.DecodeString(v.key)
	if err != nil || len(keyBytes) != md5.Size {
		panic("invalid test vector")
	}
	key := [md5.Size]byte(keyBytes)
	const xrefID = 10
	rows := make([]byte, 7*(xrefID+1))
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	add := func(number int, body string) {
		xrefEntry(rows, number, 1, out.Len(), 0)
		writeObject(&out, number, body)
	}
	encryptStream := func(number int, dict string, plain []byte) {
		add(number, stream(dict+" /Filter /FlateDecode", objectCrypt(key, number, flateData(plain))))
	}
	resources := "/Font << /F1 4 0 R >>"
	content := fmt.Sprintf("BT /F1 12 Tf 20 100 Td %s Tj ET\n", literal(v.body))
	if v.withImage {
		resources += " /XObject << /Im1 6 0 R >>"
		content += "q 20 0 0 20 20 40 cm /Im1 Do Q\n"
	}
	add(1, "<< /Type /Catalog /Pages 2 0 R >>")
	add(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 200 200] >>")
	add(3, "<< /Type /Page /Parent 2 0 R /Resources << "+resources+" >> /Contents 5 0 R >>")
	add(4, font("Helvetica"))
	encryptStream(5, "", []byte(content))
	if v.withImage {
		add(6, stream("/Type /XObject /Subtype /Image /Width 1 /Height 1 /ColorSpace /DeviceRGB /BitsPerComponent 8", objectCrypt(key, 6, []byte{255, 0, 0})))
	}
	if v.compressedInfo {
		// Strings in an object stream are encrypted by the containing stream.
		encryptStream(8, "/Type /ObjStm /N 1 /First 4", []byte("7 0 << /Title "+literal(v.title)+" >>"))
		xrefEntry(rows, 7, 2, 8, 0)
	} else {
		add(7, fmt.Sprintf("<< /Title <%x> >>", objectCrypt(key, 7, []byte(v.title))))
	}
	add(9, fmt.Sprintf("<< /Filter /Standard /V 2 /Length 128 /R 3 /O <%s> /U <%s> /P %d >>", v.owner, v.user, v.permissions))
	return finishXRefStream(&out, rows, fmt.Sprintf("/Info 7 0 R /Encrypt 9 0 R /ID [<%s><%s>]", v.id, v.id))
}

func objectCrypt(key [16]byte, number int, input []byte) []byte {
	var material [21]byte
	copy(material[:], key[:])
	material[16], material[17], material[18] = byte(number), byte(number>>8), byte(number>>16)
	objectKey := md5.Sum(material[:])
	cipher, _ := rc4.NewCipher(objectKey[:])
	output := bytes.Clone(input)
	cipher.XORKeyStream(output, output)
	return output
}
