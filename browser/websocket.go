package browser

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/adrianliechti/scout/js"
)

// WebSocket client (RFC 6455) behind net.js. The opening handshake goes
// through the browser's HTTP client (cookies, proxies, the test transport);
// a 101 response's body is the raw connection.

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const (
	wsOpCont   = 0x0
	wsOpText   = 0x1
	wsOpBinary = 0x2
	wsOpClose  = 0x8
	wsOpPing   = 0x9
	wsOpPong   = 0xA

	wsMaxMessage = 64 << 20
)

type wsSocket struct {
	cancel    context.CancelFunc
	out       chan wsOut // encoded frames for the writer goroutine
	mu        sync.Mutex
	rwc       io.ReadWriteCloser
	closeSent bool
	dead      bool // the page side is done with it: no more callbacks
	stop      chan struct{}
	stopOnce  sync.Once
}

type wsOut struct {
	frame []byte
	n     int // payload bytes counted in bufferedAmount
}

func (s *wsSocket) shutdown() {
	s.stopOnce.Do(func() {
		close(s.stop)
		s.cancel()
		s.mu.Lock()
		if s.rwc != nil {
			s.rwc.Close()
		}
		s.mu.Unlock()
	})
}

// wsFrame encodes one masked client frame.
func wsFrame(op byte, payload []byte) []byte {
	b := make([]byte, 0, len(payload)+14)
	b = append(b, 0x80|op)
	n := len(payload)
	switch {
	case n < 126:
		b = append(b, 0x80|byte(n))
	case n <= 0xffff:
		b = append(b, 0x80|126, byte(n>>8), byte(n))
	default:
		b = append(b, 0x80|127)
		b = binary.BigEndian.AppendUint64(b, uint64(n))
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	b = append(b, mask[:]...)
	for i, c := range payload {
		b = append(b, c^mask[i&3])
	}
	return b
}

// wsReadFrame reads one server frame.
func wsReadFrame(br *bufio.Reader) (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(br, h[:]); err != nil {
		return
	}
	fin = h[0]&0x80 != 0
	if h[0]&0x70 != 0 {
		return false, 0, nil, errors.New("websocket: reserved bits set")
	}
	op = h[0] & 0x0f
	if h[1]&0x80 != 0 {
		return false, 0, nil, errors.New("websocket: masked server frame")
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var e [2]byte
		if _, err = io.ReadFull(br, e[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(e[:]))
	case 127:
		var e [8]byte
		if _, err = io.ReadFull(br, e[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(e[:])
	}
	if op >= 0x8 && (n > 125 || !fin) {
		return false, 0, nil, errors.New("websocket: bad control frame")
	}
	if n > wsMaxMessage {
		return false, 0, nil, errors.New("websocket: frame too large")
	}
	payload = make([]byte, n)
	_, err = io.ReadFull(br, payload)
	return
}

func wsAcceptKey(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

// installWebSocket defines N.wsConnect(url, protocols, cb), N.wsSend(id,
// isText, data), N.wsClose(id, code, reason) and N.wsAbort(id). cb receives
// ("open", protocol, extensions), ("text", s), ("binary", ArrayBuffer),
// ("sent", n), ("close", code, reason, wasClean) or ("fail") — the
// connection failed or dropped without a closing handshake.
func (c *Context) installWebSocket(n *js.Object) {
	vm := c.realm()
	sockets := map[int]*wsSocket{}
	seq := 0
	c.onDispose = append(c.onDispose, func() {
		for id, s := range sockets {
			delete(sockets, id)
			s.dead = true
			s.shutdown()
		}
	})
	_ = n.Set("wsConnect", newFn(vm, "wsConnect", func(fc *js.Call) (js.Value, error) {
		u, err := url.Parse(fc.String(0))
		if err != nil {
			return js.Undefined, js.TypeError("Failed to construct 'WebSocket': invalid URL")
		}
		var protocols []string
		if arr, ok := asObj(fc.Arg(1)); ok {
			_ = exportTo(arr.Value(), &protocols)
		}
		cb, ok := assertFunction(fc.Arg(2))
		if !ok {
			return js.Undefined, js.TypeError("wsConnect: callback required")
		}
		u, refused := c.page.admit(&resourceRequest{url: u, typ: "WebSocket", initiator: c.siteURL(), client: c}, u, false) // security_policy.go
		if errors.Is(refused, errMixedContent) {
			return js.Undefined, js.DOMException("SecurityError", "Failed to construct 'WebSocket': An insecure WebSocket connection may not be initiated from a page loaded over HTTPS.")
		}
		seq++
		id := seq
		ctx, cancel := context.WithCancel(context.Background())
		s := &wsSocket{cancel: cancel, out: make(chan wsOut, 64), stop: make(chan struct{})}
		sockets[id] = s
		// deliver runs on the page loop; callbacks stop once the page side
		// dropped the socket.
		deliver := func(args ...any) {
			c.post(func() {
				if s.dead || c.disposed {
					return
				}
				vals := make([]js.Value, len(args))
				for i, a := range args {
					if b, ok := a.([]byte); ok {
						vals[i] = vm.NewArrayBuffer(b).Value()
					} else {
						vals[i] = toValue(vm, a)
					}
				}
				if t, _ := args[0].(string); t == "close" || t == "fail" {
					s.dead = true
					delete(sockets, id)
				}
				if _, err := cb(js.Undefined, vals...); err != nil {
					c.reportException(err)
				}
			})
		}
		if refused != nil {
			deliver("fail")
			s.shutdown()
		} else {
			site := context.WithValue(ctx, cookieRequestKey{}, &cookieRequest{site: &c.cookies})
			go c.page.wsRun(site, s, u, protocols, c.origin(), deliver)
		}
		return js.Int(int64(id)), nil
	}))
	_ = n.Set("wsSend", newFn(vm, "wsSend", func(fc *js.Call) (js.Value, error) {
		s := sockets[int(toInt(fc.Arg(0)))]
		if s == nil {
			return js.Undefined, nil
		}
		op := byte(wsOpBinary)
		var data []byte
		if fc.Bool(1) {
			op = wsOpText
			data = []byte(fc.String(2))
		} else {
			data = bytesOf(fc.Arg(2))
		}
		s.enqueue(wsFrame(op, data), len(data))
		return js.Undefined, nil
	}))
	_ = n.Set("wsClose", newFn(vm, "wsClose", func(fc *js.Call) (js.Value, error) {
		s := sockets[int(toInt(fc.Arg(0)))]
		if s == nil {
			return js.Undefined, nil
		}
		var payload []byte
		if code := fc.Arg(1); !isNullish(code) {
			payload = binary.BigEndian.AppendUint16(nil, uint16(toInt(code)))
			payload = append(payload, fc.String(2)...)
		}
		s.mu.Lock()
		already := s.closeSent
		s.closeSent = true
		s.mu.Unlock()
		if !already {
			s.enqueue(wsFrame(wsOpClose, payload), 0)
		}
		return js.Undefined, nil
	}))
	_ = n.Set("wsAbort", newFn(vm, "wsAbort", func(fc *js.Call) (js.Value, error) {
		id := int(toInt(fc.Arg(0)))
		if s := sockets[id]; s != nil {
			delete(sockets, id)
			s.dead = true
			s.shutdown()
		}
		return js.Undefined, nil
	}))
}

func (s *wsSocket) enqueue(frame []byte, n int) {
	select {
	case s.out <- wsOut{frame, n}:
	case <-s.stop:
	}
}

// wsRun performs the handshake, then pumps frames until the connection ends.
func (p *Page) wsRun(ctx context.Context, s *wsSocket, u *url.URL, protocols []string, origin string, deliver func(args ...any)) {
	conn, br, protocol, err := p.wsHandshake(ctx, u, protocols, origin)
	if err != nil {
		p.b.log.Debug("scout: websocket handshake failed", "url", u.String(), "err", err)
		deliver("fail")
		s.shutdown()
		return
	}
	s.mu.Lock()
	s.rwc = conn
	s.mu.Unlock()
	select {
	case <-s.stop:
		conn.Close()
		return
	default:
	}
	deliver("open", protocol, "")
	// writer
	go func() {
		for {
			select {
			case o := <-s.out:
				if _, err := conn.Write(o.frame); err != nil {
					return
				}
				if o.frame[0]&0x0f == wsOpClose {
					// the closing handshake: wait for the server to close
					go func() {
						select {
						case <-time.After(2 * time.Second):
							conn.Close()
						case <-s.stop:
						}
					}()
					return
				}
				if o.n > 0 {
					deliver("sent", o.n)
				}
			case <-s.stop:
				return
			}
		}
	}()
	var msg []byte
	msgOp := byte(0)
	closeCode, closeReason, gotClose := 1005, "", false
loop:
	for {
		fin, op, payload, err := wsReadFrame(br)
		if err != nil {
			break
		}
		switch op {
		case wsOpPing:
			s.enqueue(wsFrame(wsOpPong, payload), 0)
		case wsOpPong:
		case wsOpClose:
			gotClose = true
			if len(payload) >= 2 {
				closeCode = int(binary.BigEndian.Uint16(payload))
				closeReason = string(payload[2:])
			}
			s.mu.Lock()
			sent := s.closeSent
			s.closeSent = true
			s.mu.Unlock()
			if !sent {
				var echo []byte
				if len(payload) >= 2 {
					echo = payload[:2]
				}
				s.enqueue(wsFrame(wsOpClose, echo), 0)
			}
			break loop
		case wsOpText, wsOpBinary, wsOpCont:
			if (op == wsOpCont) != (msgOp != 0) {
				break loop // a continuation without a message, or an interleaved one
			}
			if op != wsOpCont {
				msgOp = op
			}
			msg = append(msg, payload...)
			if len(msg) > wsMaxMessage {
				break loop
			}
			if !fin {
				continue
			}
			if msgOp == wsOpText {
				if !utf8.Valid(msg) {
					break loop
				}
				deliver("text", string(msg))
			} else {
				deliver("binary", msg)
			}
			msgOp, msg = 0, nil
		default:
			break loop
		}
	}
	if gotClose {
		// wait (briefly) for the server to drop the TCP connection
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(io.Discard, br)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		case <-s.stop:
		}
		deliver("close", closeCode, closeReason, true)
	} else {
		deliver("fail")
	}
	s.shutdown()
}

func (p *Page) wsHandshake(ctx context.Context, u *url.URL, protocols []string, origin string) (io.ReadWriteCloser, *bufio.Reader, string, error) {
	if badPort(u) {
		return nil, nil, "", errors.New("port blocked")
	}
	hu := *u
	switch u.Scheme {
	case "ws":
		hu.Scheme = "http"
	case "wss":
		hu.Scheme = "https"
	default:
		return nil, nil, "", errors.New("bad scheme")
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	key := base64.StdEncoding.EncodeToString(nonce[:])
	hctx, hcancel := context.WithCancel(ctx)
	timer := time.AfterFunc(p.b.opts.NavigationTimeout, hcancel)
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, hu.String(), nil)
	if err != nil {
		timer.Stop()
		hcancel()
		return nil, nil, "", err
	}
	h := http.Header{}
	_, _, extra := p.config()
	for k, vs := range extra {
		h[k] = vs
	}
	p.identify(&hu, h)
	for _, k := range []string{"Sec-Ch-Ua", "Sec-Ch-Ua-Mobile", "Sec-Ch-Ua-Platform"} {
		h.Del(k) // (as Chrome's handshakes)
	}
	h.Set("Upgrade", "websocket")
	h.Set("Connection", "Upgrade")
	h.Set("Sec-WebSocket-Key", key)
	h.Set("Sec-WebSocket-Version", "13")
	h.Set("Origin", origin)
	h.Set("Pragma", "no-cache")
	h.Set("Cache-Control", "no-cache")
	if len(protocols) > 0 {
		h.Set("Sec-WebSocket-Protocol", strings.Join(protocols, ", "))
	}
	req.Header = h
	client := *p.b.client
	client.Timeout = 0
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if !timer.Stop() {
		hcancel()
		if err == nil {
			resp.Body.Close()
		}
		return nil, nil, "", errors.New("handshake timeout")
	}
	if err != nil {
		hcancel()
		return nil, nil, "", err
	}
	fail := func(msg string) (io.ReadWriteCloser, *bufio.Reader, string, error) {
		resp.Body.Close()
		hcancel()
		return nil, nil, "", errors.New("websocket: " + msg)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fail("unexpected status " + resp.Status)
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") || !headerHasToken(resp.Header, "Connection", "upgrade") {
		return fail("missing upgrade headers")
	}
	if resp.Header.Get("Sec-WebSocket-Accept") != wsAcceptKey(key) {
		return fail("bad Sec-WebSocket-Accept")
	}
	if resp.Header.Get("Sec-WebSocket-Extensions") != "" {
		return fail("unexpected extensions")
	}
	selected := ""
	vals, has := resp.Header["Sec-Websocket-Protocol"]
	switch {
	case len(protocols) == 0:
		if has {
			return fail("unrequested subprotocol")
		}
	case len(vals) != 1 || strings.Contains(vals[0], ","):
		return fail("bad subprotocol response")
	default:
		selected = strings.TrimSpace(vals[0])
		found := false
		for _, p := range protocols {
			if p == selected {
				found = true
			}
		}
		if !found {
			return fail("unrequested subprotocol")
		}
	}
	rwc, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		return fail("no upgraded connection")
	}
	return rwc, bufio.NewReader(rwc), selected, nil
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}
