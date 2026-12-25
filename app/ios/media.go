package main

import (
	"slices"

	"github.com/adrianliechti/scout/browser"
)

// Advertise containers Scout can parse and codecs AVFoundation can play.
// The same list drives HTMLMediaElement and Media Source Extensions.
func players(vp9, av1 bool) (*browser.VideoPlayer, *browser.AudioPlayer) {
	audio := []string{"mp4a.40.2", "mp4a.40.5", "mp4a.40.29", "mp3", "opus"}
	mp4 := []string{"avc1", "avc3", "hvc1", "hev1"}
	var webm []string
	if vp9 {
		mp4 = append(mp4, "vp09")
		webm = append(webm, "vp9", "vp09")
	}
	if av1 {
		mp4 = append(mp4, "av01")
		webm = append(webm, "av1", "av01")
	}
	video := &browser.VideoPlayer{Types: []browser.MediaType{
		{MIME: "video/mp4", Codecs: slices.Concat(mp4, audio)},
		{MIME: "video/quicktime", Codecs: slices.Concat(mp4, audio)},
	}}
	if len(webm) != 0 {
		video.Types = append(video.Types, browser.MediaType{MIME: "video/webm", Codecs: append(webm, "opus")})
	}
	return video, &browser.AudioPlayer{Types: []browser.MediaType{
		{MIME: "audio/mp4", Codecs: audio}, {MIME: "audio/x-m4a"},
		{MIME: "audio/mpeg"}, {MIME: "audio/mp3"}, {MIME: "audio/webm", Codecs: []string{"opus"}},
	}}
}
