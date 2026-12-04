// The legacy Standard handler is used only for reading V=2, R=3, 128-bit
// documents. The algorithms and permission bits are defined in ISO 32000-1,
// sections 7.6.2 and 7.6.3.
package pdfraw

import (
	"bytes"
	"crypto/fips140"
	"crypto/md5"
	"crypto/rc4"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
)

var _passwordPadding = [32]byte{
	0x28, 0xbf, 0x4e, 0x5e, 0x4e, 0x75, 0x8a, 0x41, 0x64, 0x00, 0x4e, 0x56, 0xff, 0xfa, 0x01, 0x08,
	0x2e, 0x2e, 0x00, 0xb6, 0xd0, 0x68, 0x3e, 0x80, 0x2f, 0x0c, 0xa9, 0xfe, 0x64, 0x53, 0x69, 0x7a,
}

type pdfSecurity struct {
	key       [md5.Size]byte
	remaining int64 // Encoded payloads of distinct objects cannot exceed the input.
	charged   map[Ref]bool
}

func (d *Document) configureSecurity(password string) error {
	if fips140.Enforced() {
		return fmt.Errorf("%w: %w: RC4 is unavailable under strict FIPS enforcement", ErrEncrypted, ErrUnsupportedCipher)
	}
	value := d.trailer["Encrypt"]
	if ref, ok := value.(Ref); ok {
		entry, exists := d.entries[ref.Num]
		if !exists || entry.kind != _xrefInUse || entry.gen != ref.Gen {
			return fmt.Errorf("%w: encryption dictionary must be an uncompressed object", ErrEncrypted)
		}
		var err error
		value, err = d.get(ref) // The dictionary itself is clear and will be cached.
		if err != nil {
			return fmt.Errorf("%w: encryption dictionary: %w", ErrEncrypted, err)
		}
	}
	enc, _ := value.(Dict)
	if AsName(enc["Filter"]) != "Standard" || AsFloat(enc["V"]) != 2 ||
		AsFloat(enc["R"]) != 3 || AsFloat(enc["Length"]) != 128 {
		return fmt.Errorf("%w: %w", ErrEncrypted, ErrUnsupportedCipher)
	}
	o, _ := enc["O"].([]byte)
	u, _ := enc["U"].([]byte)
	p, err := integer(enc["P"])
	ids := AsArray(d.trailer["ID"])
	if len(o) != 32 || len(u) != 32 || err != nil || len(ids) == 0 {
		return fmt.Errorf("%w: invalid Standard R3 encryption dictionary or file ID", ErrEncrypted)
	}
	id, ok := ids[0].([]byte)
	if !ok || len(id) == 0 {
		return fmt.Errorf("%w: invalid file ID", ErrEncrypted)
	}
	var padded [32]byte
	n := copy(padded[:], password)
	copy(padded[n:], _passwordPadding[:])

	// Authenticate the supplied credential as owner, then as user. Only an
	// authenticated owner can export content when user permission bit 5 is clear.
	userFromOwner := [32]byte(o)
	rc4Rounds(userFromOwner[:], strengthened(md5.Sum(padded[:])))
	key := fileKey(userFromOwner, o, p, id)
	if !matchesUser(key, u, id) {
		key = fileKey(padded, o, p, id)
		if !matchesUser(key, u, id) {
			if password == "" {
				return fmt.Errorf("%w: %w", ErrEncrypted, ErrPasswordRequired)
			}
			return fmt.Errorf("%w: %w", ErrEncrypted, ErrPasswordIncorrect)
		}
		if uint32(p)&(1<<4) == 0 {
			return fmt.Errorf("%w: %w", ErrEncrypted, ErrPermissionDenied)
		}
	}
	d.security = &pdfSecurity{key: key, remaining: int64(d.fileSize())}
	if d.source != nil {
		d.security.charged = make(map[Ref]bool)
	}
	return nil
}

func strengthened(hash [md5.Size]byte) [md5.Size]byte {
	for range 50 {
		hash = md5.Sum(hash[:])
	}
	return hash
}

func fileKey(padded [32]byte, o []byte, permissions int, id []byte) [md5.Size]byte {
	var p [4]byte
	binary.LittleEndian.PutUint32(p[:], uint32(permissions))
	h := md5.New()
	h.Write(padded[:])
	h.Write(o)
	h.Write(p[:])
	h.Write(id)
	var key [md5.Size]byte
	h.Sum(key[:0])
	return strengthened(key)
}

