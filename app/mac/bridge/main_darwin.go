// Command bridge links the Scout engine to Swift, built as a C
// archive (go build -buildmode=c-archive) that the Swift app links: it
// implements the C interface of Sources/ScoutEngine/include/scout.h.
package main

/*
#cgo CFLAGS: -I${SRCDIR}/../Sources/ScoutEngine/include -DSCOUT_TYPES_ONLY
#include <stdlib.h>
#include "scout.h"

static void callFrame(scout_callbacks *cb, const scout_frame *f) {
	if (cb->frame) cb->frame(cb->context, f);
}
static void callLocation(scout_callbacks *cb, const char *url, const char *title, int32_t back, int32_t forward, int32_t loading, const uint8_t *icon) {
	if (cb->location) cb->location(cb->context, url, title, back, forward, loading, icon);
}
static void callHover(scout_callbacks *cb, const char *cursor, const char *link) {
	if (cb->hover) cb->hover(cb->context, cursor, link);
}
static void callOpen(scout_callbacks *cb, const char *url) {
	if (cb->open) cb->open(cb->context, url);
}
static void callClipboard(scout_callbacks *cb, const char *text) {
	if (cb->clipboard) cb->clipboard(cb->context, text);
}
static void callDevTools(scout_callbacks *cb, const char *messages) {
	if (cb->devtools) cb->devtools(cb->context, messages);
}
static void callHighlight(scout_callbacks *cb, const scout_highlight *h) {
	if (cb->highlight) cb->highlight(cb->context, h);
}
static void callInspectMode(scout_callbacks *cb, int32_t on) {
	if (cb->inspect_mode) cb->inspect_mode(cb->context, on);
}
static void callMediaOpen(scout_callbacks *cb, int32_t player, const scout_media_track *tracks, int32_t n) {
	if (cb->media_open) cb->media_open(cb->context, player, tracks, n);
}
static void callMediaEnqueue(scout_callbacks *cb, int32_t player, int32_t track, const scout_media_sample *samples, int32_t n) {
	if (cb->media_enqueue) cb->media_enqueue(cb->context, player, track, samples, n);
}
static void callMediaFlush(scout_callbacks *cb, int32_t player) {
	if (cb->media_flush) cb->media_flush(cb->context, player);
}
static void callMediaPlayback(scout_callbacks *cb, int32_t player, double time, double rate, double volume, int32_t muted) {
	if (cb->media_playback) cb->media_playback(cb->context, player, time, rate, volume, muted);
}
static void callMediaClose(scout_callbacks *cb, int32_t player) {
	if (cb->media_close) cb->media_close(cb->context, player);
}
static void callMediaReformat(scout_callbacks *cb, int32_t player, int32_t track, const scout_media_track *t) {
	if (cb->media_reformat) cb->media_reformat(cb->context, player, track, t);
}
static int32_t callDecoderSupported(scout_callbacks *cb, const scout_media_track *t) {
	return cb->decoder_supported ? cb->decoder_supported(cb->context, t) : 0;
}
static void callDecoderOpen(scout_callbacks *cb, int32_t decoder, const scout_media_track *t) {
	if (cb->decoder_open) cb->decoder_open(cb->context, decoder, t);
}
static void callDecoderReformat(scout_callbacks *cb, int32_t decoder, const scout_media_track *t) {
	if (cb->decoder_reformat) cb->decoder_reformat(cb->context, decoder, t);
}
static void callDecoderDecode(scout_callbacks *cb, int32_t decoder, const scout_media_sample *s) {
	if (cb->decoder_decode) cb->decoder_decode(cb->context, decoder, s);
}
static void callDecoderFlush(scout_callbacks *cb, int32_t decoder) {
	if (cb->decoder_flush) cb->decoder_flush(cb->context, decoder);
}
static void callDecoderClose(scout_callbacks *cb, int32_t decoder) {
	if (cb->decoder_close) cb->decoder_close(cb->context, decoder);
}

*/
import "C"

import (
	"image"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/cgo"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"github.com/adrianliechti/scout/app/internal/engine"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/devtools"
)

func main() {}

