package pdfraw

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestDecodeJBIG2FullPageGenericRegion(t *testing.T) {
	page := make([]byte, 19)
	binary.BigEndian.PutUint32(page[:4], 1)
	binary.BigEndian.PutUint32(page[4:8], 1)
	region := make([]byte, 26)
	copy(region, page[:8])
	copy(region[18:], []byte{3, 255, 253, 255, 2, 254, 254, 254})
	st := &Stream{Dict: Dict{
		"Width": float64(1), "Height": float64(1), "BitsPerComponent": float64(1),
	}}
	doc := &Document{opts: Options{MaxDecodedBytes: 1024}}
	for _, tc := range []struct {
		name    string
		payload []byte
		want    byte
	}{
		{name: "white", payload: []byte{0, 0, 0xff, 0xac}, want: 0xff},
		{name: "black", payload: []byte{0xff, 0xac}, want: 0x7f},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := append(jbigTestSegment(0, 48, page), jbigTestSegment(1, 38, append(region, tc.payload...))...)
			got, err := doc.decodeJBIG2(st, data, nil)
			if err != nil || !bytes.Equal(got, []byte{tc.want}) {
				t.Fatalf("got %x, err %v, want %x", got, err, tc.want)
			}
			if _, err := doc.decodeJBIG2(st, data[:len(data)-1], nil); err == nil {
				t.Fatal("truncated segment decoded successfully")
			}
		})
	}
}

func TestDecodeJBIG2MMRWithoutEndMarker(t *testing.T) {
	page := make([]byte, 19)
	binary.BigEndian.PutUint32(page[:4], 8)
	binary.BigEndian.PutUint32(page[4:8], 1)
	region := make([]byte, 19)
	copy(region, page[:8])
	region[17] = 1
	region[18] = 0x80 // One vertical-zero code, with white reference row.
	st := &Stream{Dict: Dict{
		"Width": float64(8), "Height": float64(1), "BitsPerComponent": float64(1),
	}}
	doc := &Document{opts: Options{MaxDecodedBytes: 1024}}
	data := append(jbigTestSegment(0, 48, page), jbigTestSegment(1, 39, region)...)
	got, err := doc.decodeJBIG2(st, data, nil)
	if err != nil || !bytes.Equal(got, []byte{0xff}) {
		t.Fatalf("got %x, err %v, want ff", got, err)
	}
}

func TestDecodeJBIG2ComposesOffsetRegionsInOrder(t *testing.T) {
	page := make([]byte, 19)
	binary.BigEndian.PutUint32(page[:4], 10)
	binary.BigEndian.PutUint32(page[4:8], 2)
	page[16] = 0x40 // Allow regions to choose the combination operator.
	st := &Stream{Dict: Dict{
		"Width": float64(10), "Height": float64(2), "BitsPerComponent": float64(1),
	}}
	doc := &Document{opts: Options{MaxDecodedBytes: 1024}}
	stream := jbigTestSegment(0, 48, page)
	for i, location := range []struct {
		x, y uint32
		op   byte
	}{{1, 0, 0}, {9, 1, 0}, {1, 0, 2}, {3, 0, 0}} {
		region := make([]byte, 26)
		binary.BigEndian.PutUint32(region[:4], 1)
		binary.BigEndian.PutUint32(region[4:8], 1)
		binary.BigEndian.PutUint32(region[8:12], location.x)
		binary.BigEndian.PutUint32(region[12:16], location.y)
		region[16] = location.op
		copy(region[18:], []byte{3, 255, 253, 255, 2, 254, 254, 254})
		stream = append(stream, jbigTestSegment(uint32(i+1), 38, append(region, 0xff, 0xac))...)
	}
	got, err := doc.decodeJBIG2(st, stream, nil)
	want := []byte{0xef, 0xff, 0xff, 0xbf}
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("got %x, err %v, want %x", got, err, want)
	}
}

func TestDecodeJBIG2UnknownHeightUsesFinalStripe(t *testing.T) {
	page := make([]byte, 19)
	binary.BigEndian.PutUint32(page[:4], 8)
	binary.BigEndian.PutUint32(page[4:8], 0xffffffff)
	binary.BigEndian.PutUint16(page[17:], 0x8001)
	st := &Stream{Dict: Dict{
		"Width": float64(8), "Height": float64(2), "BitsPerComponent": float64(1),
	}}
	doc := &Document{opts: Options{MaxDecodedBytes: 1024}}
	stream := jbigTestSegment(0, 48, page)
	for row := range 2 {
		region := make([]byte, 19)
		binary.BigEndian.PutUint32(region[:4], 8)
		binary.BigEndian.PutUint32(region[4:8], 1)
		binary.BigEndian.PutUint32(region[12:16], uint32(row))
		region[17] = 1
		region[18] = 0x80
		stream = append(stream, jbigTestSegment(uint32(2*row+1), 39, region)...)
		stream = append(stream, jbigTestSegment(uint32(2*row+2), 50, []byte{0, 0, 0, byte(row)})...)
	}
	got, err := doc.decodeJBIG2(st, stream, nil)
	if err != nil || !bytes.Equal(got, []byte{0xff, 0xff}) {
		t.Fatalf("got %x, err %v, want ffff", got, err)
	}
	if _, err := doc.decodeJBIG2(st, stream[:len(stream)-15], nil); err == nil {
		t.Fatal("accepted unknown height without the final stripe")
	}
}

