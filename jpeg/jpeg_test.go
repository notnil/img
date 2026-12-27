package jpeg

import (
	"bytes"
	"image"
	stdjpeg "image/jpeg"
	"math/rand"
	"reflect"
	"runtime"
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func TestKernels(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for iter := range 20000 {
		var b [64]int16
		n := r.Intn(64)
		for range n {
			switch iter % 3 {
			case 0:
				b[r.Intn(64)] = int16(r.Intn(400) - 200)
			case 1:
				b[r.Intn(64)] = int16(r.Intn(4000) - 2000)
			default:
				b[r.Intn(64)] = int16(r.Uint32())
			}
		}
		if nonzero(&b) != nonzeroScalar(&b) {
			t.Fatal("nonzero")
		}
		x, y := make([]byte, 9*10), make([]byte, 9*10)
		idct(x, 11, &b)
		idctScalar(y, 11, &b)
		if !bytes.Equal(x, y) {
			t.Fatalf("idct iter %d: %v", iter, b)
		}
		src := make([]byte, 80)
		for i := range src {
			src[i] = byte(r.Uint32())
			if iter%2 == 0 {
				src[i] = 100 + src[i]&31
			}
			if iter%7 == 0 {
				src[i] = src[i] & 1 * 255
			}
		}
		var steps [64]uint8
		for i := range steps {
			steps[i] = uint8(1 + r.Intn(255))
			if iter%4 == 0 {
				steps[i] = 1
			}
		}
		var q quantizer
		q.init(&steps)
		var c, d [64]int16
		fdct(&c, src, 9, &q)
		fdctScalar(&d, src, 9, &q)
		if c != d {
			t.Fatalf("fdct iter %d:\n%v\n%v", iter, c, d)
		}
	}
	src := make([]byte, 4*2000)
	r.Read(src)
	n := len(src) / 4
	var a, b [3][]byte
	for i := range 3 {
		a[i], b[i] = make([]byte, n), make([]byte, n)
	}
	convertRow(a[0], a[1], a[2], src, n)
	convertRowScalar(b[0], b[1], b[2], src, n)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("convertRow")
	}
}

func TestRoundTrip(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {7, 3}, {16, 16}, {33, 40}, {200, 61}, {701, 499}} {
		for name, m := range testimg.All(size[0], size[1]) {
			for i, o := range []*Options{nil, {Quality: 95, Subsampling: Subsample444}, {Quality: 90, Subsampling: Subsample422, Optimize: true}, {Quality: 85, Progressive: true}, {Quality: 100, Subsampling: Subsample444, Progressive: true}} {
				if size[0] > 500 && name != "RGBA" && name != "Gray" {
					continue
				}
				var b bytes.Buffer
				if err := Encode(&b, m, o); err != nil {
					t.Fatal(name, err)
				}
				ref, err := stdjpeg.Decode(bytes.NewReader(b.Bytes()))
				if err != nil {
					t.Fatalf("%s %v option %d: stdlib: %v", name, size, i, err)
				}
				got, err := DecodeBytes(b.Bytes())
				if err != nil {
					t.Fatalf("%s %v option %d: %v", name, size, i, err)
				}
				if err := testimg.Equal(got, ref, 0x700); err != nil {
					t.Fatalf("%s %v option %d: %v", name, size, i, err)
				}
				if name == "RGBA" && size[0] > 100 {
					p := testimg.PSNR(m, ref)
					t.Logf("%v option %d: %d bytes, %.2f dB", size, i, b.Len(), p)
					if p < 25 {
						t.Fatalf("%v option %d: PSNR %.2f", size, i, p)
					}
				}
			}
		}
	}
}

// planes returns the visible samples of m.
func planes(m image.Image) [][]byte {
	switch m := m.(type) {
	case *image.Gray:
		var o []byte
		for y := range m.Rect.Dy() {
			o = append(o, m.Pix[y*m.Stride:][:m.Rect.Dx()]...)
		}
		return [][]byte{o}
	case *image.YCbCr:
		o := make([][]byte, 3)
		for y := range m.Rect.Dy() {
			o[0] = append(o[0], m.Y[y*m.YStride:][:m.Rect.Dx()]...)
			for x := range m.Rect.Dx() {
				c := m.COffset(x, y)
				o[1] = append(o[1], m.Cb[c])
				o[2] = append(o[2], m.Cr[c])
			}
		}
		return o
	}
	return nil
}

func TestParallelMatchesSerial(t *testing.T) {
	m := testimg.Photo(1800, 1300, 5)
	for _, o := range []*Options{{Quality: 95}, {Quality: 98, Subsampling: Subsample444}, {Quality: 97, Optimize: true}, {Quality: 95, Progressive: true}} {
		var b, b1 bytes.Buffer
		Encode(&b, m, o)
		o1 := *o
		o1.Workers = 1
		Encode(&b1, m, &o1)
		if !bytes.Equal(b.Bytes(), b1.Bytes()) {
			t.Fatal("encoder output depends on Workers")
		}
		old := runtime.GOMAXPROCS(1)
		want, err := DecodeBytes(b.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []int{2, 3, 4, 8, 13} {
			runtime.GOMAXPROCS(p)
			got, err := DecodeBytes(b.Bytes())
			if err != nil {
				t.Fatalf("%d procs: %v", p, err)
			}
			if !reflect.DeepEqual(planes(got), planes(want)) {
				t.Fatalf("%d procs: different pixels", p)
			}
		}
		runtime.GOMAXPROCS(old)
	}
}

func compareStd(t testing.TB, name string, data []byte) {
	ref, refErr := stdjpeg.Decode(bytes.NewReader(data))
	got, err := DecodeBytes(data)
	if (err == nil) != (refErr == nil) {
		t.Logf("%s: err %v, stdlib %v", name, err, refErr)
		return
	}
	if err != nil {
		return
	}
	if reflect.TypeOf(got) != reflect.TypeOf(ref) {
		t.Errorf("%s: %T, stdlib %T", name, got, ref)
	}
	if p := testimg.PSNR(got, ref); p < 45 {
		t.Errorf("%s: %.1f dB against stdlib", name, p)
	}
}

func TestCorpus(t *testing.T) {
	testimg.Corpus(t, []string{".jpg", ".jpeg"}, []string{"jpeg-conformance/valid", "jpeg-conformance/non-conformant", "image-rs/test-images/jpg"}, func(p string, data []byte) {
		compareStd(t, p, data)
	})
}

func TestCorpusNoPanic(t *testing.T) {
	testimg.Corpus(t, nil, []string{"jpeg-conformance", "zune/fuzz-corpus/jpeg"}, func(p string, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err == nil && c.Width*c.Height < 1<<24 {
			DecodeBytes(data)
		}
	})
}

func FuzzDecode(f *testing.F) {
	for _, m := range testimg.All(17, 18) {
		for _, o := range []*Options{nil, {Subsampling: Subsample444, Optimize: true}, {Progressive: true}} {
			var b bytes.Buffer
			Encode(&b, m, o)
			f.Add(b.Bytes())
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err != nil || c.Width*c.Height > 1<<20 {
			return
		}
		DecodeBytes(data)
	})
}
