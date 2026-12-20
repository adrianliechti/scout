package mp4

import (
	"encoding/binary"
	"io"
	"sort"
)

// Cue is where a player can start reading a segmented file (fragmented
// MP4, WebM): the stream offset of a movie fragment or cluster, and the
// time it starts at, in seconds.
type Cue struct {
	Time   float64
	Offset int64
}

// FragmentIndex returns the index of a fragmented file whose movie Open
// returned: its segment index (sidx) before the first fragment, or its
// fragment random access box (mfra) at its end. A file without either has
// none. It reads a few small ranges of the file.
func FragmentIndex(r io.ReaderAt, size int64, m *Movie) []Cue {
	if cues := sidxIndex(r, size); len(cues) > 0 {
		return cues
	}
	return mfraIndex(r, size, m)
}

// sidxIndex reads the first segment index before the first fragment.
func sidxIndex(r io.ReaderAt, size int64) []Cue {
	var hdr [16]byte
	for at := int64(0); at+8 <= size; {
		if _, err := r.ReadAt(hdr[:8], at); err != nil {
			return nil
		}
		n := int64(binary.BigEndian.Uint32(hdr[:4]))
		kind := string(hdr[4:8])
		if n < 8 || kind == "moof" || kind == "mdat" {
			return nil
		}
		if kind != "sidx" {
			at += n
			continue
		}
		if n > 1<<20 {
			return nil
		}
		b := make([]byte, n-8)
		if _, err := r.ReadAt(b, at+8); err != nil && err != io.EOF {
			return nil
		}
		return parseSIDX(b, at+n)
	}
	return nil
}

func parseSIDX(b []byte, end int64) (cues []Cue) {
	defer func() {
		if recover() != nil {
			cues = nil
		}
	}()
	c := cursor(b)
	v, _ := c.fullBox()
	c.skip(4) // reference ID
	scale := c.uint(4)
	var t, first uint64
	if v == 0 {
		t, first = c.uint(4), c.uint(4)
	} else {
		t, first = c.uint(8), c.uint(8)
	}
	c.skip(2)
	n := int(c.uint(2))
	if scale == 0 {
		return nil
	}
	at := end + int64(first)
	for range n {
		ref := c.uint(4)
		dur := c.uint(4)
		c.skip(4)
		if ref>>31 == 0 { // (a reference to media, not to another index)
			cues = append(cues, Cue{Time: float64(t) / float64(scale), Offset: at})
		}
		at += int64(ref & 0x7fffffff)
		t += dur
	}
	return cues
}

// mfraIndex reads the track fragment random access box of the movie's
// first video track (else its first track), found through the movie
// fragment random access offset box at the file's end.
func mfraIndex(r io.ReaderAt, size int64, m *Movie) (cues []Cue) {
	if size < 16 || m == nil || len(m.Tracks) == 0 {
		return nil
	}
	var tail [16]byte
	if _, err := r.ReadAt(tail[:], size-16); err != nil && err != io.EOF {
		return nil
	}
	if string(tail[4:8]) != "mfro" {
		return nil
	}
	n := int64(binary.BigEndian.Uint32(tail[12:16]))
	if n < 16 || n > size || n > 16<<20 {
		return nil
	}
	b := make([]byte, n)
	if _, err := r.ReadAt(b, size-n); err != nil && err != io.EOF {
		return nil
	}
	if string(b[4:8]) != "mfra" {
		return nil
	}
	track := m.Tracks[0]
	for _, t := range m.Tracks {
		if t.Kind == Video {
			track = t
			break
		}
	}
	defer func() {
		if recover() != nil {
			cues = nil
		}
	}()
	c := cursor(b[8:])
	for len(c) > 0 {
		x := c.box()
		if x.kind != "tfra" {
			continue
		}
		v, _ := x.body.fullBox()
		id := uint32(x.body.uint(4))
		lens := x.body.uint(4)
		count := int(x.body.uint(4))
		if id != track.ID || count > maxSamples {
			continue
		}
		w := 4
		if v == 1 {
			w = 8
		}
		skip := int(lens>>4&3) + int(lens>>2&3) + int(lens&3) + 3
		for range count {
			t := int64(x.body.uint(w))
			off := int64(x.body.uint(w))
			x.body.skip(skip)
			cues = append(cues, Cue{Time: track.Seconds(t + track.shift), Offset: off})
		}
	}
	sort.Slice(cues, func(i, j int) bool { return cues[i].Time < cues[j].Time })
	return cues
}
