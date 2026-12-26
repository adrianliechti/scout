package browser

import (
	"context"
	"sync"
)

// MediaSettings lets an embedder turn native WebRTC networking and device
// access on and off independently. The zero value disables both.
type MediaSettings struct {
	mu               sync.Mutex
	network, capture mediaPermission
}

// Each enabled period has its own lifetime. A document that lost access
// never regains an old grant when the setting is turned back on.
type mediaPermission struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func (p *mediaPermission) set(enabled bool) {
	if enabled && p.ctx == nil {
		p.ctx, p.cancel = context.WithCancel(context.Background())
	} else if !enabled && p.ctx != nil {
		p.cancel()
		*p = mediaPermission{}
	}
}

// Set enables features for new documents. Disabling also revokes access
// in open documents, including active connections and capture streams.
func (s *MediaSettings) Set(webRTC, capture bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.network.set(webRTC)
	s.capture.set(capture)
}

func (o *Options) mediaAccess() (network, capture context.Context) {
	if s := o.MediaSettings; s != nil {
		s.mu.Lock()
		network, capture = s.network.ctx, s.capture.ctx
		s.mu.Unlock()
	} else {
		network, capture = context.Background(), context.Background()
	}
	if !o.WebRTC {
		network = nil
	}
	if o.MediaCapture == nil {
		capture = nil
	}
	return
}
