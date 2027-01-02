// Package h264 decodes H.264 video: progressive pictures of the Baseline,
// Main, High and High 10 profiles, in 4:2:0 and without color. It does not
// decode interlaced ones, slice groups, data partitions and switching
// slices.
package h264

import (
	"bytes"
	"fmt"
	"image"
	"runtime"
	"sync"
	"sync/atomic"
)

// Frame is a decoded picture. It doesn't change any more.
type Frame struct {
	Width, Height int // of the planes of luma; those of chroma are half that
	Crop          image.Rectangle
	Depth         int // 8 to 10
	// Planes are Y, Cb and Cr at a Depth of 8, Deep those at others. Strides
	// are in samples. Pictures without color have gray chroma.
	Planes  [3][]uint8
	Deep    [3][]uint16
	Strides [3]int
	// Order is the order the pictures of a Sequence are shown in.
	Sequence, Order int
}

// Decoder decodes a stream.
type Decoder struct {
	// Workers is how many goroutines paint a picture; 0: one for each
	// processor.
	Workers int

	spss  [32]*sps
	ppss  [256]*pps
	raw   map[[2]byte][]byte // the parameter sets, by type and id
	bytes []byte             // the payload of the unit being read

	spare      *motion // a motion buffer no picture references
	refs       []*picture
	lastID     int32
	sequence   int
	pocMsb     int // prevPicOrderCntMsb
	pocLsb     int
	numOffset  int // FrameNumOffset
	lastNum    int // frame_num of the last picture, and of the last reference
	lastRefNum int

	// The picture being decoded, and its state by macroblocks and by blocks.
	cur    *picture
	sps    *sps
	slices []*slice
	parser parser
	mbs    []macroblock
	count  []uint8    // coefficients of 4x4 blocks of luma
	countC [2][]uint8 // and of chroma
	modes  []int8     // Intra_4x4 and Intra_8x8 prediction modes
	mvd    [2][]vector
	coefs  []int32
}

// Supported returns why the pictures of a sequence parameter set (a NAL
// unit) can't be decoded; nil when they can.
func Supported(nal []byte) error {
	if len(nal) < 4 {
		return errCorrupt
	}
	r := newReader(nal, nil)
	_, s, err := readSPS(&r)
	switch {
	case err != nil:
		return err
	case !s.framesOnly:
		return unsupported("interlaced")
	}
	return s.unsupportedBy
}

func (d *Decoder) nextID() int32 {
	d.lastID++
	return d.lastID
}

// Decode decodes NAL units, without start codes: parameter sets, and the
// slices of whole pictures. It calls out with each picture, in decoding
// order.
func (d *Decoder) Decode(nals [][]byte, out func(*Frame)) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: %v", errCorrupt, r)
		}
		if err != nil {
			d.releasePicture()
		}
	}()
	makeTables()
	for _, n := range nals {
		if len(n) < 2 {
			continue
		}
		switch typ := int(n[0] & 31); typ {
		case 1, 5:
			if err := d.slice(n, typ, out); err != nil {
				return err
			}
		case 2, 3, 4:
			return unsupported("data partitions")
		case 7, 8:
			if err := d.finish(out); err != nil {
				return err
			}
			if err := d.parameters(n, typ); err != nil {
				return err
			}
		}
	}
	return d.finish(out)
}

// parameters reads a parameter set. One that repeats the one before stays
// the same.
func (d *Decoder) parameters(n []byte, typ int) error {
	r := newReader(n, nil)
	var id int
	var s *sps
	var p *pps
	var err error
	if typ == 7 {
		id, s, err = readSPS(&r)
	} else {
		id, p, err = readPPS(&r)
	}
	if err != nil {
		return err
	}
	key := [2]byte{byte(typ), byte(id)}
	if bytes.Equal(d.raw[key], n) {
		return nil
	}
	if d.raw == nil {
		d.raw = map[[2]byte][]byte{}
	}
	d.raw[key] = bytes.Clone(n)
	if typ == 7 {
		d.spss[id] = s
	} else {
		d.ppss[id] = p
	}
	return nil
}

func (d *Decoder) slice(n []byte, typ int, out func(*Frame)) error {
	r := newReader(n, d.bytes)
	d.bytes = r.b
	s, err := readSlice(&r, typ, int(n[0]>>5&3), func(id int) (*sps, *pps) {
		if id > 255 || d.ppss[id] == nil {
			return nil, nil
		}
		return d.spss[d.ppss[id].sps], d.ppss[id]
	})
	if err != nil || s == nil {
		return err
	}
	if d.cur == nil || s.startsPicture(d.slices[len(d.slices)-1]) {
		if err := d.finish(out); err != nil {
			return err
		}
		d.begin(s)
	}
	if err := d.lists(s, d.cur); err != nil {
		return err
	}
	d.slices = append(d.slices, s)
	p := &d.parser
	p.d, p.s, p.mo, p.r = d, s, d.cur.motion, r
	p.n = int32(len(d.slices) - 1)
	p.w4, p.w2, p.deltaQP = s.sps.mbW*4, s.sps.mbW*2, false
	return p.parse()
}

