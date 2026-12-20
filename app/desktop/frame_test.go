package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/adrianliechti/scout/internal/engine"
)

// decodeFrame reads a packet of engine.EncodeFrame, as page.js does.
func decodeFrame(t *testing.T, packet []byte) (engine.FrameHeader, []byte) {
	t.Helper()
	line, pixels, ok := bytes.Cut(packet, []byte{'\n'})
	var f engine.FrameHeader
	if !ok || json.Unmarshal(line, &f) != nil {
		t.Fatal("invalid compositor header")
	}
	return f, pixels
}
