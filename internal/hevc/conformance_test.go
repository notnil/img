package hevc

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/notnil/img/internal/yuv"
)

// TestConformance decodes the first picture, which is intra coded, of the
// official conformance streams below $IMG_HEVC and checks the hash that comes
// with it. A copy of the streams is at github.com/kupix/bitstreams, in
// hevc/jctvc/draft_conformance.
func TestConformance(t *testing.T) {
	dir := os.Getenv("IMG_HEVC")
	if dir == "" {
		t.Skip("IMG_HEVC is not set")
	}
	good, unsupported, unchecked := 0, 0, 0
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if ext := filepath.Ext(path); err != nil || ext != ".bit" && ext != ".bin" {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name := filepath.Base(path)
		f, depths, hash, err := firstPicture(data)
		switch {
		case errors.Is(err, ErrUnsupported):
			unsupported++
			t.Logf("%s: %v", name, err)
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case hash == nil:
			unchecked++
			t.Logf("%s has no hash", name)
		default:
			if c := mismatch(f, depths, hash); c >= 0 {
				t.Errorf("%s: plane %d differs", name, c)
			} else {
				good++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d right, %d unsupported, %d without a hash", good, unsupported, unchecked)
}

// firstPicture decodes the first picture of a stream with start codes, without
// cutting it to size, and returns the content of the message with its hash.
func firstPicture(data []byte) (f *yuv.Frame, depths [3]int, hash []byte, err error) {
	var sets params
	var segs []*segment
	var early [2][][]byte
	for _, nal := range bytes.Split(data, []byte{0, 0, 1}) {
		nal = bytes.TrimRight(nal, "\x00")
		if len(nal) < 3 || nal[0]&1 != 0 || nal[1]>>3 != 0 {
			continue // empty, or of another layer
		}
		typ := int(nal[0] >> 1 & 63)
		if typ == 40 && len(segs) > 0 {
			if b, _ := unescape(nal[2:]); len(b) > 2 && b[0] == 132 {
				hash = b[2:]
			}
		}
		if len(segs) > 0 && (typ < 32 && nal[2]&0x80 != 0 || typ >= 32 && typ <= 35) {
			break // the next picture
		}
		if typ == 33 || typ == 34 {
			early[typ-33] = append(early[typ-33], nal)
		}
		if typ > 21 {
			continue
		}
		// As in an hvcC box, sequences come before pictures.
		for _, nal := range slices.Concat(early[0], early[1]) {
			if err := sets.add(nal); err != nil {
				return nil, depths, nil, err
			}
		}
		early = [2][][]byte{}
		var prev *segment
		if len(segs) > 0 {
			prev = segs[len(segs)-1]
		}
		seg, err := parseSegment(nal[2:], typ, &sets.pics, prev)
		if err != nil {
			return nil, depths, nil, err
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return nil, depths, nil, ErrInvalid
	}
	s := segs[0].pps.sps
	s.crop = [4]int{}
	f, err = decodePicture(segs, 0)
	return f, [3]int{s.depthY, s.depthC, s.depthC}, hash, err
}

// mismatch returns the first plane whose hash is not the expected one, or -1.
func mismatch(f *yuv.Frame, depths [3]int, hash []byte) int {
	kind, hash := hash[0], hash[1:]
	size := []int{16, 2, 4}[kind]
	for c := range f.Count() {
		pl := &f.Planes[c]
		var raw []byte
		crc, sum := uint32(0xffff), uint32(0)
		feed := func(b byte) {
			for i := 7; i >= 0; i-- {
				top := crc >> 15 & 1
				crc = (crc<<1 | uint32(b>>i&1)) & 0xffff
				crc ^= top * 0x1021
			}
		}
		for y := range pl.H {
			for x, v := range pl.Row(y)[:pl.W] {
				v >>= f.BitDepth - depths[c]
				mask := uint32(x&0xff ^ y&0xff ^ x>>8 ^ y>>8)
				raw = append(raw, byte(v))
				sum += uint32(v&0xff) ^ mask
				if depths[c] > 8 {
					raw = append(raw, byte(v>>8))
					sum += uint32(v>>8) ^ mask
				}
			}
		}
		var got []byte
		switch kind {
		case 0:
			h := md5.Sum(raw)
			got = h[:]
		case 1:
			for _, b := range raw {
				feed(b)
			}
			feed(0)
			feed(0)
			got = binary.BigEndian.AppendUint16(nil, uint16(crc))
		default:
			got = binary.BigEndian.AppendUint32(nil, sum)
		}
		if len(hash) < (c+1)*size || !bytes.Equal(got, hash[c*size:][:size]) {
			return c
		}
	}
	return -1
}
