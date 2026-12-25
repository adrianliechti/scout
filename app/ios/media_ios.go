package main

/*
#include <stdlib.h>
#include "ui/media.h"
*/
import "C"

import (
	"unsafe"

	"github.com/adrianliechti/scout/browser"
)

var _ mediaDisplay = window(0)

func (window) players() (*browser.VideoPlayer, *browser.AudioPlayer) {
	return players(C.hasVP9() != 0, C.hasAV1() != 0)
}

func (w window) OpenPlayer(id int, tracks []browser.MediaTrack) {
	var video, audio bool
	for _, t := range tracks {
		video = video || t.Kind == "video"
		audio = audio || t.Kind == "audio"
	}
	C.openPlayer(C.int64_t(id), flag(video), flag(audio))
	for i, t := range tracks {
		w.Reformat(id, i, t)
	}
}

func (window) Reformat(id, index int, t browser.MediaTrack) {
	width, height := t.CodedWidth, t.CodedHeight
	if width <= 0 || height <= 0 {
		width, height = t.Width, t.Height
	}
	codec := C.CString(t.Codec)
	defer C.free(unsafe.Pointer(codec))
	track := C.ScoutTrack{scale: C.uint32_t(t.Timescale), width: C.int(width), height: C.int(height),
		sampleRate: C.double(t.SampleRate), channels: C.int(t.Channels)}
	C.setTrack(C.int64_t(id), C.int(index), track, codec, (*C.uint8_t)(unsafe.SliceData(t.Config)), C.size_t(len(t.Config)))
}

func (window) Enqueue(id, index int, samples []browser.MediaSample) {
	for _, s := range samples {
		if len(s.Data) == 0 {
			continue
		}
		sample := C.ScoutSample{pts: C.int64_t(s.PTS), dts: C.int64_t(s.DTS),
			duration: C.uint32_t(s.Duration), sync: flag(s.Sync), preroll: flag(s.Preroll)}
		C.playSample(C.int64_t(id), C.int(index), sample, (*C.uint8_t)(&s.Data[0]), C.size_t(len(s.Data)))
	}
}

func (window) Flush(id int) { C.flushPlayer(C.int64_t(id)) }

func (window) SetPlayback(id int, p browser.MediaPlayback) {
	C.controlPlayer(C.int64_t(id), C.double(p.Time), C.double(p.Rate), C.double(p.Volume), flag(p.Muted))
}

func (window) ClosePlayer(id int) { C.closePlayer(C.int64_t(id)) }