func matchesUser(key [md5.Size]byte, u, id []byte) bool {
	h := md5.New()
	h.Write(_passwordPadding[:])
	h.Write(id)
	var expected [md5.Size]byte
	h.Sum(expected[:0])
	rc4Rounds(expected[:], key)
	return subtle.ConstantTimeCompare(expected[:], u[:md5.Size]) == 1
}

// Each round XORs an independent keystream. The same operation applies to
// the owner entry in reverse and the user verifier in forward order.
func rc4Rounds(value []byte, key [md5.Size]byte) {
	for i := range 20 {
		var round [md5.Size]byte
		for j, b := range key {
			round[j] = b ^ byte(i)
		}
		cipher, _ := rc4.NewCipher(round[:]) // Fixed valid key length of 16 bytes.
		cipher.XORKeyStream(value, value)
	}
}

func (s *pdfSecurity) decryptIndirect(value Value, ref Ref) (Value, error) {
	if stream, ok := value.(*Stream); ok && AsName(stream.Dict["Type"]) == "XRef" {
		return value, nil // Cross-reference streams and their trailer entries are always clear.
	}
	// An image reader may run later, under a different caller's FIPS scope.
	if fips140.Enforced() {
		return nil, fmt.Errorf("%w: %w: RC4 is unavailable under strict FIPS enforcement", ErrEncrypted, ErrUnsupportedCipher)
	}
	var material [md5.Size + 5]byte
	copy(material[:], s.key[:])
	material[16], material[17], material[18] = byte(ref.Num), byte(ref.Num>>8), byte(ref.Num>>16)
	binary.LittleEndian.PutUint16(material[19:], uint16(ref.Gen))
	key := md5.Sum(material[:])
	remaining := s.remaining
	reserve := func(size int64) error {
		if s.charged[ref] {
			return nil
		}
		if size > remaining {
			return fmt.Errorf("%w: encrypted object payloads exceed input size", ErrLimit)
		}
		remaining -= size
		return nil
	}
	decrypt := func(data []byte) ([]byte, error) {
		if err := reserve(int64(len(data))); err != nil {
			return nil, err
		}
		plain := bytes.Clone(data)
		cipher, _ := rc4.NewCipher(key[:]) // Each string or stream resets the object cipher.
		cipher.XORKeyStream(plain, plain)
		return plain, nil
	}
	lazy := func(stream *Stream) error {
		if err := reserve(int64(stream.encodedSize)); err != nil {
			return err
		}
		load := stream.load
		stream.load = func() ([]byte, error) {
			if fips140.Enforced() {
				return nil, fmt.Errorf("%w: %w: RC4 is unavailable under strict FIPS enforcement", ErrEncrypted, ErrUnsupportedCipher)
			}
			data, err := load()
			if err != nil {
				return nil, err
			}
			cipher, _ := rc4.NewCipher(key[:])
			cipher.XORKeyStream(data, data)
			return data, nil
		}
		return nil
	}
	value, err := decryptPDFValue(value, decrypt, lazy)
	if err == nil {
		s.remaining = remaining
		if s.charged != nil {
			s.charged[ref] = true
		}
	}
	return value, err
}

// References are left intact. Their targets use their own object keys.
// Container depth is already bounded by the parser.
func decryptPDFValue(value Value, decrypt func([]byte) ([]byte, error), lazy func(*Stream) error) (Value, error) {
	var err error
	switch v := value.(type) {
	case []byte:
		return decrypt(v)
	case Array:
		for i, item := range v {
			if v[i], err = decryptPDFValue(item, decrypt, lazy); err != nil {
				return nil, err
			}
		}
	case Dict:
		isSignature := AsName(v["Type"]) == "Sig" || AsName(v["Type"]) == "DocTimeStamp"
		for k, item := range v {
			if k == "Contents" && isSignature {
				continue // The digital signature byte string is stored in the clear.
			}
			if v[k], err = decryptPDFValue(item, decrypt, lazy); err != nil {
				return nil, err
			}
		}
	case *Stream:
		if _, err = decryptPDFValue(v.Dict, decrypt, lazy); err != nil {
			return nil, err
		}
		if v.load != nil {
			return v, lazy(v)
		}
		if v.Data, err = decrypt(v.Data); err != nil {
			return nil, err
		}
	}
	return value, nil
}