// A crash of the engine (a panic, or a signal in code it called) writes
// what Go knows about it to ~/Library/Logs/Scout/engine-crash.log as well:
// an app's standard error goes nowhere, and macOS's crash report shows
// the crashing goroutine as a bare raise.
func init() {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := filepath.Join(home, "Library", "Logs", "Scout")
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "engine-crash.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	f.Close() // (SetCrashOutput holds a duplicate)
}

// SCOUT_CPUPROFILE=<file> profiles the engine for SCOUT_CPUPROFILE_SECONDS
// (default 15).
func init() {
	path := os.Getenv("SCOUT_CPUPROFILE")
	if path == "" {
		return
	}
	f, err := os.Create(path)
	if err != nil {
		log.Print(err)
		return
	}
	if err := pprof.StartCPUProfile(f); err != nil {
		log.Print(err)
		return
	}
	secs, _ := strconv.Atoi(os.Getenv("SCOUT_CPUPROFILE_SECONDS"))
	if secs <= 0 {
		secs = 15
	}
	time.AfterFunc(time.Duration(secs)*time.Second, func() {
		pprof.StopCPUProfile()
		f.Close()
		log.Printf("scout: wrote %s", path)
	})
}

var (
	browserOnce sync.Once
	shared      *browser.Browser
	players     struct {
		video *browser.VideoPlayer
		audio *browser.AudioPlayer
	}
)

// theBrowser returns the browser the tabs share (cookies, cache).
func theBrowser() *browser.Browser {
	browserOnce.Do(func() { shared = browser.New(browser.Options{Video: players.video, Audio: players.audio}) })
	return shared
}

//export scout_set_players
func scout_set_players(video, audio *C.char) {
	v, a := engine.ParseMediaTypes(goString(video)), engine.ParseMediaTypes(goString(audio))
	players.video, players.audio = nil, nil
	if len(v) > 0 {
		players.video = &browser.VideoPlayer{Types: v}
	}
	if len(a) > 0 {
		players.audio = &browser.AudioPlayer{Types: a}
	}
}

func tabOf(h C.scout_tab) *engine.Tab {
	if h == 0 {
		return nil
	}
	t, _ := cgo.Handle(h).Value().(*engine.Tab)
	return t
}

//export scout_tab_new
func scout_tab_new(cb C.scout_callbacks, width, height, scale C.double, dark C.int32_t, input *C.char) C.scout_tab {
	// the callbacks, where the C helpers find them for the tab's lifetime
	callbacks := (*C.scout_callbacks)(C.malloc(C.sizeof_scout_callbacks))
	*callbacks = cb
	t := engine.NewTab(theBrowser(), &cView{cb: callbacks}, float64(width), float64(height), float64(scale), dark != 0, goString(input))
	return C.scout_tab(cgo.NewHandle(t))
}

//export scout_tab_close
func scout_tab_close(h C.scout_tab) {
	t := tabOf(h)
	if t == nil {
		return
	}
	cgo.Handle(h).Delete()
	t.Close()
	// (the view's callbacks stay allocated: a goroutine of the tab may be
	// calling one still)
}

//export scout_tab_navigate
func scout_tab_navigate(h C.scout_tab, input *C.char) {
	if t := tabOf(h); t != nil {
		t.Navigate(goString(input))
	}
}

//export scout_tab_back
func scout_tab_back(h C.scout_tab) {
	if t := tabOf(h); t != nil {
		t.Back()
	}
}

//export scout_tab_forward
func scout_tab_forward(h C.scout_tab) {
	if t := tabOf(h); t != nil {
		t.Forward()
	}
}

//export scout_tab_reload
func scout_tab_reload(h C.scout_tab) {
	if t := tabOf(h); t != nil {
		t.Reload()
	}
}

//export scout_tab_stop
func scout_tab_stop(h C.scout_tab) {
	if t := tabOf(h); t != nil {
		t.Stop()
	}
}

//export scout_tab_set_dark
func scout_tab_set_dark(h C.scout_tab, dark C.int32_t) {
	if t := tabOf(h); t != nil {
		t.SetPrefersDark(dark != 0)
	}
}

//export scout_tab_resize
func scout_tab_resize(h C.scout_tab, width, height, scale C.double) {
	if t := tabOf(h); t != nil {
		t.Resize(float64(width), float64(height), float64(scale))
	}
}

