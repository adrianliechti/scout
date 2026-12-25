package browser

// Segmented files: a fragmented MP4 file or a WebM file has its samples in
// segments (movie fragments, clusters) that its header doesn't list, an
// MP3 file in frames that no header lists at all. The
// browser reads such a file as a player builds a media source: it appends
// the file's bytes, from its start, to a source buffer of its own, a few
// seconds ahead of the element's position, and jumps to the segment a
// seek needs through the file's index (its cues, sidx or mfra) where it
// has one. The element plays from the source buffer's track buffers, as
// with Media Source Extensions (media_source.go).

import (
	"math"

	"github.com/adrianliechti/scout/internal/codec/mp4"
)

// fileSource reads a segmented file into a media source.
type fileSource struct {
	c       *Context
	m       *mediaState
	ms      *msObj
	sb      *sbObj
	res     *mediaResource
	cues    []mp4.Cue
	pos     int64 // the next byte to append
	reading bool
	eof     bool
	gen     int // jumps: a read from before one is dropped
	closed  bool
}

// The file source reads ahead of the position fileAhead seconds, in reads
// of fileRead bytes.
var (
	fileAhead       = 30.0
	fileRead  int64 = 512 << 10
)

// fsStart plays a segmented file from its resource.
func (c *Context) fsStart(m *mediaState, res *mediaResource, typ string, cues []mp4.Cue, src string) {
	ms := &msObj{c: c, readyState: "open", duration: math.NaN(), live: [2]float64{0, -1}, file: true}
	s := newSourceBuffer(ms, nil, typ)
	if p, ok := s.parser.(interface{ SetSize(int64) }); ok {
		p.SetSize(res.size) // (an MP3 file's duration, at its bitrate)
	}
	ms.buffers, ms.active = []*sbObj{s}, nil
	fs := &fileSource{c: c, m: m, ms: ms, sb: s, res: res, cues: cues}
	ms.el, m.ms, m.fs = m, ms, fs
	m.currentSrc = src
	m.networkState = networkLoading
	m.res = res
	c.fsPump(fs)
}

// fsClose stops reading the file.
func (c *Context) fsClose(fs *fileSource) {
	fs.closed = true
	fs.res.close()
}

// fsPump reads the next part of the file, when the element needs it: its
// position isn't buffered, or less than fileAhead seconds ahead of it.
func (c *Context) fsPump(fs *fileSource) {
	if fs.closed || fs.reading {
		return
	}
	m, ms := fs.m, fs.ms
	pos := m.position()
	r := c.msBuffered(ms)
	end, in := pos, false
	for i := 0; i+1 < len(r); i += 2 {
		if pos >= r[i]-1e-3 && pos <= r[i+1] {
			end, in = r[i+1], true
		}
	}
	if !in && m.readyState >= haveMetadata {
		c.fsSeek(fs, pos, r)
	}
	if fs.eof || in && end-pos > fileAhead {
		return
	}
	fs.reading = true
	gen, off := fs.gen, fs.pos
	res := fs.res
	go func() {
		n := min(fileRead, res.size-off)
		var data []byte
		var err error
		if n > 0 {
			data = make([]byte, n)
			var k int
			k, err = res.ReadAt(data, off)
			data = data[:k]
		}
		c.post(func() {
			fs.reading = false
			if fs.closed || c.disposed || gen != fs.gen {
				c.fsPump(fs)
				return
			}
			if err != nil && len(data) == 0 && off < res.size {
				c.fsFail(fs)
				return
			}
			fs.pos += int64(len(data))
			c.fsAppend(fs, data)
			if fs.closed {
				return
			}
			if fs.pos >= res.size {
				fs.eof = true
				c.mediaUndelay(m)
				if ms.readyState == "open" {
					c.msEndOfStream(ms, "")
				}
				return
			}
			c.fsPump(fs)
		})
	}()
}

// fsSeek makes the reading go where position pos is, which isn't
// buffered: to the segment the index has for it; without an index, on
// from where it is when pos is after what is buffered, else from the start.
func (c *Context) fsSeek(fs *fileSource, pos float64, buffered []float64) {
	to, at := fs.pos, 0.0
	if len(fs.cues) > 0 {
		i := 0
		for k, cue := range fs.cues {
			if cue.Time <= pos+1e-3 {
				i = k
			}
		}
		next := fs.res.size
		if i+1 < len(fs.cues) {
			next = fs.cues[i+1].Offset
		}
		if fs.pos < fs.cues[i].Offset || fs.pos > next {
			to, at = fs.cues[i].Offset, fs.cues[i].Time
		}
	} else if len(buffered) > 0 && pos < buffered[len(buffered)-1] {
		to = 0
	}
	if to == fs.pos {
		return
	}
	fs.pos, fs.eof = to, false
	fs.gen++
	fs.reading = false
	fs.sb.parser.Reset()
	if p, ok := fs.sb.parser.(interface{ SeekTime(float64) }); ok {
		p.SeekTime(at) // (an MP3 frame doesn't say its time)
	}
	ms := fs.ms
	ms.mu.Lock()
	for _, tb := range fs.sb.tracks() {
		tb.lastSet, tb.highestSet, tb.needRAP = false, false, true
	}
	ms.mu.Unlock()
	if ms.readyState == "ended" {
		ms.readyState = "open"
		ms.mu.Lock()
		ms.ended = false
		ms.mu.Unlock()
	}
}

// fsAppend appends bytes of the file to its source buffer.
func (c *Context) fsAppend(fs *fileSource, data []byte) {
	s := fs.sb
	if s.size+int64(len(data)) > s.limit {
		c.sbEvict(s, int64(len(data)))
	}
	s.appends++
	inits, frames, err := s.parser.Append(data)
	for _, in := range inits {
		if err == nil {
			err = c.sbInit(s, in)
		}
	}
	if err != nil {
		c.fsFail(fs)
		return
	}
	c.sbProcess(s, frames)
	c.msChanged(fs.ms)
}

// fsFail: the file can't be read on. Before its metadata, it failed to
// load; after, it ends where it was read.
func (c *Context) fsFail(fs *fileSource) {
	m := fs.m
	if m.readyState == haveNothing {
		c.fsClose(fs)
		m.fs = nil
		ms := m.ms
		m.ms, ms.el = nil, nil
		m.res = nil
		c.mediaFailed(m, false)
		return
	}
	fs.eof = true
	c.mediaUndelay(m)
	if fs.ms.readyState == "open" {
		c.msEndOfStream(fs.ms, "")
	}
}

// fileTick: the element's position moved; the file source reads on.
func (c *Context) fileTick(m *mediaState) {
	if m.fs != nil {
		c.fsPump(m.fs)
	}
	if m.hls != nil {
		c.hlsPump(m)
	}
}
