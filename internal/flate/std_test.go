package flate

import (
	"bytes"
	"compress/flate"
	"io"
)

func newStd(in []byte) io.Reader { return flate.NewReader(bytes.NewReader(in)) }
