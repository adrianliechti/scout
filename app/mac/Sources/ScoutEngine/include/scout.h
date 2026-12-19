// The scout engine's C interface, for the Scout app: implemented in Go
// (engine/, built as a C archive), called from Swift.
//
// A tab is one page. Its input functions never block: they queue the work
// for the tab's goroutines. The tab calls back from its goroutines with
// what changed: frames of the compositor (browser.Compositor), the
// location, the cursor, and the samples of the media it plays. Strings
// are UTF-8, valid during the call.

#ifndef SCOUT_H
#define SCOUT_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef uintptr_t scout_tab;

enum {
    SCOUT_LAYER_DOCUMENT = 0, // scrolls with the document, in tiles
    SCOUT_LAYER_FIXED = 1,    // stays in the viewport
    SCOUT_LAYER_STICKY = 2,   // scrolls, moved by its sticky offset
    SCOUT_LAYER_VIDEO = 3,    // a video's frames: its media player's
};

// A video's object-fit.
enum {
    SCOUT_FIT_CONTAIN = 0,
    SCOUT_FIT_COVER = 1,
    SCOUT_FIT_FILL = 2,
    SCOUT_FIT_NONE = 3,
    SCOUT_FIT_SCALE_DOWN = 4,
};

// A layer of the page, in paint order. Rectangles are x, y, width,
// height in CSS px.
typedef struct {
    int32_t id;
    int32_t kind;
    int32_t opaque;
    // a sticky layer's constraint (layout.StickyConstraint): its box
    // where it would be without the offset, the rectangle it stays in,
    // its insets (top, right, bottom, left; NaN: auto) and the viewport's
    // size; also a video layer's, when video_stuck
    double rect[4];
    double container[4];
    double inset[4];
    double view_width, view_height;
    // a video layer (browser.VideoPlacement): the player whose frames it
    // shows, the video's content box (of the document, or of the viewport
    // when video_fixed; moved by the sticky offset when video_stuck), its
    // object-fit, the clip it shows in (width 0: none), and whether it
    // shows its frames (else the poster painted below it shows)
    int32_t player;
    double video_rect[4];
    double video_clip[4];
    int32_t video_fixed, video_stuck, video_fit, video_show;
} scout_layer;

typedef struct {
    int32_t layer, x, y;
} scout_tile_ref;

// The new pixels of (part of) a tile: premultiplied RGBA, 8 bits a
// channel, in rows of stride bytes. The tile's top left pixel is
// (x * tile_size, y * tile_size) of the document at the frame's scale.
typedef struct {
    int32_t layer, x, y;
    int32_t width, height;                     // the tile's size in pixels
    int32_t area_x, area_y, area_w, area_h;    // the area painted, in the tile
    int32_t stride;
    const uint8_t *pixels;
} scout_tile;

// The new content of a fixed or sticky layer: an image whose top left
// corner is at (x, y) CSS px of the viewport (fixed) or of the document
// without the sticky offset (sticky). width 0: the layer shows nothing.
typedef struct {
    int32_t layer;
    double x, y;
    int32_t width, height, stride;
    const uint8_t *pixels;
} scout_content;

// An element that scrolls its content: wheel events over it go to the
// page, which scrolls it.
typedef struct {
    double rect[4]; // of the document, or of the viewport when fixed
    int32_t fixed, scrolls_x, scrolls_y;
    double scroll_x, scroll_y, max_x, max_y;
} scout_scroller;

