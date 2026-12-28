// Command bench compares the codecs in this repository with other Go
// libraries on the same images. It lives in its own module so that the library
// itself has no dependencies.
//
//	GOEXPERIMENT=simd go run . -images DIR [-format png,jpeg] [-time 1s] [-json out.json]
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/draw"
	stdpng "image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/notnil/img/rgb"
)

// codec is one library's support for one format.
type codec struct {
	format, lib string
	// encoders maps a setting name to an encoder. Lossy settings are compared
	// at the same nominal quality and judged by size and quality together.
	encoders []encoder
	decode   func(io.Reader) (image.Image, error)
	ours     bool
	// lossy limits the decoder to files of lossy settings.
	lossy bool
}

type encoder struct {
	name  string
	lossy bool
	fn    func(io.Writer, image.Image) error
	// accepts limits the encoder to some images; nil means all.
	accepts func(image.Image) bool
}

var codecs []codec

func register(c codec) { codecs = append(codecs, c) }

// Result is one measurement.
type Result struct {
	Format  string  `json:"format"`
	Lib     string  `json:"lib"`
	Ours    bool    `json:"ours"`
	Op      string  `json:"op"`
	Setting string  `json:"setting"`
	Image   string  `json:"image"`
	MPixels float64 `json:"mpixels"`
	Millis  float64 `json:"ms"`
	MPs     float64 `json:"mp_per_s"`
	Allocs  uint64  `json:"allocs"`
	Bytes   uint64  `json:"alloc_bytes"`
	First   uint64  `json:"first_bytes"` // allocated by the first call, when nothing can be recycled
	Size    int     `json:"size,omitempty"`
	PSNR    float64 `json:"psnr,omitempty"`
	SSIM    float64 `json:"ssim,omitempty"`
	Err     string  `json:"err,omitempty"`
}

// measure runs fn repeatedly for about d and reports the median time and the
// mean allocations. The first call counts apart, as it finds no buffers of
// earlier calls.
func (r *Result) measure(d time.Duration, fn func() error) (err error) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.GC() // sync.Pool keeps its contents through one
	runtime.ReadMemStats(&before)
	if err = fn(); err != nil {
		return
	}
	runtime.ReadMemStats(&after)
	r.First = after.TotalAlloc - before.TotalAlloc
	runtime.GC()
	var times []float64
	runtime.ReadMemStats(&before)
	start := time.Now()
	for len(times) < 3 || (time.Since(start) < d && len(times) < 2000) {
		t := time.Now()
		if err = fn(); err != nil {
			return
		}
		times = append(times, float64(time.Since(t).Nanoseconds())/1e6)
		if time.Since(start) > 8*d {
			break
		}
	}
	runtime.ReadMemStats(&after)
	n := uint64(len(times))
	slices.Sort(times)
	r.Millis, r.MPs = times[len(times)/2], r.MPixels/times[len(times)/2]*1000
	r.Allocs, r.Bytes = (after.Mallocs-before.Mallocs)/n, (after.TotalAlloc-before.TotalAlloc)/n
	return nil
}

