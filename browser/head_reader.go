package browser

import (
	"bytes"
	"io"

	"github.com/adrianliechti/scout/html"
	"github.com/adrianliechti/scout/internal/htmlparse"
)

// headReader discovers the first stylesheets, scripts and explicit
// preloads while the network is still delivering a document. It runs on
// the loader goroutine. The incremental tree builder handles split tags,
// comments, raw text and templates exactly as it does for the document.
// Never run scripts or share a live node with the event loop.
type headReader struct {
	io.ReadCloser
	length      int64
	contentType string
	send        func([]*html.Node)

	ps             *htmlparse.Parser
	found          []*html.Node
	first          []byte
	read, hints    int
	skipped        int
	pumps, pending int
	stopped        bool
}

// Large inline data scripts can precede all of a page's stylesheets.
// Give discarded script text a separate budget from markup.
const (
	headScanBytes   = 64 << 10
	headScriptBytes = 1 << 20
)

func (s *headReader) remaining() int {
	return headScanBytes + min(s.skipped, headScriptBytes) - s.read
}

func (s *headReader) Read(buf []byte) (int, error) {
	n, err := s.ReadCloser.Read(buf)
	// For a complete response there is no network wait to overlap.
	if err == nil && n > 0 && !s.stopped && (s.length < 0 || int64(s.read+n) < s.length) {
		for chunk := buf[:n]; !s.stopped && len(chunk) > 0 && s.remaining() > 0; {
			size := min(len(chunk), s.remaining(), 16<<10)
			s.scan(chunk[:size])
			chunk = chunk[size:]
		}
		if s.remaining() <= 0 || s.stopped {
			s.stopped = true
			s.ps, s.send = nil, nil
		}
	}
	return n, err
}

func (s *headReader) scan(chunk []byte) {
	s.read += len(chunk)
	if s.ps == nil {
		// Only resolve speculative URLs once the encoding is certain.
		if s.first != nil || len(chunk) < 3 {
			s.first = append(s.first, chunk...)
			chunk = s.first
		}
		if len(chunk) < 3 {
			return
		}
		enc, bom := encBOM(chunk)
		if enc == "" {
			enc = encGetEncoding(encContentTypeCharset(s.contentType))
		}
		if enc == "" {
			enc = encPrescan(chunk)
			if enc == "" && len(chunk) < 1024 {
				if s.first == nil {
					s.first = append([]byte(nil), chunk...)
				}
				return
			}
		}
		s.first = nil
		if enc != encUTF8 {
			s.stopped = true
			return
		}
		chunk = chunk[bom:]
		s.ps = htmlparse.NewParser(&htmlparse.Hooks{
			Insert:         s.insert,
			SkipScriptText: func(n int) { s.skipped += n },
		}, true)
	}
	s.ps.WriteBytes(chunk)
	s.pending += len(chunk)
	// The tokenizer may retry an unfinished token. Coalesce tiny reads
	// after the first packets so long tokens cannot cause quadratic work.
	if s.pumps >= 8 && s.pending < 2048 && s.remaining() > 0 {
		// A small packet may finish a tag just before a long pause.
		// Allow early retries on '>' within a budget proportional to input.
		if s.pumps >= 16+s.read/1024 || bytes.IndexByte(chunk, '>') < 0 {
			return
		}
	}
	s.pumps++
	s.pending = 0
	for !s.stopped {
		script, paused := s.ps.PumpLimit(512)
		if paused || s.ps.Done() {
			s.stopped = true
		}
		if script == nil {
			break // need more input or reached the scan limit
		}
	}
	if len(s.found) != 0 {
		s.send(s.found)
		s.found = nil
	}
}

func (s *headReader) insert(_, n, _ *html.Node) {
	if n.Type != html.ElementNode || n.Namespace != "" {
		return
	}
	switch n.Data {
	case "body", "frameset":
		s.stopped = true
	case "meta":
		s.stopped = specPolicyBoundary(n)
	case "script", "link", "base":
		if isHTMLTag(n.Parent, "head") {
			switch n.Data {
			case "link":
				rel := linkRel(n)
				if !rel.stylesheet && !rel.modulepreload && !rel.preload {
					return
				}
			case "script":
				if !hasAttr(n, "src") {
					return
				}
			}
			s.found = append(s.found, copyNode(n, false))
			s.hints++
			s.stopped = s.hints >= 64
		}
	}
	if s.stopped {
		s.ps.Pause()
	}
}
