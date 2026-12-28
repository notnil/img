package jxl

import (
	"encoding/binary"
	"errors"
	"slices"
)

// ErrFormat reports data that is not JPEG XL at all.
var ErrFormat = errors.New("not a JPEG XL file")

const containerStart = "\x00\x00\x00\x0cJXL \r\n\x87\n"

// Codestream finds the codestream in a file, which may be nothing else. With
// partial set the file may be cut short.
func Codestream(data []byte, partial bool) ([]byte, error) {
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0x0a {
		return data, nil
	}
	if len(data) < len(containerStart) || string(data[:len(containerStart)]) != containerStart {
		return nil, ErrFormat
	}
	errBox := errors.New("bad container")
	type part struct {
		index uint32
		data  []byte
	}
	var parts []part
	for data = data[len(containerStart):]; len(data) >= 8; {
		size, header := uint64(binary.BigEndian.Uint32(data)), uint64(8)
		kind := string(data[4:8])
		if size == 1 && len(data) >= 16 {
			size, header = binary.BigEndian.Uint64(data[8:]), 16
		} else if size == 0 {
			size = uint64(len(data))
		}
		if size > uint64(len(data)) && partial {
			size = uint64(len(data))
		}
		if size < header || size > uint64(len(data)) {
			return nil, errBox
		}
		body := data[header:size]
		data = data[size:]
		switch kind {
		case "jxlc":
			return body, nil
		case "jxlp":
			if len(body) < 4 {
				return nil, errBox
			}
			parts = append(parts, part{binary.BigEndian.Uint32(body) &^ (1 << 31), body[4:]})
		}
	}
	if len(parts) == 0 {
		return nil, errBox
	}
	slices.SortStableFunc(parts, func(a, b part) int { return int(a.index) - int(b.index) })
	var out []byte
	for i, p := range parts {
		if p.index != uint32(i) {
			if partial {
				break
			}
			return nil, errBox
		}
		out = append(out, p.data...)
	}
	return out, nil
}
