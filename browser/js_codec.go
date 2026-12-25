package browser

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"errors"
	"hash"
	"hash/adler32"
	"hash/crc32"
	"io"
	"runtime"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"

	"github.com/adrianliechti/scout/js"
)

// Natives behind CompressionStream / DecompressionStream, TextDecoder and
// TextEncoder.encodeInto (streams.js, polyfill.js).

// codecChunkSize bounds the size of each output chunk handed back to JS, so
// a large output is enqueued as several chunks.
const codecChunkSize = 64 * 1024

func (c *Context) installCodec(n *js.Object) {
	vm := c.realm()
	chunks := func(b []byte) js.Value {
		var out []any
		for len(b) > 0 {
			k := len(b)
			if k > codecChunkSize {
				k = codecChunkSize
			}
			out = append(out, vm.NewArrayBuffer(append([]byte(nil), b[:k]...)))
			b = b[k:]
		}
		return toValue(vm, out).Object().Value()
	}
	// compressor(format) -> {write(bytes) -> [ArrayBuffer], finish() -> [ArrayBuffer]}
	_ = n.Set("compressor", newFn(vm, "compressor", func(call *js.Call) (js.Value, error) {
		z := newCompressor(call.String(0))
		o := vm.NewObject()
		_ = o.Set("write", newFn(vm, "write", func(call *js.Call) (js.Value, error) {
			return chunks(z.write(bytesOf(call.Arg(0)))), nil
		}))
		_ = o.Set("finish", newFn(vm, "finish", func(*js.Call) (js.Value, error) { return chunks(z.finish()), nil }))
		return o.Value(), nil
	}))
	// decompressor(format) -> {write(bytes), finish()} each returning
	// {chunks: [ArrayBuffer], error: string|null}; output produced before an
	// error is still returned.
	_ = n.Set("decompressor", newFn(vm, "decompressor", func(call *js.Call) (js.Value, error) {
		h := &decompressorHandle{d: newDecompressor(call.String(0))}
		runtime.SetFinalizer(h, func(h *decompressorHandle) { h.d.abandon() })
		result := func(out []byte, err error) js.Value {
			r := vm.NewObject()
			_ = r.Set("chunks", chunks(out))
			if err != nil {
				_ = r.Set("error", js.Str(err.Error()))
			} else {
				_ = r.Set("error", js.Null)
			}
			return r.Value()
		}
		o := vm.NewObject()
		_ = o.Set("write", newFn(vm, "write", func(call *js.Call) (js.Value, error) {
			return result(h.d.write(append([]byte(nil), bytesOf(call.Arg(0))...))), nil
		}))
		_ = o.Set("finish", newFn(vm, "finish", func(*js.Call) (js.Value, error) { return result(h.d.finish()), nil }))
		return o.Value(), nil
	}))
	// textDecoder(encodingName) -> {decode(bytes, stream) -> string|null}
	// (null: a decoding error, for fatal mode), reset()}.
	_ = n.Set("textDecoder", newFn(vm, "textDecoder", func(call *js.Call) (js.Value, error) {
		d := newTextDecoder(call.String(0))
		if d == nil {
			return js.Null, nil
		}
		fatal := call.Bool(1)
		o := vm.NewObject()
		_ = o.Set("decode", newFn(vm, "decode", func(call *js.Call) (js.Value, error) {
			s, ok := d.decode(bytesOf(call.Arg(0)), !call.Bool(1), fatal)
			if !ok {
				d.reset()
				return js.Null, nil
			}
			return js.Str(s), nil
		}))
		_ = o.Set("reset", newFn(vm, "reset", func(*js.Call) (js.Value, error) { d.reset(); return js.Undefined, nil }))
		return o.Value(), nil
	}))
	// encodingName(label) -> canonical lowercase name, or null when the label
	// is unknown or names the replacement encoding.
	_ = n.Set("encodingName", newFn(vm, "encodingName", func(call *js.Call) (js.Value, error) {
		if name := encodingName(call.String(0)); name != "" {
			return js.Str(name), nil
		}
		return js.Null, nil
	}))
	// encodeInto(string, Uint8Array) -> [read, written]
	_ = n.Set("encodeInto", newFn(vm, "encodeInto", func(call *js.Call) (js.Value, error) {
		src := call.String(0)
		dst := bytesOf(call.Arg(1))
		read, written := 0, 0
		for _, r := range src {
			n := utf8.RuneLen(r)
			if n < 0 {
				r, n = utf8.RuneError, 3
			}
			if written+n > len(dst) {
				break
			}
			utf8.EncodeRune(dst[written:], r)
			written += n
			if r > 0xFFFF {
				read += 2
			} else {
				read++
			}
		}
		return vm.NewArray(js.Int(int64(read)), js.Int(int64(written))).Value(), nil
	}))
}