//export scout_tab_scroll_to
func scout_tab_scroll_to(h C.scout_tab, x, y C.double, seq C.uint64_t) {
	if t := tabOf(h); t != nil {
		t.ScrollTo(float64(x), float64(y), uint64(seq))
	}
}

//export scout_tab_mouse_move
func scout_tab_mouse_move(h C.scout_tab, x, y C.double, buttons C.int32_t) {
	if t := tabOf(h); t != nil {
		t.MouseMove(float64(x), float64(y), int(buttons))
	}
}

//export scout_tab_mouse_button
func scout_tab_mouse_button(h C.scout_tab, down C.int32_t, x, y C.double, button, clicks, modifiers C.int32_t) {
	t := tabOf(h)
	if t == nil {
		return
	}
	if down != 0 {
		t.MouseDown(float64(x), float64(y), int(button), int(clicks), int(modifiers))
	} else {
		t.MouseUp(float64(x), float64(y), int(button), int(clicks), int(modifiers))
	}
}

//export scout_tab_wheel
func scout_tab_wheel(h C.scout_tab, x, y, dx, dy C.double, scroll C.int32_t) {
	if t := tabOf(h); t != nil {
		t.Wheel(float64(x), float64(y), float64(dx), float64(dy), scroll != 0)
	}
}

//export scout_tab_key
func scout_tab_key(h C.scout_tab, down, keyCode C.int32_t, chars *C.char, flags C.uint64_t) {
	t := tabOf(h)
	if t == nil {
		return
	}
	if k, ok := macKey(int(keyCode), goString(chars), uint64(flags)); ok {
		t.Key(down != 0, k)
	}
}

//export scout_tab_insert_text
func scout_tab_insert_text(h C.scout_tab, text *C.char) {
	if t := tabOf(h); t != nil {
		item := browser.ClipboardItem{"text/plain": []byte(goString(text))}
		t.Paste(func() browser.ClipboardItem { return item })
	}
}

//export scout_tab_copy
func scout_tab_copy(h C.scout_tab) {
	if t := tabOf(h); t != nil {
		t.Copy()
	}
}

//export scout_tab_select_all
func scout_tab_select_all(h C.scout_tab) {
	if t := tabOf(h); t != nil {
		t.SelectAll()
	}
}

var (
	frontendOnce sync.Once
	frontendHTML *C.char // (never freed)
)

//export scout_devtools_frontend
func scout_devtools_frontend() *C.char {
	frontendOnce.Do(func() { frontendHTML = C.CString(devtools.FrontendHTML()) })
	return frontendHTML
}

//export scout_tab_devtools_connect
func scout_tab_devtools_connect(h C.scout_tab) {
	if t := tabOf(h); t != nil {
		t.DevToolsConnect()
	}
}

//export scout_tab_devtools_send
func scout_tab_devtools_send(h C.scout_tab, message *C.char) {
	if t := tabOf(h); t != nil {
		t.DevToolsSend(goString(message))
	}
}

//export scout_tab_devtools_disconnect
func scout_tab_devtools_disconnect(h C.scout_tab) {
	if t := tabOf(h); t != nil {
		t.DevToolsDisconnect()
	}
}

func goString(s *C.char) string {
	if s == nil {
		return ""
	}
	return C.GoString(s)
}

// cView is the Swift window, through its callbacks.
type cView struct {
	cb *C.scout_callbacks
}

// calloc returns a C array of n zeroed T, freed by free.
func calloc[T any](n int) ([]T, func()) {
	if n == 0 {
		return nil, func() {}
	}
	var zero T
	p := C.calloc(C.size_t(n), C.size_t(unsafe.Sizeof(zero)))
	return unsafe.Slice((*T)(p), n), func() { C.free(p) }
}

func cbool(b bool) C.int32_t {
	if b {
		return 1
	}
	return 0
}

// pixels returns the address of an image's first pixel, pinned until the
// pinner is unpinned.
func pixels(pin *runtime.Pinner, img *image.RGBA) *C.uint8_t {
	if img == nil || len(img.Pix) == 0 {
		return nil
	}
	pin.Pin(&img.Pix[0])
	return (*C.uint8_t)(unsafe.Pointer(&img.Pix[0]))
}

