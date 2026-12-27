package avif

import (
	"testing"

	"github.com/notnil/img/internal/testimg"
)

func TestCorpus(t *testing.T) {
	testimg.Corpus(t, []string{".avif", ".avifs"}, []string{"avif-conformance"}, func(p string, data []byte) {
		m, err := DecodeBytes(data)
		if err != nil {
			t.Log(p, err)
			return
		}
		t.Logf("%s %T %v", p, m, m.Bounds().Size())
	})
}