// What changed since the frame before, applied in the order of the
// fields. Lengths are in CSS px.
typedef struct {
    int32_t reset; // drop all layers: another document, scale or tile size
    uint64_t generation;
    double scale;  // device px per CSS px of the tiles and contents
    int32_t tile_size;
    double width, height;                   // the document's scrollable size
    double viewport_width, viewport_height;
    double scroll_x, scroll_y;              // the page's scroll position
    // the page moved its scroll position by itself, after the last
    // scout_tab_scroll_to it applied (user_scroll_seq): the window moves
    // there, animated when smooth
    int32_t page_scrolled, smooth;
    uint64_t user_scroll_seq;
    int32_t user_scroll_x, user_scroll_y;   // the user may scroll on that axis
    // a wheel listener canceled a wheel event the window scrolled for:
    // the window sends the page's wheel events to it to scroll
    int32_t wheel_canceled;
    uint32_t background;                    // the canvas color, 0xRRGGBBAA

    int32_t layers_changed, nlayers;
    const scout_layer *layers;
    int32_t ndrops;
    const scout_tile_ref *drops;
    int32_t ntiles;
    const scout_tile *tiles;
    int32_t ncontents;
    const scout_content *contents;
    int32_t scrollers_changed, nscrollers;
    const scout_scroller *scrollers;
} scout_frame;

// An element's boxes, which the web inspector highlights over the page:
// rectangles x, y, width, height in CSS px of the document (where they
// are at the page's scroll position).
typedef struct {
    double content[4], padding[4], border[4], margin[4];
    const char *label; // what the element is and its size: "div#main.wide  640 × 480"
} scout_highlight;

// Media (browser.MediaHost): the tab plays the media of its page's audio
// and video elements in players the window opens. It gives a player the
// coded samples of its tracks, ahead of its clock, which it sets; the
// window decodes and presents them, a video's frames in its video layers.

enum {
    SCOUT_TRACK_VIDEO = 0,
    SCOUT_TRACK_AUDIO = 1,
};

// A track of a player's resource (MP4).
typedef struct {
    int32_t kind;
    const char *format;     // the sample entry: avc1, hvc1, av01, mp4a...
    const char *codec;      // RFC 6381: "avc1.64001f", "mp4a.40.2"
    // the decoder configuration: avcC's, hvcC's or av1C's payload; for
    // esds (AAC, MP3) the ES_Descriptor, an AudioToolbox magic cookie
    const char *config_box;
    const uint8_t *config;
    int32_t config_size;
    int32_t object_type;    // esds's objectTypeIndication: 0x40 AAC, 0x6B MP3
    uint32_t timescale;     // of the samples' times
    int32_t width, height;  // a video's display size
    int32_t coded_width, coded_height;
    double sample_rate;     // an audio track's
    int32_t channels;
} scout_media_track;

// A coded sample (a picture, audio frames), with its times in its track's
// timescale. sync: decoding can start at it. preroll: it is decoded but
// neither shown nor heard (it precedes the position played from).
typedef struct {
    const uint8_t *data;
    int32_t size;
    int64_t dts, pts;
    uint32_t duration;
    int32_t sync, preroll;
} scout_media_sample;

// WebCodecs (browser.CodecHost): the page's VideoDecoders and
// AudioDecoders hand the window their samples, as tracks and samples of
// the media above (times in microseconds: the timescale is 1000000), and
// it reports each sample once, from any thread, with scout_decoder_picture,
// scout_decoder_audio or scout_decoder_skipped (pictures in any order:
// the engine puts them in presentation order).

// A decoded picture. Its planes are copied during the call.
typedef struct {
    int64_t timestamp;          // its sample's pts
    const char *format;         // a VideoPixelFormat: "NV12", "I420", "BGRA"...
    int32_t width, height;      // its coded size
    int32_t visible[4];         // the part shown: x, y, width, height (width 0: all)
    int32_t display_width, display_height; // the size to show that at (0: as is)
    int32_t planes;
    const uint8_t *data[4];
    int32_t stride[4];          // a row's bytes
    int32_t size[4];            // the plane's bytes
    // its color space, as VideoColorSpace names it ("bt709",
    // "smpte170m"...; "" unknown)
    const char *matrix, *primaries, *transfer;
    int32_t full_range;
} scout_picture;