func (v *cView) ShowFrame(f browser.CompositorFrame, s engine.ScrollState) {
	var pin runtime.Pinner
	defer pin.Unpin()
	bg := f.Background
	cf := C.scout_frame{
		reset:             cbool(f.Reset),
		generation:        C.uint64_t(f.Generation),
		scale:             C.double(f.Scale),
		tile_size:         C.int32_t(f.TileSize),
		width:             C.double(f.Width),
		height:            C.double(f.Height),
		viewport_width:    C.double(f.ViewportWidth),
		viewport_height:   C.double(f.ViewportHeight),
		scroll_x:          C.double(s.X),
		scroll_y:          C.double(s.Y),
		page_scrolled:     cbool(s.PageScrolled),
		smooth:            cbool(s.Smooth),
		user_scroll_seq:   C.uint64_t(s.UserSeq),
		user_scroll_x:     cbool(f.UserScrollX),
		user_scroll_y:     cbool(f.UserScrollY),
		wheel_canceled:    cbool(s.WheelCanceled),
		background:        C.uint32_t(uint32(bg.R)<<24 | uint32(bg.G)<<16 | uint32(bg.B)<<8 | uint32(bg.A)),
		layers_changed:    cbool(f.LayersChanged),
		scrollers_changed: cbool(f.ScrollersChanged),
	}

	layers, freeLayers := calloc[C.scout_layer](len(f.Layers))
	defer freeLayers()
	for i, l := range f.Layers {
		cl := &layers[i]
		cl.id, cl.kind, cl.opaque = C.int32_t(l.ID), C.int32_t(l.Kind), cbool(l.Opaque)
		sc := &l.Sticky
		cl.rect = [4]C.double{C.double(sc.Rect.X), C.double(sc.Rect.Y), C.double(sc.Rect.W), C.double(sc.Rect.H)}
		cl.container = [4]C.double{C.double(sc.Container.X), C.double(sc.Container.Y), C.double(sc.Container.W), C.double(sc.Container.H)}
		cl.inset = [4]C.double{C.double(sc.Inset[0]), C.double(sc.Inset[1]), C.double(sc.Inset[2]), C.double(sc.Inset[3])}
		cl.view_width, cl.view_height = C.double(sc.Width), C.double(sc.Height)
		if l.Kind == browser.VideoLayer {
			v := &l.Video
			cl.player = C.int32_t(v.Player)
			cl.video_rect = [4]C.double{C.double(v.Rect.X), C.double(v.Rect.Y), C.double(v.Rect.W), C.double(v.Rect.H)}
			cl.video_clip = [4]C.double{C.double(v.Clip.X), C.double(v.Clip.Y), C.double(v.Clip.W), C.double(v.Clip.H)}
			cl.video_fixed, cl.video_stuck, cl.video_show = cbool(v.Fixed), cbool(v.Stuck), cbool(v.Show)
			cl.video_fit = videoFit(v.Fit)
		}
	}
	cf.nlayers = C.int32_t(len(layers))
	if len(layers) > 0 {
		cf.layers = &layers[0]
	}

	drops, freeDrops := calloc[C.scout_tile_ref](len(f.Drops))
	defer freeDrops()
	for i, d := range f.Drops {
		drops[i] = C.scout_tile_ref{layer: C.int32_t(d.Layer), x: C.int32_t(d.X), y: C.int32_t(d.Y)}
	}
	cf.ndrops = C.int32_t(len(drops))
	if len(drops) > 0 {
		cf.drops = &drops[0]
	}

	tiles, freeTiles := calloc[C.scout_tile](len(f.Tiles))
	defer freeTiles()
	for i, u := range f.Tiles {
		r := u.Image.Bounds()
		tiles[i] = C.scout_tile{
			layer: C.int32_t(u.Layer), x: C.int32_t(u.X), y: C.int32_t(u.Y),
			width: C.int32_t(u.Size.X), height: C.int32_t(u.Size.Y),
			area_x: C.int32_t(r.Min.X), area_y: C.int32_t(r.Min.Y), area_w: C.int32_t(r.Dx()), area_h: C.int32_t(r.Dy()),
			stride: C.int32_t(u.Image.Stride), pixels: pixels(&pin, u.Image),
		}
	}
	cf.ntiles = C.int32_t(len(tiles))
	if len(tiles) > 0 {
		cf.tiles = &tiles[0]
	}

	contents, freeContents := calloc[C.scout_content](len(f.Contents))
	defer freeContents()
	for i, c := range f.Contents {
		cc := &contents[i]
		cc.layer, cc.x, cc.y = C.int32_t(c.Layer), C.double(c.X), C.double(c.Y)
		if c.Image != nil {
			b := c.Image.Bounds()
			cc.width, cc.height, cc.stride = C.int32_t(b.Dx()), C.int32_t(b.Dy()), C.int32_t(c.Image.Stride)
			cc.pixels = pixels(&pin, c.Image)
		}
	}
	cf.ncontents = C.int32_t(len(contents))
	if len(contents) > 0 {
		cf.contents = &contents[0]
	}

	scrollers, freeScrollers := calloc[C.scout_scroller](len(f.Scrollers))
	defer freeScrollers()
	for i, s := range f.Scrollers {
		scrollers[i] = C.scout_scroller{
			rect:  [4]C.double{C.double(s.Rect.X), C.double(s.Rect.Y), C.double(s.Rect.W), C.double(s.Rect.H)},
			fixed: cbool(s.Fixed), scrolls_x: cbool(s.X), scrolls_y: cbool(s.Y),
			scroll_x: C.double(s.ScrollX), scroll_y: C.double(s.ScrollY), max_x: C.double(s.MaxX), max_y: C.double(s.MaxY),
		}
	}
	cf.nscrollers = C.int32_t(len(scrollers))
	if len(scrollers) > 0 {
		cf.scrollers = &scrollers[0]
	}

	C.callFrame(v.cb, &cf)
}

