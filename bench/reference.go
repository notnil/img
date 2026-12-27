package main

import (
	"bytes"
	"fmt"
	"image"
	stdpng "image/png"
	"os"
	"os/exec"
	"path/filepath"
)

type refFile struct {
	name  string
	data  []byte
	lossy bool
}

// refCache holds files made by reference.py with the C reference encoders.
var refDir = os.Getenv("BENCH_REF")

// referenceFiles returns the encoded files every decoder is timed on.
func referenceFiles(format, name string, raw []byte, src image.Image) []refFile {
	if format == "png" {
		return []refFile{{"source file", raw, false}}
	}
	var out []refFile
	files, _ := filepath.Glob(filepath.Join(refDir, format, name+".*"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		set := filepath.Ext(f)[1:]
		out = append(out, refFile{set, data, len(set) > 0 && set[0] == 'q'})
	}
	return out
}

// referenceDecode decodes data with a C library, by way of reference.py, so
// that encoders are never judged by a decoder from the same author.
func referenceDecode(format string, data []byte) (image.Image, error) {
	if format == "png" {
		return stdpng.Decode(bytes.NewReader(data))
	}
	cmd := exec.Command("python3", "reference.py", "decode", format)
	cmd.Stdin = bytes.NewReader(data)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%v: %s", err, lastLine(errb.Bytes()))
	}
	return stdpng.Decode(&out)
}

func lastLine(b []byte) []byte {
	b = bytes.TrimSpace(b)
	return b[bytes.LastIndexByte(b, '\n')+1:]
}