// ---------------------------------------------------------------------------
// Compression

type compressor struct {
	format  string
	out     bytes.Buffer
	fw      *flate.Writer
	pending []byte // input held back while it may still fit a single small block
	sum     hash.Hash32
	size    uint32
	header  bool
}

// smallInput is how much input is held back before handing it to
// compress/flate. A stream that ends below it is encoded as one fixed-Huffman
// block, the way zlib encodes short input.
const smallInput = 256

func newCompressor(format string) *compressor {
	z := &compressor{format: format}
	switch format {
	case "gzip":
		z.sum = crc32.NewIEEE()
	case "deflate":
		z.sum = adler32.New()
	}
	return z
}

func (z *compressor) writeHeader() {
	if z.header {
		return
	}
	z.header = true
	switch z.format {
	case "gzip":
		z.out.Write([]byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 0xff})
	case "deflate":
		z.out.Write([]byte{0x78, 0x9c})
	}
}

func (z *compressor) write(p []byte) []byte {
	z.writeHeader()
	if len(p) > 0 {
		if z.sum != nil {
			z.sum.Write(p)
		}
		z.size += uint32(len(p))
		if z.fw == nil {
			z.pending = append(z.pending, p...)
			if len(z.pending) > smallInput {
				z.fw, _ = flate.NewWriter(&z.out, 6)
				_, _ = z.fw.Write(z.pending)
				z.pending = nil
			}
		} else {
			_, _ = z.fw.Write(p)
		}
	}
	return z.take()
}

func (z *compressor) finish() []byte {
	z.writeHeader()
	if z.fw != nil {
		_ = z.fw.Close()
	} else {
		z.out.Write(fixedHuffmanBlock(z.pending))
		z.pending = nil
	}
	switch z.format {
	case "gzip":
		s := z.sum.Sum32()
		z.out.Write([]byte{byte(s), byte(s >> 8), byte(s >> 16), byte(s >> 24),
			byte(z.size), byte(z.size >> 8), byte(z.size >> 16), byte(z.size >> 24)})
	case "deflate":
		s := z.sum.Sum32()
		z.out.Write([]byte{byte(s >> 24), byte(s >> 16), byte(s >> 8), byte(s)})
	}
	return z.take()
}

func (z *compressor) take() []byte {
	b := append([]byte(nil), z.out.Bytes()...)
	z.out.Reset()
	return b
}

// bitWriter writes a DEFLATE bit stream (least significant bit first).
type bitWriter struct {
	out   []byte
	acc   uint32
	nbits uint
}

func (w *bitWriter) bits(v uint32, n uint) {
	w.acc |= v << w.nbits
	w.nbits += n
	for w.nbits >= 8 {
		w.out = append(w.out, byte(w.acc))
		w.acc >>= 8
		w.nbits -= 8
	}
}

// huff writes a Huffman code, which is stored most significant bit first.
func (w *bitWriter) huff(code uint32, n uint) {
	var r uint32
	for i := uint(0); i < n; i++ {
		r = r<<1 | (code>>i)&1
	}
	w.bits(r, n)
}

func (w *bitWriter) flush() []byte {
	if w.nbits > 0 {
		w.out = append(w.out, byte(w.acc))
		w.acc, w.nbits = 0, 0
	}
	return w.out
}

