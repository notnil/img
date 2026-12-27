package flate

import (
	"bytes"
	"compress/zlib"
	"hash/adler32"
	"io"
	"math/rand"
	"testing"
)

func samples() map[string][]byte {
	r := rand.New(rand.NewSource(1))
	m := map[string][]byte{"empty": nil, "one": {7}, "short": []byte("abcabcabcabc")}
	noise := make([]byte, 700000)
	r.Read(noise)
	m["noise"] = noise
	m["zero"] = make([]byte, 1300000)
	mix := make([]byte, 1500000)
	for i := range mix {
		switch i >> 12 & 3 {
		case 0:
			mix[i] = byte(r.NormFloat64() * 3)
		case 1:
			mix[i] = byte(i)
		case 2:
			mix[i] = mix[max(0, i-1-i>>13&63)]
		default:
			mix[i] = byte(r.ExpFloat64() * 9)
		}
	}
	m["mix"] = mix
	skew := make([]byte, 200000)
	for i := range skew {
		skew[i] = byte(min(255, int(r.ExpFloat64()*r.ExpFloat64()*r.ExpFloat64()*4)))
	}
	m["skew"] = skew
	return m
}

func inflateAll(in []byte, size, step int) ([]byte, error) {
	p, err := ZlibHeader(in)
	if err != nil {
		return nil, err
	}
	var z Inflater
	z.Reset(p)
	buf := make([]byte, size)
	w := 0
	for end := min(step, size); ; end = min(end+step, size) {
		w, err = z.Inflate(buf[:end], w)
		if err != nil {
			return buf[:w], err
		}
		if z.Done() {
			return buf[:w], nil
		}
		if end == size {
			return buf[:w], ErrTooLong
		}
	}
}

func TestRoundTrip(t *testing.T) {
	for name, data := range samples() {
		for l := Store; l <= Best; l++ {
			out := Compress(nil, data, l, 0)
			zr, err := zlib.NewReader(bytes.NewReader(out))
			if err != nil {
				t.Fatal(name, l, err)
			}
			got, err := io.ReadAll(zr)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%s level %d: stdlib disagrees: %v", name, l, err)
			}
			for _, step := range []int{len(data) + 1, 1000, 70001} {
				got, err = inflateAll(out, len(data), step)
				if err != nil || !bytes.Equal(got, data) {
					t.Fatalf("%s level %d step %d: %v (%d of %d)", name, l, step, err, len(got), len(data))
				}
			}
			t.Logf("%s level %d: %d -> %d", name, l, len(data), len(out))
		}
	}
}

func TestInflateStdlib(t *testing.T) {
	for name, data := range samples() {
		for _, l := range []int{1, 6, 9, zlib.HuffmanOnly} {
			var b bytes.Buffer
			w, _ := zlib.NewWriterLevel(&b, l)
			w.Write(data)
			w.Close()
			got, err := inflateAll(b.Bytes(), len(data), 33333)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("%s level %d: %v", name, l, err)
			}
		}
	}
}

func TestAdler(t *testing.T) {
	for name, data := range samples() {
		for n := 0; n < min(len(data), 200); n++ {
			if Adler32(1, data[:n]) != adler32.Checksum(data[:n]) {
				t.Fatal(name, n)
			}
		}
		if Adler32(1, data) != adler32.Checksum(data) {
			t.Fatal(name)
		}
		if n := len(data); n > 10 {
			k := n / 3
			if adlerCombine(Adler32(1, data[:k]), Adler32(1, data[k:]), n-k) != adler32.Checksum(data) {
				t.Fatal("combine")
			}
		}
	}
	ff := bytes.Repeat([]byte{255}, 100000)
	if Adler32(1, ff) != adler32.Checksum(ff) {
		t.Fatal("ff")
	}
}

func FuzzInflate(f *testing.F) {
	for _, d := range samples() {
		d = d[:min(len(d), 3000)]
		for l := Store; l <= Best; l++ {
			f.Add(Compress(nil, d, l, 1)[2:])
		}
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		std, stdErr := io.ReadAll(io.LimitReader(newStd(in), 1<<20))
		var z Inflater
		z.Reset(in)
		buf := make([]byte, 1<<20)
		w, err := z.Inflate(buf, 0)
		if stdErr == nil && len(std) < 1<<20 {
			if err != nil || !bytes.Equal(std, buf[:w]) {
				t.Fatalf("stdlib accepts %d bytes, got %d, %v", len(std), w, err)
			}
		} else if stdErr != nil && err == nil && z.Done() {
			t.Fatalf("accepted a stream stdlib rejects: %v", stdErr)
		}
	})
}