// The tab calls these from its goroutines; context is the callbacks'.
typedef struct {
    void *context;
    // a frame: the frame and its pixels are valid during the call
    void (*frame)(void *context, const scout_frame *frame);
    // The tab icon is 32x32 premultiplied RGBA, valid during the call, or NULL.
    void (*location)(void *context, const char *url, const char *title,
                     int32_t can_go_back, int32_t can_go_forward, int32_t loading, const uint8_t *icon);
    // a CSS cursor name ("default", "pointer", "text"...) and the link
    // under the mouse ("" none)
    void (*hover)(void *context, const char *cursor, const char *link);
    // a page opened a window (window.open, target=_blank)
    void (*open)(void *context, const char *url);
    // text to put on the pasteboard (scout_tab_copy)
    void (*clipboard)(void *context, const char *text);
    // messages of the web inspector for its frontend: a JSON array, for
    // the frontend's DevTools.receive
    void (*devtools)(void *context, const char *messages);
    // highlight an element's boxes over the page (NULL: none)
    void (*highlight)(void *context, const scout_highlight *highlight);
    // the element picker turned on or off: while it is on, a click on the
    // page picks the element under the mouse (Escape turns it off)
    void (*inspect_mode)(void *context, int32_t on);

    // Media, for each player in order: media_open first, media_close
    // last. The tracks and samples are valid during the call.
    // media_open opens a player of tracks;
    void (*media_open)(void *context, int32_t player, const scout_media_track *tracks, int32_t ntracks);
    // media_enqueue gives it samples of a track (an index of its tracks),
    // in decode order;
    void (*media_enqueue)(void *context, int32_t player, int32_t track, const scout_media_sample *samples, int32_t nsamples);
    // media_flush drops the samples it was given (a seek: those of the
    // new position follow);
    void (*media_flush)(void *context, int32_t player);
    // media_reformat changes the format of a track's samples, from the
    // next ones given (a media source's new initialization segment);
    void (*media_reformat)(void *context, int32_t player, int32_t track, const scout_media_track *t);
    // media_playback sets its clock (the position in seconds, and the
    // rate: 0 stopped) and its volume (0 to 1);
    void (*media_playback)(void *context, int32_t player, double time, double rate, double volume, int32_t muted);
    // media_close closes it.
    void (*media_close)(void *context, int32_t player);

    // WebCodecs, for each decoder in order: decoder_open first,
    // decoder_close last. The tracks and samples are valid during the call.
    // decoder_supported says whether the window decodes a track's samples
    // (1) or not (0); its config may be missing (an H.264 stream whose
    // parameter sets come with its key frames: decoder_open has them);
    int32_t (*decoder_supported)(void *context, const scout_media_track *t);
    // decoder_open opens a decoder of a track's samples;
    void (*decoder_open)(void *context, int32_t decoder, const scout_media_track *t);
    // decoder_reformat changes their format, from the next sample;
    void (*decoder_reformat)(void *context, int32_t decoder, const scout_media_track *t);
    // decoder_decode gives it a sample, in decoding order;
    void (*decoder_decode)(void *context, int32_t decoder, const scout_media_sample *sample);
    // decoder_flush asks it to report the samples given, then call
    // scout_decoder_flushed;
    void (*decoder_flush)(void *context, int32_t decoder);
    // decoder_close closes it: it reports nothing more.
    void (*decoder_close)(void *context, int32_t decoder);
} scout_callbacks;

// (The Go side includes this file for its types, and exports the
// functions itself.)
#ifndef SCOUT_TYPES_ONLY

// scout_set_players says what the window plays (browser.Options.Video and
// Audio), before the first tab opens: media types and the codecs of each,
// "video/mp4:avc1,hvc1,mp4a.40.2;video/webm:vp09,opus" for video and
// "audio/mp4:mp4a.40.2;audio/x-m4a" for audio (NULL or "": none). Pages
// play those, and canPlayType and MediaSource.isTypeSupported say so.
void scout_set_players(const char *video, const char *audio);

