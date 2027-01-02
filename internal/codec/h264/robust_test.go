package h264

import (
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adrianliechti/scout/internal/codec"
)

// Damaged streams must fail, or decode to something, without a panic and
// soon.
func TestDamaged(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.264")
	if dir := os.Getenv("SCOUT_H264_STREAMS"); dir != "" {
		more, _ := filepath.Glob(filepath.Join(dir, "*"))
		files = append(files, more...)
	}
	rnd := rand.New(rand.NewSource(1))
	failed, pictures := 0, 0
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		data = data[:min(len(data), 60000)]
		for range 12 {
			bad := append([]byte(nil), data...)
			for range 1 + rnd.Intn(8) {
				bad[rnd.Intn(len(bad))] = byte(rnd.Intn(256))
			}
			if rnd.Intn(4) == 0 {
				at := rnd.Intn(len(bad))
				bad = append(bad[:at], bad[min(len(bad), at+rnd.Intn(500)):]...)
			}
			d := &Decoder{}
			start := time.Now()
			// Each unit may fail; those after it still must not panic.
			for _, n := range codec.SplitAnnexB(bad) {
				if d.Decode([][]byte{n}, func(*Frame) { pictures++ }) != nil {
					failed++
				}
			}
			if took := time.Since(start); took > 20*time.Second {
				t.Errorf("%s took %v", name, took)
			}
		}
	}
	if len(files) > 0 && (failed == 0 || pictures == 0) {
		t.Errorf("%d units failed, %d pictures decoded", failed, pictures)
	}
}