func main() {
	dir := flag.String("images", "", "directory of PNG source images")
	formats := flag.String("format", "", "comma separated formats, all if empty")
	libs := flag.String("lib", "", "comma separated library substrings, all if empty")
	dur := flag.Duration("time", time.Second, "time per measurement")
	out := flag.String("json", "", "write results to this file")
	only := flag.String("image", "", "substring of the image names to use")
	flag.Parse()

	files, _ := filepath.Glob(filepath.Join(*dir, "*.png"))
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "no images; use -images")
		os.Exit(1)
	}
	var results []Result
	add := func(r Result) {
		results = append(results, r)
		q := ""
		if r.PSNR > 0 {
			q = fmt.Sprintf(" psnr %.2f ssim %.4f", r.PSNR, r.SSIM)
		}
		if r.Err != "" {
			q = " ERROR " + r.Err
		}
		fmt.Printf("%-5s %-24s %-6s %-14s %-16s %9.2f ms %7.1f MP/s %6d allocs %7.1f MB  %9d B%s\n",
			r.Format, r.Lib, r.Op, r.Setting, r.Image, r.Millis, r.MPs, r.Allocs, float64(r.Bytes)/1e6, r.Size, q)
	}
	match := func(list, s string) bool {
		if list == "" {
			return true
		}
		for _, x := range strings.Split(list, ",") {
			if strings.Contains(s, x) {
				return true
			}
		}
		return false
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".png")
		if !strings.Contains(name, *only) {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			panic(err)
		}
		src, err := stdpng.Decode(bytes.NewReader(raw))
		if err != nil {
			panic(err)
		}
		mp := float64(src.Bounds().Dx()) * float64(src.Bounds().Dy()) / 1e6
		done := map[string]bool{}
		for _, c := range codecs {
			if *formats != "" && !slices.Contains(strings.Split(*formats, ","), c.format) || done[c.format] {
				continue
			}
			done[c.format] = true
			// Every decoder reads the same files, produced by a neutral encoder.
			inputs := referenceFiles(c.format, name, raw, src)
			for _, c2 := range codecs {
				if c2.format != c.format || !match(*libs, c2.lib) {
					continue
				}
				for _, in := range inputs {
					if c2.decode == nil || c2.lossy && !in.lossy {
						continue
					}
					r := Result{Format: c2.format, Lib: c2.lib, Ours: c2.ours, Op: "decode", Setting: in.name, Image: name, MPixels: mp, Size: len(in.data)}
					var img image.Image
					err := r.measure(*dur, func() (err error) {
						img, err = safeDecode(c2.decode, in.data)
						return err
					})
					if err != nil {
						r.Err = err.Error()
					} else {
						if in.lossy {
							r.PSNR, r.SSIM = quality(src, img)
						} else if !same(src, img) {
							r.Err = "pixels differ from the source"
						}
					}
					add(r)
				}
				for _, e := range c2.encoders {
					if e.accepts != nil && !e.accepts(src) {
						continue
					}
					r := Result{Format: c2.format, Lib: c2.lib, Ours: c2.ours, Op: "encode", Setting: e.name, Image: name, MPixels: mp}
					var buf bytes.Buffer
					buf.Grow(int(8e6*mp) + 1<<16)
					err := r.measure(*dur, func() error {
						buf.Reset()
						return safeEncode(e.fn, &buf, src)
					})
					if err != nil {
						r.Err = err.Error()
						add(r)
						continue
					}
					r.Size = buf.Len()
					// Judge the output with an independent decoder.
					img, err := referenceDecode(c2.format, buf.Bytes())
					if err != nil {
						r.Err = "reference decoder: " + err.Error()
					} else if e.lossy {
						r.PSNR, r.SSIM = quality(src, img)
					} else if !same(src, img) {
						r.Err = "pixels differ from the source"
					}
					add(r)
				}
			}
		}
	}
	if *out != "" {
		j, _ := json.MarshalIndent(results, "", " ")
		if err := os.WriteFile(*out, j, 0o644); err != nil {
			panic(err)
		}
	}
}

// toRGB adds the conversion that some libraries make part of decoding.
func toRGB(decode func(io.Reader) (image.Image, error)) func(io.Reader) (image.Image, error) {
	return func(r io.Reader) (image.Image, error) {
		m, err := decode(r)
		if err != nil {
			return nil, err
		}
		return rgb.Convert(m), nil
	}
}

func safeDecode(f func(io.Reader) (image.Image, error), b []byte) (m image.Image, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return f(bytes.NewReader(b))
}

func safeEncode(f func(io.Writer, image.Image) error, w io.Writer, m image.Image) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return f(w, m)
}

func toNRGBA(m image.Image) *image.NRGBA {
	if n, ok := m.(*image.NRGBA); ok {
		return n
	}
	b := m.Bounds()
	n := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(n, n.Rect, m, b.Min, draw.Src)
	return n
}