func (v *cView) ShowLocation(loc engine.Location) {
	u, title := C.CString(loc.URL), C.CString(loc.Title)
	defer C.free(unsafe.Pointer(u))
	defer C.free(unsafe.Pointer(title))
	var pin runtime.Pinner
	defer pin.Unpin()
	C.callLocation(v.cb, u, title, cbool(loc.CanGoBack), cbool(loc.CanGoForward), cbool(loc.Loading), pixels(&pin, loc.Icon))
}

func (v *cView) ShowHover(cursor, link string) {
	c, l := C.CString(cursor), C.CString(link)
	defer C.free(unsafe.Pointer(c))
	defer C.free(unsafe.Pointer(l))
	C.callHover(v.cb, c, l)
}

func (v *cView) OpenTab(url string) {
	u := C.CString(url)
	defer C.free(unsafe.Pointer(u))
	C.callOpen(v.cb, u)
}

func (v *cView) SetClipboard(item browser.ClipboardItem) {
	text, ok := item["text/plain"]
	if !ok {
		return
	}
	t := C.CString(string(text))
	defer C.free(unsafe.Pointer(t))
	C.callClipboard(v.cb, t)
}

func (v *cView) DevToolsMessages(messages []byte) {
	m := C.CString(string(messages))
	defer C.free(unsafe.Pointer(m))
	C.callDevTools(v.cb, m)
}

func (v *cView) ShowHighlight(h *devtools.Highlight) {
	if h == nil {
		C.callHighlight(v.cb, nil)
		return
	}
	rect := func(r devtools.Rect) [4]C.double {
		return [4]C.double{C.double(r.X), C.double(r.Y), C.double(r.W), C.double(r.H)}
	}
	label := C.CString(h.Label)
	defer C.free(unsafe.Pointer(label))
	ch := (*C.scout_highlight)(C.calloc(1, C.sizeof_scout_highlight))
	defer C.free(unsafe.Pointer(ch))
	ch.content, ch.padding, ch.border, ch.margin = rect(h.Content), rect(h.Padding), rect(h.Border), rect(h.Margin)
	ch.label = label
	C.callHighlight(v.cb, ch)
}

func (v *cView) ShowInspectMode(on bool) {
	C.callInspectMode(v.cb, cbool(on))
}

// videoFit is an object-fit's SCOUT_FIT_ value.
func videoFit(fit string) C.int32_t {
	switch fit {
	case "cover":
		return C.SCOUT_FIT_COVER
	case "fill":
		return C.SCOUT_FIT_FILL
	case "none":
		return C.SCOUT_FIT_NONE
	case "scale-down":
		return C.SCOUT_FIT_SCALE_DOWN
	}
	return C.SCOUT_FIT_CONTAIN
}

