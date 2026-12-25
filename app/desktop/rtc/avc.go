package rtc

import (
	"bytes"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/codec"
)

type avcFrames struct {
	sps, pps []byte
}

// frame converts a complete Annex B access unit to the decoder's format.
func (v *avcFrames) frame(data []byte, info *browser.MediaTrack) ([]byte, bool) {
	units := codec.SplitAnnexB(data)
	var sync bool
	for _, unit := range units {
		if len(unit) == 0 {
			continue
		}
		switch unit[0] & 31 {
		case 5:
			sync = true
		case 7:
			v.sps = bytes.Clone(unit)
		case 8:
			v.pps = bytes.Clone(unit)
		}
	}
	if sync && len(v.sps) > 0 && len(v.pps) > 0 {
		info.Config = codec.AVCConfig([][]byte{v.sps}, [][]byte{v.pps})
		info.Width, info.Height, _ = codec.AVCInfo(v.sps)
	}
	return codec.LengthPrefixed(units), sync
}