func TestDecodeJBIG2IndeterminateRegionReadsActualRows(t *testing.T) {
	page := make([]byte, 19)
	binary.BigEndian.PutUint32(page[:4], 8)
	binary.BigEndian.PutUint32(page[4:8], 2)
	st := &Stream{Dict: Dict{
		"Width": float64(8), "Height": float64(2), "BitsPerComponent": float64(1),
	}}
	doc := &Document{opts: Options{MaxDecodedBytes: 1024}}
	region := make([]byte, 18)
	copy(region, page[:8])
	region[17] = 1
	// A white row, the Group 4 end marker, and the JBIG2 termination
	// marker with one actual row, despite the declared height of two.
	region = append(region, 0x80, 0x08, 0, 0x80, 0, 0, 0, 0, 0, 1)
	segment := jbigTestSegment(1, 38, region)
	binary.BigEndian.PutUint32(segment[7:11], 0xffffffff)
	data := append(jbigTestSegment(0, 48, page), segment...)
	data = append(data, jbigTestSegment(2, 49, nil)...)
	if got, err := doc.decodeJBIG2(st, data, nil); err != nil || !bytes.Equal(got, []byte{0xff, 0xff}) {
		t.Fatalf("got %x, err %v, want ffff", got, err)
	}
	region[len(region)-1] = 3
	segment = jbigTestSegment(1, 38, region)
	binary.BigEndian.PutUint32(segment[7:11], 0xffffffff)
	if _, err := doc.decodeJBIG2(st, append(jbigTestSegment(0, 48, page), segment...), nil); err == nil {
		t.Fatal("accepted a row count above the declared height")
	}
}

func jbigTestSegment(number uint32, kind byte, body []byte) []byte {
	data := make([]byte, 11, 11+len(body))
	binary.BigEndian.PutUint32(data[:4], number)
	data[4] = kind
	data[6] = 1
	binary.BigEndian.PutUint32(data[7:11], uint32(len(body)))
	return append(data, body...)
}

// These synthetic arithmetic streams were decoded independently with
// Poppler. The expected hashes identify the entire packed output bitmap.
func TestDecodeJBIG2ArithmeticTemplates(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flags   byte
		encoded string
		digest  string
	}{
		{name: "template-0-0", flags: 0, encoded: "03fffdff02fefefe9e67646e11b6e9a8aa316a4bd2bb5d1d4e405f9532eef6279f2cc36207983bf4" +
			"32ce7ec22627787c271a2244df798ef859cf7cb6a8c71aaf7f3e11f87f2ec5d290fb00529c891bc1" +
			"466387a39f60fb7cffac",
			digest: "a0d38a1d6ab6c7c27f24b92ab33461a765f150e9adaeda46b76ba19ce6ebe2ab"},
		{name: "template-0-1", flags: 8, encoded: "03fffdff02fefefec28641fcf437e045088a9da53d7e72a228c887668c8a1f7bfbfce4107790fd96" +
			"220a16ec5e92f624b923ffac",
			digest: "4721cb3b3964defd5b086b0c755812046ebfe2d3b51380a19d3ebb5c7b23e62b"},
		{name: "template-1-0", flags: 2, encoded: "03ff97f1c80afbba16accfed3fa773e61a15143e564aeac6007248af392f5185ba8f3e3b95311787" +
			"8130e2c387669e155d65e68cfa14478c1e941567cf3f5682a5f14fc59640e9dca2779306e3e33b99" +
			"f8a4ffac",
			digest: "e51c2d8c06e3bf1d69a7990811251ffa0e067596beefdd7ecdeb28e47b9eefa6"},
		{name: "template-1-1", flags: 10, encoded: "03ff812127b62f8c72e74b2848e7f0811a9a34e4a0481c060583c7ee93651c93619af1c52ce718fe" +
			"b8e1a46926fed89e49b0850109ffac",
			digest: "33702c2593e44b9fcbde8a520364cd5a2b86bac88f9768046ee6878aeb8477d5"},
		{name: "template-2-0", flags: 4, encoded: "02ffa3ea1faf150184585c7ad658617c6dd6ecf0ce89a8d0497b3ee7709ef2a6f0050769e0223cf0" +
			"6c63d2efb323f0ac0eabe08802eec5f6c59658e1450aa7c5438400648ee398573f64aed397ffac",
			digest: "47e6b88ea59d0108aefe47fe5957a39f6345904d0c750bab75319f50d40afa1e"},
		{name: "template-2-1", flags: 12, encoded: "02ff41b34d00d523ca44dae788fe74cdcb95e89716c80ce3db5d96850c1339cce7cd576267b55d12" +
			"c846e28b5f48ffac",
			digest: "43ed70d72331d26f647269f4d3b12739010f02d106c6561991c8fb6a9fdac475"},
		{name: "template-3-0", flags: 6, encoded: "02ff533b9ab349661f673de3c30d49f774e79f896527dd5f174a51d1b8487f8a2bfa95b7e7780ea3" +
			"1729730e04b252510edf2183b62bf53d313286c4f179f58cfb10c5c5192a13c94fdd16fd63b5aa26" +
			"dbfcffac",
			digest: "463efa169ef33a4a4417f29779d0fd1ddd1f6603d68b57d4c3b763dc0c743e74"},
		{name: "template-3-1", flags: 14, encoded: "02ff70d182a5f8e8f108d1b02fd887c58e6474fa3c2fb75760c3467d8c0ba05eed4fb2b752f42964" +
			"80ca8297cca39261e65b27a9efb6caf028acc7c846f79f22f6739b896ee805ffac",
			digest: "0db09d61a7481799a522f87c42570451ddaaf71ca99904bde2cff13a0830a3e9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := hex.DecodeString(tc.encoded)
			if err != nil {
				t.Fatal(err)
			}
			header := make([]byte, 18)
			header[17] = tc.flags
			decoded, err := decodeJBIGRegion(append(header, encoded...), 37, 21, 1024, false)
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256(decoded)
			if got := hex.EncodeToString(digest[:]); got != tc.digest {
				t.Fatalf("got %s, want %s", got, tc.digest)
			}
		})
	}
}
