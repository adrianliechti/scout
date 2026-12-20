package webm

import (
	"io"
	"sort"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// Index reads the cues of a WebM file: where its clusters start, by time
// (the stream offsets of the clusters to seek to). It follows the seek
// head to the cues, or looks for them among the elements before the first
// cluster, so that it reads only a few small ranges of the file. A file
// without cues (a live stream's, a recording's) has no index.
func Index(r io.ReaderAt, size int64) ([]mp4.Cue, error) {
	head := func(at int64) (uint64, int64, int, error) {
		var b [12]byte
		n, err := r.ReadAt(b[:], at)
		if n == 0 {
			return 0, 0, 0, err
		}
		id, sz, hn, ok, err := header(b[:n])
		if err != nil || !ok {
			return 0, 0, 0, errInvalid
		}
		return id, sz, hn, nil
	}
	body := func(at, n int64) ([]byte, error) {
		if n < 0 || n > maxElement || at+n > size {
			return nil, errInvalid
		}
		b := make([]byte, n)
		if _, err := r.ReadAt(b, at); err != nil && err != io.EOF {
			return nil, err
		}
		return b, nil
	}
	id, sz, hn, err := head(0)
	if err != nil || id != idEBML || sz < 0 {
		return nil, errInvalid
	}
	at := int64(hn) + sz
	id, _, hn, err = head(at)
	if err != nil || id != idSegment {
		return nil, errInvalid
	}
	seg := at + int64(hn) // (positions are relative to the segment's data)
	scale := uint64(1000000)
	cuesAt := int64(-1)
	for at = seg; at < size && cuesAt < 0; {
		id, sz, hn, err := head(at)
		if err != nil || sz < 0 || id == idCluster {
			break
		}
		switch id {
		case idInfo:
			b, err := body(at+int64(hn), sz)
			if err != nil {
				return nil, err
			}
			var p Parser
			if err := p.info(b); err != nil {
				return nil, err
			}
			scale = p.scale
		case idSeekHead:
			b, err := body(at+int64(hn), sz)
			if err != nil {
				return nil, err
			}
			_ = children(b, func(id uint64, d []byte) error {
				if id != idSeek {
					return nil
				}
				var target, pos uint64
				_ = children(d, func(id uint64, v []byte) error {
					switch id {
					case idSeekID:
						target = uintOf(v)
					case idSeekPos:
						pos = uintOf(v)
					}
					return nil
				})
				if target == idCues {
					cuesAt = seg + int64(pos)
				}
				return nil
			})
		case idCues:
			cuesAt = at
		}
		at += int64(hn) + sz
	}
	if cuesAt < 0 {
		return nil, nil
	}
	id, sz, hn, err = head(cuesAt)
	if err != nil || id != idCues || sz < 0 {
		return nil, nil
	}
	b, err := body(cuesAt+int64(hn), sz)
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	var cues []mp4.Cue
	err = children(b, func(id uint64, d []byte) error {
		if id != idCuePoint {
			return nil
		}
		var t uint64
		var pos []int64
		_ = children(d, func(id uint64, v []byte) error {
			switch id {
			case idCueTime:
				t = uintOf(v)
			case idCuePos:
				_ = children(v, func(id uint64, w []byte) error {
					if id == idCueCluster {
						pos = append(pos, seg+int64(uintOf(w)))
					}
					return nil
				})
			}
			return nil
		})
		for _, p := range pos {
			if !seen[p] && p < size {
				seen[p] = true
				cues = append(cues, mp4.Cue{Time: float64(t) * float64(scale) / 1e9, Offset: p})
			}
		}
		return nil
	})
	sort.Slice(cues, func(i, j int) bool { return cues[i].Time < cues[j].Time })
	return cues, err
}