// begin starts a picture.
func (d *Decoder) begin(s *slice) {
	if old := d.sps; old != s.sps {
		if old != nil && (old.mbW != s.sps.mbW || old.mbH != s.sps.mbH || old.depthY != s.sps.depthY) {
			d.refs = nil // (they'd have other samples)
		}
		d.sps = s.sps
		n := s.sps.mbW * s.sps.mbH
		d.mbs = make([]macroblock, n)
		d.count, d.modes = make([]uint8, 16*n), make([]int8, 16*n)
		for i := range 2 {
			d.countC[i], d.mvd[i] = make([]uint8, 4*n), make([]vector, 16*n)
		}
	}
	d.fillGap(s)
	pocs := d.order(s)
	sps := s.sps
	f := &Frame{Width: sps.mbW * 16, Height: sps.mbH * 16, Depth: sps.depthY}
	f.Crop = image.Rect(sps.crop[0], sps.crop[2], f.Width-sps.crop[1], f.Height-sps.crop[3])
	f.Strides = [3]int{f.Width, f.Width / 2, f.Width / 2}
	size := f.Width * f.Height
	if f.Depth > 8 {
		f.Deep = cut(make([]uint16, size*3/2), size)
	} else {
		f.Planes = cut(make([]uint8, size*3/2), size)
	}
	d.cur = &picture{id: d.nextID(), frame: f, poc: min(pocs[0], pocs[1]), pocs: pocs, frameNum: s.frameNum, motion: d.newMotion(len(d.mbs))}
	d.coefs = d.coefs[:0]
	for i := range d.mbs {
		d.mbs[i].slice = -1
	}
}

func cut[P pixel](all []P, size int) [3][]P {
	return [3][]P{all[:size:size], all[size : size*5/4 : size*5/4], all[size*5/4:]}
}

// releasePicture drops the slice lists and motion data of a finished
// picture. Only the references in d.refs are needed by the next picture.
func (d *Decoder) releasePicture() {
	d.cur = nil
	d.parser = parser{}
	clear(d.slices)
	d.slices = d.slices[:0]
}

// finish paints the picture whose slices were read.
func (d *Decoder) finish(out func(*Frame)) error {
	cur := d.cur
	if cur == nil {
		return nil
	}
	for i := range d.mbs {
		if d.mbs[i].slice < 0 {
			return fmt.Errorf("%w: a picture without its macroblock %d", errCorrupt, i)
		}
	}
	var err error
	if cur.frame.Depth > 8 {
		err = paint[uint16](d)
	} else {
		err = paint[uint8](d)
	}
	if err != nil {
		return err
	}
	s := d.slices[0]
	d.lastNum = s.frameNum
	if s.ref {
		d.lastRefNum = s.frameNum
		if d.mark(s, cur) { // memory_management_control_operation 5
			d.sequence++
			cur.pocs[0] -= cur.poc
			cur.pocs[1] -= cur.poc
			cur.poc, cur.frameNum = 0, 0
			d.pocMsb, d.pocLsb = 0, cur.pocs[0]
			d.lastNum, d.lastRefNum, d.numOffset = 0, 0, 0
		}
	} else {
		d.spare = cur.motion
	}
	if s.idr {
		d.sequence++
	}
	cur.frame.Sequence, cur.frame.Order = d.sequence, cur.poc
	d.releasePicture()
	out(cur.frame)
	return nil
}

// paint reconstructs the picture and filters it.
func paint[P pixel](d *Decoder) error {
	w, h := d.sps.mbW, d.sps.mbH
	if !d.sps.chroma {
		pl := planesOf[P](d.cur.frame)
		for _, c := range pl[1:] {
			for i := range c {
				c[i] = P(1) << (d.cur.frame.Depth - 1)
			}
		}
	}
	n := d.Workers
	if n == 0 {
		n = min(runtime.GOMAXPROCS(0), 8)
	}
	n = min(n, h, 1+w*h/200)
	painters := make([]*painter[P], n)
	for i := range painters {
		painters[i] = newPainter[P](d)
	}
	if err := wave(painters, w, h, (*painter[P]).macroblock); err != nil {
		return err
	}
	for _, s := range d.slices {
		if !s.noDeblock {
			return wave(painters, w, h, (*painter[P]).deblock)
		}
	}
	return nil
}

// wave calls fn for each macroblock, in several rows at once: each after
// those to its left, and after the one above and to the right.
func wave[T any](workers []T, w, h int, fn func(t T, x, y int)) error {
	if len(workers) == 1 {
		for y := range h {
			for x := range w {
				fn(workers[0], x, y)
			}
		}
		return nil
	}
	const part = 4 // macroblocks that are done at a time
	done := make([]struct {
		n atomic.Int32 // macroblocks of a row
		_ [60]byte
	}, h)
	var failed atomic.Pointer[error]
	run := func(t T, y, from, to int) {
		defer func() { // (the others would wait for it)
			if r := recover(); r != nil {
				err := fmt.Errorf("%w: %v", errCorrupt, r)
				failed.Store(&err)
			}
		}()
		for x := from; x < to; x++ {
			fn(t, x, y)
		}
	}
	var next atomic.Int32
	var wg sync.WaitGroup
	for _, t := range workers {
		wg.Go(func() {
			for y := int(next.Add(1)) - 1; y < h; y = int(next.Add(1)) - 1 {
				for x := 0; x < w; x += part {
					if y > 0 {
						// The rows go at the same speed: this is over soon.
						for need := int32(min(x+part+1, w)); done[y-1].n.Load() < need; {
							runtime.Gosched()
						}
					}
					run(t, y, x, min(w, x+part))
					done[y].n.Store(int32(min(w, x+part)))
				}
			}
		})
	}
	wg.Wait()
	if err := failed.Load(); err != nil {
		return *err
	}
	return nil
}
