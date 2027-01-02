package browser

import (
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/internal/codec"
	"github.com/adrianliechti/scout/internal/codec/h264"
)

type h264Chunk struct {
	Type      string `json:"type"`
	Timestamp int    `json:"timestamp"`
	Data      string `json:"data"`
}

// h264Chunks are the pictures of a stream of h264's testdata, in Annex B,
// at 1000 a picture, and the checksums of what they show in that order.
func h264Chunks(t *testing.T, name string) (chunks []h264Chunk, sums []string) {
	t.Helper()
	const dir = "../internal/codec/h264/testdata/"
	data, err := os.ReadFile(dir + name)
	if err != nil {
		t.Fatal(err)
	}
	all, err := os.ReadFile(dir + "sums.txt")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(all)) {
		if f := strings.Fields(line); f[0] == name {
			sums = f[1:]
		}
	}
	type at struct{ sequence, order, i int }
	var shown []at
	var unit [][]byte
	var d h264.Decoder
	for _, n := range codec.SplitAnnexB(data) {
		unit = append(unit, n)
		typ := n[0] & 31
		if typ != 1 && typ != 5 {
			continue
		}
		if err := d.Decode(unit, func(f *h264.Frame) { shown = append(shown, at{f.Sequence, f.Order, len(shown)}) }); err != nil {
			t.Fatal(err)
		}
		c := h264Chunk{Type: "delta", Data: base64.StdEncoding.EncodeToString(codec.AnnexB(unit))}
		if typ == 5 {
			c.Type = "key"
		}
		chunks, unit = append(chunks, c), nil
	}
	sort.Slice(shown, func(i, j int) bool {
		a, b := shown[i], shown[j]
		return a.sequence < b.sequence || a.sequence == b.sequence && a.order < b.order
	})
	for i, s := range shown {
		chunks[s.i].Timestamp = i * 1000
	}
	return chunks, sums
}

const h264Page = `
const bytes = s => Uint8Array.from(atob(s), c => c.charCodeAt(0));
async function run(codec, chunks) {
  const frames = [];
  const d = new VideoDecoder({ output: f => frames.push(f), error: e => { frames.error = e; } });
  d.configure({ codec });
  for (const c of chunks) d.decode(new EncodedVideoChunk({ ...c, data: bytes(c.data) }));
  try { await d.flush(); } catch (e) { return { error: e.name }; }
  const out = [];
  for (const f of frames) {
    const b = new Uint8Array(f.allocationSize());
    await f.copyTo(b);
    let s = '';
    for (const x of b) s += String.fromCharCode(x);
    out.push({ format: f.format, timestamp: f.timestamp, size: [f.codedWidth, f.codedHeight, f.visibleRect.width, f.visibleRect.height, f.displayWidth, f.displayHeight], data: btoa(s) });
  }
  // A canvas shows the last one.
  const cv = new OffscreenCanvas(130, 98), g = cv.getContext('2d');
  g.drawImage(frames[frames.length - 1], 0, 0);
  const px = g.getImageData(0, 0, 130, 98).data;
  let most = 0;
  for (let i = 0; i < px.length; i += 4) most = Math.max(most, px[i]);
  for (const f of frames) f.close();
  return { frames: out, drawn: most > 100 && px[3] === 255 };
}
`

// A page without a host for it decodes H.264, in a window and in a worker:
// each picture exactly as ffmpeg does, in presentation order.
func TestSoftwareH264(t *testing.T) {
	for _, c := range []struct{ name, codec, format string }{
		{"main.264", "avc1.4d000c", "I420"},
		{"high10.264", "avc1.6e000c", "I420P10"},
		{"gray.264", "avc3.64000c", "I420"},
	} {
		chunks, sums := h264Chunks(t, c.name)
		list, _ := json.Marshal(chunks)
		for _, where := range []string{"window", "worker"} {
			t.Run(c.name+"/"+where, func(t *testing.T) {
				p := newMediaPage(t)
				call := fmt.Sprintf("run(%q, %s)", c.codec, list)
				if where == "window" {
					eval(t, p, h264Page+call+`.then(r => { window.out = r; }, e => { window.out = { error: String(e) }; }); 0`)
				} else {
					src, _ := json.Marshal(h264Page + call + `.then(r => postMessage(r), e => postMessage({ error: String(e) }));`)
					eval(t, p, `window.w = new Worker(URL.createObjectURL(new Blob([`+string(src)+`]))); w.onmessage = e => { window.out = e.data; }; 0`)
				}
				waitFor(t, p, `window.out ? 'done' : 'pending'`, "done")
				var got struct {
					Error  string
					Drawn  bool
					Frames []struct {
						Format    string
						Timestamp int
						Size      [6]int
						Data      []byte
					}
				}
				if err := json.Unmarshal([]byte(eval(t, p, `JSON.stringify(out)`)), &got); err != nil {
					t.Fatal(err)
				}
				if got.Error != "" || len(got.Frames) != len(sums) || !got.Drawn {
					t.Fatalf("error %q, %d frames, want %d; drawn: %v", got.Error, len(got.Frames), len(sums), got.Drawn)
				}
				for i, f := range got.Frames {
					if f.Format != c.format || f.Timestamp != i*1000 || f.Size != [6]int{144, 112, 130, 98, 130, 98} {
						t.Errorf("frame %d: %s at %d, %v", i, f.Format, f.Timestamp, f.Size)
					}
					if s := md5.Sum(f.Data); hex.EncodeToString(s[:]) != sums[i] {
						t.Errorf("frame %d has other pixels", i)
					}
				}
			})
		}
	}
}

// What can't be decoded is an error, not a picture.
func TestSoftwareH264Damaged(t *testing.T) {
	chunks, _ := h264Chunks(t, "main.264")
	data, _ := base64.StdEncoding.DecodeString(chunks[0].Data)
	chunks[0].Data = base64.StdEncoding.EncodeToString(data[:len(data)/2])
	list, _ := json.Marshal(chunks[:1])
	p := newMediaPage(t)
	eval(t, p, h264Page+`run('avc1.4d000c', `+string(list)+`).then(r => { window.out = r.error; }); 0`)
	waitFor(t, p, `String(window.out)`, "EncodingError")
}
