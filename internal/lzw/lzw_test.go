package lzw

import (
	"bytes"
	stdlzw "compress/lzw"
	"io"
	"math/rand"
	"testing"
)

func samples() [][]byte {
	r := rand.New(rand.NewSource(1))
	out := [][]byte{{}, {1}, {1, 1}, {1, 1, 1}, []byte("abababababababababa")}
	for _, n := range []int{100, 4000, 100000} {
		noise, runs, mix := make([]byte, n), make([]byte, n), make([]byte, n)
		r.Read(noise)
		for i := range runs {
			runs[i] = byte(i / 700)
			mix[i] = byte(r.Intn(5) + i/9000)
		}
		out = append(out, noise, runs, mix)
	}
	return out
}

func TestTIFF(t *testing.T) {
	for i, s := range samples() {
		enc := EncodeTIFF(nil, s)
		got := make([]byte, len(s))
		n, err := DecodeTIFF(got, enc)
		if err != nil || n != len(s) || !bytes.Equal(got, s) {
			t.Fatalf("sample %d: %d of %d, %v", i, n, len(s), err)
		}
		// The end code must be where decoders expect it.
		big := make([]byte, len(s)+10)
		if n, err := DecodeTIFF(big, enc); err != nil || n != len(s) {
			t.Fatalf("sample %d: end code: %d of %d, %v", i, n, len(s), err)
		}
	}
}

func TestGIF(t *testing.T) {
	for i, s := range samples() {
		for _, lw := range []int{2, 4, 8} {
			d := bytes.Clone(s)
			for k := range d {
				d[k] &= 1<<lw - 1
			}
			enc := EncodeGIF(nil, d, lw, true)
			got := make([]byte, len(d)+3)
			n, err := DecodeGIF(got, enc.B, lw)
			if err != nil || !bytes.Equal(got[:n], d) {
				t.Fatalf("sample %d width %d: %d of %d, %v", i, lw, n, len(d), err)
			}
			ref, err := io.ReadAll(stdlzw.NewReader(bytes.NewReader(enc.B), stdlzw.LSB, lw))
			if err != nil || !bytes.Equal(ref, d) {
				t.Fatalf("sample %d width %d: stdlib: %v", i, lw, err)
			}
			var b bytes.Buffer
			w := stdlzw.NewWriter(&b, stdlzw.LSB, lw)
			w.Write(d)
			w.Close()
			n, err = DecodeGIF(got, b.Bytes(), lw)
			if err != nil || !bytes.Equal(got[:n], d) {
				t.Fatalf("sample %d width %d: from stdlib: %d of %d, %v", i, lw, n, len(d), err)
			}
		}
	}
}

func FuzzDecode(f *testing.F) {
	for _, s := range samples() {
		s = s[:min(len(s), 2000)]
		f.Add(EncodeTIFF(nil, s))
		f.Add(EncodeGIF(nil, s, 8, true).B)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		buf := make([]byte, 1<<16)
		DecodeTIFF(buf, in)
		for lw := 1; lw <= 8; lw++ {
			DecodeGIF(buf, in, lw)
		}
	})
}

func TestAppend(t *testing.T) {
	d := samples()[13]
	for _, cut := range []int{1, 777, 50000} {
		b := EncodeGIF(nil, d[:cut], 8, false)
		b.Append(EncodeGIF(nil, d[cut:cut+3], 8, false))
		b.Append(EncodeGIF(nil, d[cut+3:], 8, true))
		got := make([]byte, len(d)+1)
		if n, err := DecodeGIF(got, b.B, 8); err != nil || !bytes.Equal(got[:n], d) {
			t.Fatalf("cut %d: %d bytes, %v", cut, n, err)
		}
	}
}
