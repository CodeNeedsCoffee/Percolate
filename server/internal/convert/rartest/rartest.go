// Package rartest writes small uncompressed RAR 4 archives for tests.
package rartest

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
)

// File is one entry.
type File struct {
	Name string
	Body []byte
}

func block(kind byte, flags uint16, fields, data []byte) []byte {
	head := []byte{kind}
	head = binary.LittleEndian.AppendUint16(head, flags)
	head = binary.LittleEndian.AppendUint16(head, uint16(7+len(fields)))
	head = append(head, fields...)
	out := binary.LittleEndian.AppendUint16(nil, uint16(crc32.ChecksumIEEE(head)))
	return append(append(out, head...), data...)
}

// Build returns an archive holding the files.
func Build(files ...File) []byte {
	var out bytes.Buffer
	out.WriteString("Rar!\x1a\x07\x00")
	out.Write(block(0x73, 0, make([]byte, 6), nil))
	for _, f := range files {
		le := binary.LittleEndian
		var h []byte
		h = le.AppendUint32(h, uint32(len(f.Body))) // packed
		h = le.AppendUint32(h, uint32(len(f.Body))) // unpacked
		h = append(h, 3)                            // Unix
		h = le.AppendUint32(h, crc32.ChecksumIEEE(f.Body))
		h = le.AppendUint32(h, 0x58000000) // date
		h = append(h, 29, 0x30)            // version, stored
		h = le.AppendUint16(h, uint16(len(f.Name)))
		h = le.AppendUint32(h, 0o100644)
		h = append(h, f.Name...)
		out.Write(block(0x74, 0x8000, h, f.Body))
	}
	out.Write(block(0x7b, 0x4000, nil, nil))
	return out.Bytes()
}