func (w *bitWriter) literal(v int) {
	switch {
	case v < 144:
		w.huff(uint32(0x30+v), 8)
	case v < 256:
		w.huff(uint32(0x190+v-144), 9)
	case v < 280:
		w.huff(uint32(v-256), 7)
	default:
		w.huff(uint32(0xc0+v-280), 8)
	}
}

var lengthBase = [29]int{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31, 35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258}
var lengthExtra = [29]uint{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
var distBase = [30]int{1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193, 257, 385, 513, 769, 1025, 1537, 2049, 3073, 4097, 6145, 8193, 12289, 16385, 24577}
var distExtra = [30]uint{0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13}

// fixedHuffmanBlock encodes p as a single final block with the fixed Huffman
// codes, using a simple greedy LZ77 match search.
func fixedHuffmanBlock(p []byte) []byte {
	w := &bitWriter{}
	w.bits(1, 1) // BFINAL
	w.bits(1, 2) // BTYPE = fixed
	for i := 0; i < len(p); {
		bestLen, bestDist := 0, 0
		for j := i - 1; j >= 0 && i-j <= 32768; j-- {
			l := 0
			for i+l < len(p) && l < 258 && p[j+l] == p[i+l] {
				l++
			}
			if l > bestLen {
				bestLen, bestDist = l, i-j
			}
		}
		if bestLen < 3 {
			w.literal(int(p[i]))
			i++
			continue
		}
		k := 28
		for lengthBase[k] > bestLen {
			k--
		}
		w.literal(257 + k)
		w.bits(uint32(bestLen-lengthBase[k]), lengthExtra[k])
		d := 29
		for distBase[d] > bestDist {
			d--
		}
		w.huff(uint32(d), 5)
		w.bits(uint32(bestDist-distBase[d]), distExtra[d])
		i += bestLen
	}
	w.literal(256)
	return w.flush()
}

// ---------------------------------------------------------------------------
// Decompression: compress/* readers are pull based, so each stream runs one
// in a goroutine fed chunk by chunk. A write hands over its chunk and waits
// until the reader has consumed it (or finished, or failed).

type decompressor struct {
	format   string
	in       chan []byte // nil: end of input
	ev       chan error  // errStarved, errDone or a decoding error
	out      bytes.Buffer
	buf      []byte // current input chunk, owned by the goroutine
	started  bool   // the goroutine was started
	fed      bool   // the goroutine received input (goroutine side)
	running  bool   // the goroutine waits for input
	finished bool   // the compressed stream ended
	err      error  // sticky
	head     int    // gzip magic bytes checked so far
}

type decompressorHandle struct{ d *decompressor }

var (
	errStarved      = errors.New("starved")
	errDone         = errors.New("done")
	errTrailingData = errors.New("Junk found after end of compressed data.")
)

func newDecompressor(format string) *decompressor {
	return &decompressor{format: format, in: make(chan []byte), ev: make(chan error, 1)}
}

// ReadByte and Read implement flate.Reader, so no reader buffers ahead.
func (d *decompressor) ReadByte() (byte, error) {
	for len(d.buf) == 0 {
		if err := d.more(); err != nil {
			return 0, err
		}
	}
	b := d.buf[0]
	d.buf = d.buf[1:]
	return b, nil
}

func (d *decompressor) Read(p []byte) (int, error) {
	for len(d.buf) == 0 {
		if err := d.more(); err != nil {
			return 0, err
		}
	}
	n := copy(p, d.buf)
	d.buf = d.buf[n:]
	return n, nil
}

func (d *decompressor) more() error {
	if d.fed {
		d.ev <- errStarved
	}
	d.fed = true
	b, ok := <-d.in
	if !ok || b == nil {
		return io.EOF
	}
	d.buf = b
	return nil
}

// run inflates the input. The gzip and zlib framing is handled here rather
// than by compress/gzip and compress/zlib, which only hand out the last
// inflated bytes once the trailer has arrived.
func (d *decompressor) run() {
	err := d.inflate()
	if err == nil {
		d.ev <- errDone
		return
	}
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	d.ev <- err
}

var (
	errGzipHeader = errors.New("invalid gzip header")
	errZlibHeader = errors.New("invalid zlib header")
	errChecksum   = errors.New("checksum mismatch")
)

func (d *decompressor) inflate() error {
	var sum hash.Hash32
	switch d.format {
	case "gzip":
		if err := d.gzipHeader(); err != nil {
			return err
		}
		sum = crc32.NewIEEE()
	case "deflate":
		var h [2]byte
		if _, err := io.ReadFull(d, h[:]); err != nil {
			return err
		}
		if h[0]&0x0f != 8 || h[0]>>4 > 7 || (uint16(h[0])<<8|uint16(h[1]))%31 != 0 {
			return errZlibHeader
		}
		if h[1]&0x20 != 0 {
			return zlib.ErrDictionary
		}
		sum = adler32.New()
	}
	fr := flate.NewReader(d)
	buf := make([]byte, 32*1024)
	var size uint32
	for {
		n, err := fr.Read(buf)
		d.out.Write(buf[:n])
		if sum != nil {
			sum.Write(buf[:n])
		}
		size += uint32(n)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	switch d.format {
	case "gzip":
		var t [8]byte
		if _, err := io.ReadFull(d, t[:]); err != nil {
			return err
		}
		c := sum.Sum32()
		if t != [8]byte{byte(c), byte(c >> 8), byte(c >> 16), byte(c >> 24), byte(size), byte(size >> 8), byte(size >> 16), byte(size >> 24)} {
			return errChecksum
		}
	case "deflate":
		var t [4]byte
		if _, err := io.ReadFull(d, t[:]); err != nil {
			return err
		}
		c := sum.Sum32()
		if t != [4]byte{byte(c >> 24), byte(c >> 16), byte(c >> 8), byte(c)} {
			return errChecksum
		}
	}
	return nil
}

func (d *decompressor) gzipHeader() error {
	var h [10]byte
	if _, err := io.ReadFull(d, h[:]); err != nil {
		return err
	}
	if h[0] != 0x1f || h[1] != 0x8b || h[2] != 8 || h[3]&0xe0 != 0 {
		return errGzipHeader
	}
	flg := h[3]
	if flg&0x04 != 0 { // FEXTRA
		var l [2]byte
		if _, err := io.ReadFull(d, l[:]); err != nil {
			return err
		}
		if _, err := io.CopyN(io.Discard, d, int64(l[0])|int64(l[1])<<8); err != nil {
			return err
		}
	}
	for _, bit := range []byte{0x08, 0x10} { // FNAME, FCOMMENT
		if flg&bit != 0 {
			for {
				b, err := d.ReadByte()
				if err != nil {
					return err
				}
				if b == 0 {
					break
				}
			}
		}
	}
	if flg&0x02 != 0 { // FHCRC
		var c [2]byte
		if _, err := io.ReadFull(d, c[:]); err != nil {
			return err
		}
	}
	return nil
}

func (d *decompressor) take() []byte {
	b := append([]byte(nil), d.out.Bytes()...)
	d.out.Reset()
	return b
}

func (d *decompressor) handle(ev error) error {
	if ev != errStarved {
		d.running = false
	}
	switch ev {
	case errStarved:
		return nil
	case errDone:
		d.finished = true
		if len(d.buf) > 0 {
			d.err = errTrailingData
		}
	default:
		d.finished = true
		d.err = decodeError(ev)
	}
	return d.err
}

func decodeError(err error) error {
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		return errors.New("The compressed data was truncated.")
	case errors.Is(err, zlib.ErrDictionary):
		return errors.New("A preset dictionary is not supported.")
	case errors.Is(err, errChecksum):
		return errors.New("The compressed data failed its checksum.")
	}
	return errors.New("The compressed data was not valid: " + err.Error())
}

func (d *decompressor) write(p []byte) ([]byte, error) {
	if d.err != nil {
		return nil, d.err
	}
	if len(p) == 0 {
		return nil, nil
	}
	if d.finished {
		d.err = errTrailingData
		return nil, d.err
	}
	// compress/gzip reads the whole 10-byte header before checking it: check
	// the magic number and method as they arrive.
	if d.format == "gzip" {
		for i := 0; i < len(p) && d.head < 3; i++ {
			if p[i] != [3]byte{0x1f, 0x8b, 8}[d.head] {
				d.abandon()
				d.finished = true
				d.err = decodeError(errGzipHeader)
				return nil, d.err
			}
			d.head++
		}
	}
	d.start()
	d.in <- p
	err := d.handle(<-d.ev)
	return d.take(), err
}

func (d *decompressor) finish() ([]byte, error) {
	if d.err != nil {
		return nil, d.err
	}
	if !d.finished {
		d.start()
		d.in <- nil
		if err := d.handle(<-d.ev); err != nil {
			return d.take(), err
		}
		if !d.finished {
			d.err = decodeError(io.ErrUnexpectedEOF)
			return d.take(), d.err
		}
	}
	return d.take(), nil
}

func (d *decompressor) start() {
	if !d.started {
		d.started = true
		d.running = true
		go d.run()
	}
}

// abandon ends the goroutine of a stream that is never finished (its last
// event goes to the buffered channel).
func (d *decompressor) abandon() {
	if d.running {
		d.running = false
		close(d.in)
	}
}

// ---------------------------------------------------------------------------
// Text decoding (WHATWG Encoding): UTF-8 and UTF-16 by hand, for the exact
// error handling and streaming; legacy encodings through x/text.

func encodingName(label string) string {
	label = strings.ToLower(strings.Trim(label, "\t\n\f\r "))
	switch label {
	case "utf-8", "utf8", "unicode-1-1-utf-8", "unicode11utf8", "unicode20utf8", "x-unicode20utf8":
		return "utf-8"
	case "x-user-defined":
		return "x-user-defined"
	}
	if !encLabelChars(label) {
		return ""
	}
	_, name := charset.Lookup(label)
	if name == "" || name == "replacement" {
		return ""
	}
	return strings.ToLower(name)
}

// encLabelChars reports whether a trimmed label has only the characters
// labels are made of (printable ASCII). charset.Lookup trims Unicode
// spaces too, so " \vutf-8" or "\u00a0utf-8" would otherwise match.
func encLabelChars(label string) bool {
	for i := 0; i < len(label); i++ {
		if label[i] <= 0x20 || label[i] >= 0x7F {
			return false
		}
	}
	return true
}

type textDecoder struct {
	kind string // utf-8, utf-16le, utf-16be, x-user-defined, legacy
	// UTF-8 state
	needed, seen int
	cp           rune
	lower, upper byte
	// UTF-16 state
	lead     int // -1: none
	leadSurr rune
	// single-byte
	cm *charmap.Charmap
	// legacy
	enc     encoding.Encoding
	tr      transform.Transformer
	pending []byte
}

func newTextDecoder(name string) *textDecoder {
	d := &textDecoder{kind: name}
	switch name {
	case "utf-8", "utf-16le", "utf-16be", "x-user-defined":
	default:
		if e, err := htmlindex.Get(name); err == nil {
			if cm, ok := e.(*charmap.Charmap); ok {
				d.kind, d.cm = "single", cm
				break
			}
		}
		enc, _ := charset.Lookup(name)
		if enc == nil {
			return nil
		}
		d.kind = "legacy"
		d.enc = enc
	}
	d.reset()
	return d
}

func (d *textDecoder) reset() {
	d.needed, d.seen, d.cp, d.lower, d.upper = 0, 0, 0, 0x80, 0xBF
	d.lead, d.leadSurr = -1, 0
	d.pending = nil
	if d.enc != nil {
		d.tr = d.enc.NewDecoder()
	}
}

// decode decodes p; flush ends the stream. ok is false on an error in fatal
// mode.
func (d *textDecoder) decode(p []byte, flush, fatal bool) (string, bool) {
	// Stylesheets and complete UTF-8 responses are normally valid.
	// A chunk in the middle of a code point still needs the state machine.
	if d.kind == "utf-8" && d.needed == 0 && utf8.Valid(p) {
		return string(p), true
	}
	var sb strings.Builder
	bad := false
	emitErr := func() {
		bad = true
		sb.WriteRune(utf8.RuneError)
	}
	switch d.kind {
	case "utf-8":
		for i := 0; i < len(p); i++ {
			b := p[i]
			if d.needed == 0 {
				switch {
				case b <= 0x7F:
					sb.WriteByte(b)
				case b >= 0xC2 && b <= 0xDF:
					d.needed, d.cp = 1, rune(b&0x1F)
				case b >= 0xE0 && b <= 0xEF:
					if b == 0xE0 {
						d.lower = 0xA0
					} else if b == 0xED {
						d.upper = 0x9F
					}
					d.needed, d.cp = 2, rune(b&0xF)
				case b >= 0xF0 && b <= 0xF4:
					if b == 0xF0 {
						d.lower = 0x90
					} else if b == 0xF4 {
						d.upper = 0x8F
					}
					d.needed, d.cp = 3, rune(b&0x7)
				default:
					emitErr()
				}
				continue
			}
			if b < d.lower || b > d.upper {
				d.needed, d.seen, d.cp, d.lower, d.upper = 0, 0, 0, 0x80, 0xBF
				emitErr()
				i-- // reprocess this byte
				continue
			}
			d.lower, d.upper = 0x80, 0xBF
			d.cp = d.cp<<6 | rune(b&0x3F)
			d.seen++
			if d.seen == d.needed {
				sb.WriteRune(d.cp)
				d.needed, d.seen, d.cp = 0, 0, 0
			}
		}
		if flush && d.needed != 0 {
			d.needed, d.seen, d.cp, d.lower, d.upper = 0, 0, 0, 0x80, 0xBF
			emitErr()
		}
	case "utf-16le", "utf-16be":
		be := d.kind == "utf-16be"
		for _, b := range p {
			if d.lead < 0 {
				d.lead = int(b)
				continue
			}
			var unit rune
			if be {
				unit = rune(d.lead)<<8 | rune(b)
			} else {
				unit = rune(b)<<8 | rune(d.lead)
			}
			d.lead = -1
			if d.leadSurr != 0 {
				lead := d.leadSurr
				d.leadSurr = 0
				if unit >= 0xDC00 && unit <= 0xDFFF {
					sb.WriteRune(0x10000 + (lead-0xD800)<<10 + (unit - 0xDC00))
					continue
				}
				emitErr()
			}
			switch {
			case unit >= 0xD800 && unit <= 0xDBFF:
				d.leadSurr = unit
			case unit >= 0xDC00 && unit <= 0xDFFF:
				emitErr()
			default:
				sb.WriteRune(unit)
			}
		}
		if flush && (d.lead >= 0 || d.leadSurr != 0) {
			d.lead, d.leadSurr = -1, 0
			emitErr()
		}
	case "x-user-defined":
		for _, b := range p {
			if b < 0x80 {
				sb.WriteByte(b)
			} else {
				sb.WriteRune(0xF780 + rune(b) - 0x80)
			}
		}
	case "single":
		for _, b := range p {
			if b < 0x80 {
				sb.WriteByte(b)
				continue
			}
			r := d.cm.DecodeByte(b)
			if r == utf8.RuneError && b <= 0x9F {
				// The Encoding standard's indexes map these bytes to the
				// C1 controls; x/text leaves them undefined.
				r = rune(b)
			}
			if r == utf8.RuneError {
				emitErr()
				continue
			}
			sb.WriteRune(r)
		}
	default:
		src := append(d.pending, p...)
		d.pending = nil
		dst := make([]byte, 4*len(src)+16)
		for {
			nDst, nSrc, err := d.tr.Transform(dst, src, flush)
			sb.Write(dst[:nDst])
			src = src[nSrc:]
			if err == transform.ErrShortDst {
				continue
			}
			if err == transform.ErrShortSrc && !flush {
				d.pending = append([]byte(nil), src...)
			} else if err != nil && len(src) > 0 {
				emitErr()
			}
			break
		}
		if flush {
			d.tr.Reset()
		}
		if fatal && strings.ContainsRune(sb.String(), utf8.RuneError) {
			bad = true
		}
	}
	if bad && fatal {
		return "", false
	}
	return sb.String(), true
}
