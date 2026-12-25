package hls

import (
	"net/url"
	"testing"
)

func TestPlaylists(t *testing.T) {
	base, _ := url.Parse("https://media.example/live/main.m3u8?token=x")
	p, err := Parse(base, []byte(`#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",URI="es.m3u8"
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="g",DEFAULT=YES,URI="en.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=812000,CODECS="avc1.4d4015,mp4a.40.2",AUDIO="g"
../h/stream
`))
	if err != nil || len(p.Variants) != 1 {
		t.Fatalf("master: %+v (%v)", p, err)
	}
	v := p.Variants[0]
	if v.URL != "https://media.example/h/stream" || v.Bandwidth != 812000 || v.Codecs != "avc1.4d4015,mp4a.40.2" ||
		p.Audio[v.Audio] != "https://media.example/live/en.m3u8" {
		t.Errorf("variant: %+v, audio: %v", v, p.Audio)
	}
	p, err = Parse(base, []byte(`#EXTM3U
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:104
#EXT-X-MAP:URI="data?v=a,b",BYTERANGE="80@0"
#EXTINF:5.5,first
#EXT-X-BYTERANGE:200@80
data?v=a,b
#EXT-X-DISCONTINUITY
#EXT-X-BYTERANGE:100
#EXTINF:1.75,
data?v=a,b
#EXT-X-ENDLIST`))
	if err != nil || len(p.Segments) != 2 {
		t.Fatalf("media: %+v (%v)", p, err)
	}
	s := p.Segments[1]
	if !p.End || p.Sequence != 104 || p.Duration != 7.25 || !s.Discontinuity || s.Start != 5.5 ||
		s.Offset != 280 || s.Length != 100 || s.Map.Length != 80 || s.Map.URL != "https://media.example/live/data?v=a,b" {
		t.Errorf("playlist: %+v", p)
	}
}

func TestRejectedPlaylists(t *testing.T) {
	base, _ := url.Parse("https://example.test/play")
	for _, text := range []string{
		"#EXTINF:1,\nfile:///etc/example", "#EXTINF:1,\ndata:,example", "#EXTINF:NaN,\nx", "#EXTINF:-1,\nx",
		"#EXT-X-KEY:METHOD=SAMPLE-AES\n#EXTINF:1,\nx", "#EXT-X-BYTERANGE:3\n#EXTINF:1,\nx",
		"#EXT-X-BYTERANGE:20@9223372036854775800\n#EXTINF:1,\nx", "#EXT-X-MAP:URI=\"file:///dev/null\"\n#EXTINF:2,\nx",
	} {
		if _, err := Parse(base, []byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n"+text)); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
}

func FuzzPlaylist(f *testing.F) {
	base, _ := url.Parse("https://example.test/media")
	f.Add([]byte("#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\ntest.ts\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if p, err := Parse(base, b); err == nil {
			for _, s := range p.Segments {
				if s.Length < 0 || s.Offset+s.Length < s.Offset || s.Duration <= 0 {
					t.Fatalf("invalid segment: %+v", s)
				}
			}
		}
	})
}
