package heic

import (
	"bytes"
	"crypto/md5"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/notnil/img/internal/bmff"
	"github.com/notnil/img/internal/hevc"
	"github.com/notnil/img/internal/testimg"
)

func TestCorpus(t *testing.T) {
	testimg.Corpus(t, []string{".heic", ".heif"}, []string{"heic-conformance"}, func(p string, data []byte) {
		m, err := DecodeBytes(data)
		if err != nil {
			t.Log(p, err)
			return
		}
		t.Logf("%s %T %v", p, m, m.Bounds().Size())
		c, err := DecodeConfig(bytes.NewReader(data))
		if err != nil || c.ColorModel != m.ColorModel() || image.Pt(c.Width, c.Height) != m.Bounds().Size() {
			t.Errorf("%s: config %dx%d %v", p, c.Width, c.Height, err)
		}
	})
}

// TestHash decodes files from x265 that contain the MD5 sums of their planes.
func TestHash(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.heic")
	if len(files) == 0 {
		t.Fatal("no files")
	}
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := bmff.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		it := f.Items[f.Primary]
		b, err := f.Data(it)
		if err != nil {
			t.Fatal(err)
		}
		// Supplemental information of type 132 and 49 bytes, by MD5.
		i := bytes.LastIndex(b, []byte{132, 49, 0})
		if i < 0 {
			t.Fatalf("%s has no hash", p)
		}
		want := bytes.ReplaceAll(b[i+3:], []byte{0, 0, 3}, []byte{0, 0})
		for _, workers := range []int{1, 4} {
			m, err := hevc.Decode(it.Prop("hvcC"), b, hevc.Options{Workers: workers})
			if err != nil {
				t.Fatalf("%s: %v", p, err)
			}
			for c := range m.Count() {
				var all []byte // with the margin that gets cropped
				for _, v := range m.Planes[c].Pix {
					all = append(all, byte(v))
				}
				if h := md5.Sum(all); !bytes.Equal(h[:], want[16*c:][:16]) {
					t.Errorf("%s: plane %d differs with %d workers", p, c, workers)
				}
			}
		}
	}
}

func FuzzDecode(f *testing.F) {
	files, _ := filepath.Glob("testdata/*.heic")
	more, _ := filepath.Glob(os.Getenv("HEIC_FILES") + "/*.heic")
	for _, p := range append(files, more...) {
		if s, err := os.Stat(p); err == nil && s.Size() < 6000 {
			b, err := os.ReadFile(p)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(b)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if c, err := DecodeConfig(bytes.NewReader(data)); err != nil || c.Width*c.Height > 1<<20 {
			return
		}
		start := time.Now()
		DecodeBytes(data)
		if d := time.Since(start); d > 4*time.Second {
			t.Errorf("took %v", d)
		}
	})
}