// A decoder's reports (WebCodecs), from any thread: a sample decoded to a
// picture, to audio (frames of float samples, planar: each channel's
// after the one before), or to nothing; the samples given before
// decoder_flush reported; a decoding error (the decoder is done).
void scout_decoder_picture(int32_t decoder, const scout_picture *picture);
void scout_decoder_audio(int32_t decoder, int64_t timestamp, double sample_rate, int32_t channels, const float *data, int32_t frames);
void scout_decoder_skipped(int32_t decoder);
void scout_decoder_flushed(int32_t decoder);
void scout_decoder_failed(int32_t decoder, const char *reason);

// scout_tab_new opens a tab of width × height CSS px at scale device px
// per CSS px, showing input (a URL, a host name or words to search for;
// "" the start page).
scout_tab scout_tab_new(scout_callbacks callbacks, double width, double height, double scale, int32_t dark, const char *input);
void scout_tab_close(scout_tab tab);

void scout_tab_navigate(scout_tab tab, const char *input);
void scout_tab_back(scout_tab tab);
void scout_tab_forward(scout_tab tab);
void scout_tab_reload(scout_tab tab);
void scout_tab_stop(scout_tab tab);
void scout_tab_set_dark(scout_tab tab, int32_t dark);

// scout_tab_resize sets the viewport's size in CSS px and the device px
// per CSS px (the display's scale times the zoom).
void scout_tab_resize(scout_tab tab, double width, double height, double scale);

// scout_tab_scroll_to tells the page where the window scrolled it. seq
// grows with every call: frames carry the last the page applied.
void scout_tab_scroll_to(scout_tab tab, double x, double y, uint64_t seq);

// Mouse input at (x, y) CSS px of the viewport. buttons: left 1, right 2,
// middle 4; button: 0 left, 1 middle, 2 right; modifiers: Alt 1, Ctrl 2,
// Meta 4, Shift 8.
void scout_tab_mouse_move(scout_tab tab, double x, double y, int32_t buttons);
void scout_tab_mouse_button(scout_tab tab, int32_t down, double x, double y, int32_t button, int32_t clicks, int32_t modifiers);
// scout_tab_wheel fires a wheel event of (dx, dy) CSS px; with scroll,
// the page scrolls for it, else the window did.
void scout_tab_wheel(scout_tab tab, double x, double y, double dx, double dy, int32_t scroll);

// scout_tab_key presses (down) or releases a key: a macOS virtual key
// code, the characters it types and the event's modifier flags.
void scout_tab_key(scout_tab tab, int32_t down, int32_t key_code, const char *chars, uint64_t flags);
// scout_tab_insert_text types text into the focused field, as a paste.
void scout_tab_insert_text(scout_tab tab, const char *text);
// scout_tab_copy sends the selected text to the clipboard callback;
// scout_tab_select_all selects the focused field's text or the page's.
void scout_tab_copy(scout_tab tab);
void scout_tab_select_all(scout_tab tab);

// The web inspector (scout's devtools package). A tab records its page's
// console and network from the start. Its frontend is an HTML document,
// scout_devtools_frontend's (static), in a web view: it posts its messages
// (JSON strings) to the script message handler "devtools", which gives
// them to scout_tab_devtools_send; the devtools callback's messages go to
// its DevTools.receive. scout_tab_devtools_connect connects a frontend (a
// tab serves one at a time), and scout_tab_devtools_disconnect lets it go.
const char *scout_devtools_frontend(void);
void scout_tab_devtools_connect(scout_tab tab);
void scout_tab_devtools_send(scout_tab tab, const char *message);
void scout_tab_devtools_disconnect(scout_tab tab);

#endif // SCOUT_TYPES_ONLY

#ifdef __cplusplus
}
#endif

#endif
