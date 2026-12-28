// Command verify decodes every file below the given paths with this library
// and compares the pixels with those of a C reference decoder.
//
//	go run ./verify -format bmp PATH...
package main

import (
	"flag"
	"fmt"
	"image"
	"image/draw"
	stdpng "image/png"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/notnil/img/avif"
	"github.com/notnil/img/bmp"
	"github.com/notnil/img/gif"
	"github.com/notnil/img/heic"
	"github.com/notnil/img/jpeg"
	"github.com/notnil/img/jxl"
	"github.com/notnil/img/png"
	"github.com/notnil/img/qoi"
	"github.com/notnil/img/tiff"
	"github.com/notnil/img/webp"
)

var decoders = map[string]func([]byte) (image.Image, error){
	"png": png.DecodeBytes, "jpeg": jpeg.DecodeBytes, "qoi": qoi.DecodeBytes, "bmp": bmp.DecodeBytes, "webp": webp.DecodeBytes, "gif": gif.DecodeBytes, "tiff": tiff.DecodeBytes,
	"avif": avif.DecodeBytes,
	"jxl":  jxl.DecodeBytes,
	"heic": heic.DecodeBytes,
}

func main() {
	format := flag.String("format", "", "format to verify")
	min := flag.Float64("psnr", 99, "report files below this PSNR against the reference")
	verbose := flag.Bool("v", false, "list every file")
	flag.Parse()
	decode := decoders[*format]
	var files []string
	for _, p := range flag.Args() {
		filepath.WalkDir(p, func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() && !strings.HasSuffix(p, ".md") && !strings.HasSuffix(p, ".txt") && !strings.HasSuffix(p, ".json") {
				files = append(files, p)
			}
			return nil
		})
	}
	dir, err := os.MkdirTemp("", "verify")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	cmd := exec.Command("python3", "reference.py", "batch", *format, dir)
	cmd.Stdin = strings.NewReader(strings.Join(files, "\n"))
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		panic(err)
	}
	var exact, close, worse, onlyRef, onlyUs, neither int
	for i, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			panic(err)
		}
		got, gotErr := safe(decode, data)
		var ref image.Image
		refErr := "missing"
		if r, err := os.Open(filepath.Join(dir, fmt.Sprintf("%05d.png", i))); err == nil {
			ref, err = stdpng.Decode(r)
			r.Close()
			if err != nil {
				panic(err)
			}
			refErr = ""
		} else if b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("%05d.err", i))); err == nil {
			refErr = strings.Split(string(b), "\n")[0]
		}
		status := ""
		switch {
		case gotErr != nil && refErr != "":
			neither++
		case gotErr != nil:
			onlyRef++
			status = "only the reference decodes it: " + gotErr.Error()
		case refErr != "":
			onlyUs++
			if *verbose {
				status = "only we decode it: " + refErr
			}
		default:
			p := psnr(got, ref)
			switch {
			case math.IsInf(p, 1):
				exact++
			case p >= *min:
				close++
			default:
				worse++
				status = fmt.Sprintf("%.2f dB, %v against %v", p, got.Bounds().Size(), ref.Bounds().Size())
			}
			if *verbose && status == "" {
				status = fmt.Sprintf("%.2f dB", p)
			}
		}
		if status != "" {
			fmt.Printf("%s: %s\n", f, status)
		}
	}
	fmt.Printf("%s: %d files: %d identical, %d within tolerance, %d different, %d only reference, %d only ours, %d rejected by both\n",
		*format, len(files), exact, close, worse, onlyRef, onlyUs, neither)
}

func safe(f func([]byte) (image.Image, error), b []byte) (m image.Image, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("PANIC: %v", p)
		}
	}()
	return f(b)
}

func psnr(a, b image.Image) float64 {
	if a.Bounds().Size() != b.Bounds().Size() {
		return 0
	}
	conv := func(m image.Image) *image.NRGBA {
		r := m.Bounds()
		n := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
		draw.Draw(n, n.Rect, m, r.Min, draw.Src)
		return n
	}
	x, y := conv(a), conv(b)
	se := 0.0
	for i := 0; i < len(x.Pix); i += 4 {
		p, q := x.Pix[i:i+4], y.Pix[i:i+4]
		if p[3] == 0 && q[3] == 0 {
			continue
		}
		for k := range 4 {
			d := float64(p[k]) - float64(q[k])
			se += d * d
		}
	}
	if se == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(255*255*float64(len(x.Pix))/se)
}