// The window plays the page's media (browser.MediaHost): the callbacks
// get the tracks and samples, valid during the call.

// cTracks fills C tracks of tracks, valid until free is called.
func cTracks(tracks []browser.MediaTrack) (ct []C.scout_media_track, free func()) {
	var pin runtime.Pinner
	ct, freeTracks := calloc[C.scout_media_track](len(tracks))
	var strs []*C.char
	cstr := func(s string) *C.char {
		p := C.CString(s)
		strs = append(strs, p)
		return p
	}
	for i, t := range tracks {
		c := &ct[i]
		c.kind = C.SCOUT_TRACK_VIDEO
		if t.Kind == "audio" {
			c.kind = C.SCOUT_TRACK_AUDIO
		}
		c.format, c.codec, c.config_box = cstr(t.Format), cstr(t.Codec), cstr(t.ConfigBox)
		if len(t.Config) > 0 {
			pin.Pin(&t.Config[0])
			c.config, c.config_size = (*C.uint8_t)(unsafe.Pointer(&t.Config[0])), C.int32_t(len(t.Config))
		}
		c.object_type, c.timescale = C.int32_t(t.ObjectType), C.uint32_t(t.Timescale)
		c.width, c.height = C.int32_t(t.Width), C.int32_t(t.Height)
		c.coded_width, c.coded_height = C.int32_t(t.CodedWidth), C.int32_t(t.CodedHeight)
		c.sample_rate, c.channels = C.double(t.SampleRate), C.int32_t(t.Channels)
	}
	return ct, func() {
		for _, s := range strs {
			C.free(unsafe.Pointer(s))
		}
		freeTracks()
		pin.Unpin()
	}
}

func (v *cView) OpenPlayer(id int, tracks []browser.MediaTrack) {
	ct, free := cTracks(tracks)
	defer free()
	var first *C.scout_media_track
	if len(ct) > 0 {
		first = &ct[0]
	}
	C.callMediaOpen(v.cb, C.int32_t(id), first, C.int32_t(len(ct)))
}

func (v *cView) Reformat(id, track int, t browser.MediaTrack) {
	ct, free := cTracks([]browser.MediaTrack{t})
	defer free()
	C.callMediaReformat(v.cb, C.int32_t(id), C.int32_t(track), &ct[0])
}

