package proxy

import (
	"bufio"
	"crypto/tls"
	"net"
	"sync"
	"time"
)

// sniffConn is a browser's connection that speaks TLS if the browser
// starts to: to the proxy itself, for which a browser may use TLS too, and
// to a site through a CONNECT tunnel.
type sniffConn struct {
	net.Conn
	r      *bufio.Reader // what comes, including what was read before
	target string        // host:port of a tunnel, "" to the proxy itself
	ca     *authority
	failed func(error) // the TLS handshake

	once   sync.Once
	conn   net.Conn
	secure bool // once something was read
	err    error
}

// bufferedConn reads from r what comes from Conn.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(b []byte) (int, error) { return c.r.Read(b) }

const tlsHandshake = 0x16 // the record type a TLS client starts with

func (c *sniffConn) open() (net.Conn, error) {
	c.once.Do(func() {
		plain := bufferedConn{c.Conn, c.r}
		c.conn = plain
		first, err := c.r.Peek(1)
		if err != nil || first[0] != tlsHandshake {
			return // (reading tells the error again)
		}
		t := tls.Server(plain, &tls.Config{
			MinVersion: tls.VersionTLS12,
			NextProtos: []string{"http/1.1"}, // (WebSockets need it)
			GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
				return c.ca.certificate(c.certificateHost(hello))
			},
		})
		c.conn, c.secure = t, true
		if c.err = t.Handshake(); c.err != nil && c.failed != nil {
			c.failed(c.err)
		}
	})
	return c.conn, c.err
}

// certificateHost is the host to present a certificate for. In a tunnel
// that is the one the browser asked for, whatever it says in the handshake.
func (c *sniffConn) certificateHost(hello *tls.ClientHelloInfo) string {
	if host, _, err := net.SplitHostPort(c.target); err == nil {
		return host
	}
	if hello.ServerName != "" {
		return hello.ServerName
	}
	host, _, _ := net.SplitHostPort(c.Conn.LocalAddr().String())
	return host
}

func (c *sniffConn) Read(b []byte) (int, error) {
	conn, err := c.open()
	if err != nil {
		return 0, err
	}
	return conn.Read(b)
}

// Write answers what Read got.
func (c *sniffConn) Write(b []byte) (int, error) {
	conn, err := c.open()
	if err != nil {
		return 0, err
	}
	return conn.Write(b)
}

func (c *sniffConn) Close() error {
	c.once.Do(func() { c.conn, c.err = c.Conn, net.ErrClosed }) // (nothing was read)
	if c.secure && c.err == nil {
		return c.conn.Close()
	}
	return c.Conn.Close()
}

// sniffListener accepts the browsers' connections to the proxy.
type sniffListener struct {
	net.Listener
	wrap func(net.Conn) net.Conn
}

func (l sniffListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.wrap(conn), nil
}

// tunnels is the listener of the connections inside CONNECT tunnels.
type tunnels struct {
	conns chan net.Conn
	done  chan struct{}
	close sync.Once
}

func newTunnels() *tunnels {
	return &tunnels{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (t *tunnels) Accept() (net.Conn, error) {
	select {
	case c := <-t.conns:
		return c, nil
	case <-t.done:
		return nil, net.ErrClosed
	}
}

// add gives the server a connection, or closes it.
func (t *tunnels) add(c net.Conn) {
	select {
	case t.conns <- c:
	case <-t.done:
		c.Close()
	case <-time.After(10 * time.Second):
		c.Close()
	}
}

func (t *tunnels) Close() error {
	t.close.Do(func() { close(t.done) })
	return nil
}

func (t *tunnels) Addr() net.Addr { return tunnelAddr{} }

type tunnelAddr struct{}

func (tunnelAddr) Network() string { return "tunnel" }
func (tunnelAddr) String() string  { return "tunnel" }
