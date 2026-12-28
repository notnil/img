package jxl

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func FuzzDecode(f *testing.F) {
	files, _ := filepath.Glob(os.Getenv("IMG_CORPUS") + "/jxl/*/*.jxl")
	for _, p := range files {
		if s, err := os.Stat(p); err == nil && s.Size() < 4000 {
			b, err := os.ReadFile(p)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(b)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err != nil || c.Width*c.Height > 1<<16 {
			return
		}
		start := time.Now()
		DecodeBytes(data)
		DecodeAll(bytes.NewReader(data))
		if d := time.Since(start); d > 4*time.Second {
			t.Errorf("took %v", d)
		}
	})
}