func (v *cView) Enqueue(id, track int, samples []browser.MediaSample) {
	if len(samples) == 0 {
		return
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	cs, free := calloc[C.scout_media_sample](len(samples))
	defer free()
	for i, s := range samples {
		c := &cs[i]
		if len(s.Data) > 0 {
			pin.Pin(&s.Data[0])
			c.data, c.size = (*C.uint8_t)(unsafe.Pointer(&s.Data[0])), C.int32_t(len(s.Data))
		}
		c.dts, c.pts, c.duration = C.int64_t(s.DTS), C.int64_t(s.PTS), C.uint32_t(s.Duration)
		c.sync, c.preroll = cbool(s.Sync), cbool(s.Preroll)
	}
	C.callMediaEnqueue(v.cb, C.int32_t(id), C.int32_t(track), &cs[0], C.int32_t(len(cs)))
}

func (v *cView) Flush(id int) { C.callMediaFlush(v.cb, C.int32_t(id)) }

func (v *cView) SetPlayback(id int, p browser.MediaPlayback) {
	C.callMediaPlayback(v.cb, C.int32_t(id), C.double(p.Time), C.double(p.Rate), C.double(p.Volume), cbool(p.Muted))
}

func (v *cView) ClosePlayer(id int) { C.callMediaClose(v.cb, C.int32_t(id)) }

// WebCodecs (browser.CodecHost): the window decodes; its reports come
// back through the scout_decoder_* exports, to each decoder's output.

var decoderOutputs sync.Map // int32 -> browser.DecoderOutput

func (v *cView) Decodes(t browser.MediaTrack) bool {
	ct, free := cTracks([]browser.MediaTrack{t})
	defer free()
	return C.callDecoderSupported(v.cb, &ct[0]) != 0
}

func (v *cView) OpenDecoder(id int, t browser.MediaTrack, out browser.DecoderOutput) {
	decoderOutputs.Store(int32(id), out)
	ct, free := cTracks([]browser.MediaTrack{t})
	defer free()
	C.callDecoderOpen(v.cb, C.int32_t(id), &ct[0])
}

func (v *cView) ReformatDecoder(id int, t browser.MediaTrack) {
	ct, free := cTracks([]browser.MediaTrack{t})
	defer free()
	C.callDecoderReformat(v.cb, C.int32_t(id), &ct[0])
}

func (v *cView) Decode(id int, s browser.MediaSample) {
	cs, free := calloc[C.scout_media_sample](1)
	defer free()
	var pin runtime.Pinner
	defer pin.Unpin()
	if len(s.Data) > 0 {
		pin.Pin(&s.Data[0])
		cs[0].data, cs[0].size = (*C.uint8_t)(unsafe.Pointer(&s.Data[0])), C.int32_t(len(s.Data))
	}
	cs[0].dts, cs[0].pts, cs[0].duration = C.int64_t(s.DTS), C.int64_t(s.PTS), C.uint32_t(s.Duration)
	if s.Sync {
		cs[0].sync = 1
	}
	C.callDecoderDecode(v.cb, C.int32_t(id), &cs[0])
}

func (v *cView) FlushDecoder(id int) { C.callDecoderFlush(v.cb, C.int32_t(id)) }

func (v *cView) CloseDecoder(id int) {
	decoderOutputs.Delete(int32(id))
	C.callDecoderClose(v.cb, C.int32_t(id))
}

func decoderOutput(id C.int32_t) browser.DecoderOutput {
	out, _ := decoderOutputs.Load(int32(id))
	o, _ := out.(browser.DecoderOutput)
	return o
}

//export scout_decoder_picture
func scout_decoder_picture(id C.int32_t, p *C.scout_picture) {
	out := decoderOutput(id)
	if out == nil || p == nil {
		return
	}
	pic := browser.DecodedPicture{
		Timestamp: int64(p.timestamp), Format: goString(p.format), Width: int(p.width), Height: int(p.height),
		DisplayWidth: int(p.display_width), DisplayHeight: int(p.display_height),
		Matrix: goString(p.matrix), Primaries: goString(p.primaries), Transfer: goString(p.transfer), FullRange: p.full_range != 0,
	}
	if p.visible[2] > 0 && p.visible[3] > 0 {
		x, y := int(p.visible[0]), int(p.visible[1])
		pic.Visible = image.Rect(x, y, x+int(p.visible[2]), y+int(p.visible[3]))
	}
	for i := 0; i < int(p.planes) && i < 4; i++ {
		if p.data[i] == nil || p.size[i] <= 0 {
			out.Skipped()
			return
		}
		pic.Planes = append(pic.Planes, C.GoBytes(unsafe.Pointer(p.data[i]), p.size[i]))
		pic.Strides = append(pic.Strides, int(p.stride[i]))
	}
	out.Picture(pic)
}

//export scout_decoder_audio
func scout_decoder_audio(id C.int32_t, timestamp C.int64_t, rate C.double, channels C.int32_t, data *C.float, frames C.int32_t) {
	out := decoderOutput(id)
	if out == nil {
		return
	}
	n := int(channels) * int(frames)
	if data == nil || n <= 0 {
		out.Skipped()
		return
	}
	samples := append([]float32(nil), unsafe.Slice((*float32)(unsafe.Pointer(data)), n)...)
	out.Audio(browser.DecodedAudio{Timestamp: int64(timestamp), SampleRate: float64(rate), Channels: int(channels), Data: samples})
}

//export scout_decoder_skipped
func scout_decoder_skipped(id C.int32_t) {
	if out := decoderOutput(id); out != nil {
		out.Skipped()
	}
}

//export scout_decoder_flushed
func scout_decoder_flushed(id C.int32_t) {
	if out := decoderOutput(id); out != nil {
		out.Flushed()
	}
}

//export scout_decoder_failed
func scout_decoder_failed(id C.int32_t, reason *C.char) {
	if out := decoderOutput(id); out != nil {
		out.Failed(goString(reason))
	}
}
