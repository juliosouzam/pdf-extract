package docx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

// Bound central-directory metadata before archive/zip allocates a File per
// record. DOCX ingestion accepts a single ZIP32 volume. The CLI file limit
// is smaller than the offset range of ZIP32.
func checkDirectory(src io.ReaderAt, size int64) error {
	const footerSize = 22
	if size < footerSize {
		return errors.New("truncated DOCX package")
	}
	// Most documents have no comment. Search farther back only if necessary.
	tail := make([]byte, footerSize)
	if _, err := src.ReadAt(tail, size-footerSize); err != nil {
		return err
	}
	footer := tail
	if !bytes.HasPrefix(tail, []byte("PK\x05\x06")) || binary.LittleEndian.Uint16(tail[20:]) != 0 {
		tail = make([]byte, min(size, footerSize+65535))
		if _, err := src.ReadAt(tail, size-int64(len(tail))); err != nil {
			return err
		}
		footer = nil
		for i := len(tail) - footerSize; i >= 0; i-- {
			if tail[i] == 'P' && bytes.HasPrefix(tail[i:], []byte("PK\x05\x06")) &&
				int(binary.LittleEndian.Uint16(tail[i+20:])) == len(tail)-i-footerSize {
				footer = tail[i:]
				break
			}
		}
		if footer == nil {
			return errors.New("missing DOCX central directory")
		}
	}
	u16, u32 := binary.LittleEndian.Uint16, binary.LittleEndian.Uint32
	records := int(u16(footer[10:]))
	start, length := int64(u32(footer[16:])), int64(u32(footer[12:]))
	if u32(footer[4:]) != 0 || int(u16(footer[8:])) != records || records > _maxEntries ||
		length > 4<<20 || start+length != size-int64(len(footer)) {
		return errors.New("DOCX directory exceeds limits or is not single-volume ZIP32")
	}
	index := make([]byte, length)
	if _, err := src.ReadAt(index, start); err != nil {
		return err
	}
	const entrySize = 46
	for range records {
		if len(index) < entrySize || !bytes.HasPrefix(index, []byte("PK\x01\x02")) {
			return errors.New("invalid DOCX central directory record")
		}
		n := entrySize + int(u16(index[28:])) + int(u16(index[30:])) + int(u16(index[32:]))
		if n > len(index) {
			return errors.New("truncated DOCX central directory record")
		}
		index = index[n:]
	}
	if len(index) != 0 {
		return errors.New("inconsistent DOCX central directory count")
	}
	return nil
}
