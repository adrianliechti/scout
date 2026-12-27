package rtcinterop

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/js"
	"github.com/pion/turn/v5"
)

var installTestRoots sync.Once

func TestWebRTCTURN(t *testing.T) {
	// Trust only the fixture certificate in this test process.
	t.Setenv("GODEBUG", "x509usefallbackroots=1")
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(fixture.Close)
	installTestRoots.Do(func() {
		roots := x509.NewCertPool()
		roots.AddCert(fixture.Certificate())
		x509.SetFallbackRoots(roots)
	})

	for _, test := range []struct{ name, protocol, network, host string }{
		{"udp4", "udp", "udp4", "127.0.0.1"},
		{"udp6", "udp", "udp6", "::1"},
		{"tcp", "tcp", "tcp4", "127.0.0.1"},
		{"tls", "tls", "tcp4", "127.0.0.1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			protocol := test.protocol
			bind := net.JoinHostPort(test.host, "0")
			relay := &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP(test.host), Address: test.host}
			const realm, user, password = "scout.test", "scout", "turn-fixture"
			cfg := turn.ServerConfig{Realm: realm, AuthHandler: func(r *turn.RequestAttributes) (string, []byte, bool) {
				return user, turn.GenerateAuthKey(user, realm, password), r.Username == user && r.Realm == realm
			}}
			var holdMS int
			if test.name == "udp4" {
				// Verify that the allocation survives renewal.
				cfg.AllocationLifetime = 2 * time.Second
				holdMS = 3000
			}
			var addr net.Addr
			if protocol == "udp" {
				packet, err := net.ListenPacket(test.network, bind)
				if err != nil {
					if test.network == "udp6" {
						t.Skipf("IPv6 loopback unavailable: %v", err)
					}
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = packet.Close() })
				addr = packet.LocalAddr()
				cfg.PacketConnConfigs = []turn.PacketConnConfig{{PacketConn: packet, RelayAddressGenerator: relay}}
			} else {
				listener, err := net.Listen(test.network, bind)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = listener.Close() })
				addr = listener.Addr()
				if protocol == "tls" {
					listener = tls.NewListener(listener, fixture.TLS.Clone())
				}
				cfg.ListenerConfigs = []turn.ListenerConfig{{Listener: listener, RelayAddressGenerator: relay}}
			}
			server, err := turn.NewServer(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = server.Close() })
			p := peerPage(t)
			url := "turn:" + addr.String() + "?transport=" + protocol
			if protocol == "tls" {
				url = "turns:" + addr.String() + "?transport=tcp"
			}
			got := await(t, p, fmt.Sprintf(`(async () => {
				const config = {iceTransportPolicy:'relay', iceServers:[{urls:%q, username:%q, credential:%q}]};
				const offerer = new RTCPeerConnection(config), answerer = new RTCPeerConnection(config);
				const gather = (pc) => {
					const candidates = [];
					return new Promise(resolve => {
						pc.onicecandidate = e => {
							if (e.candidate?.candidate) candidates.push(e.candidate);
							if (!e.candidate) resolve(candidates.length > 0 && candidates.every(c => c.type === 'relay' && c.relayProtocol === %q));
						};
					});
				};
				const connected = (pc) => new Promise(resolve => {
					pc.onconnectionstatechange = () => {
						if (pc.connectionState === 'connected') resolve(true);
						else if (pc.connectionState === 'failed') resolve(false);
					};
				});
				let hold = false;
				try {
					const connection = Promise.all([connected(offerer), connected(answerer)]);
					const a = gather(offerer), b = gather(answerer);
					offerer.addTransceiver('audio');
					await offerer.setLocalDescription();
					if (!await a) return 'invalid offer candidates';
					await answerer.setRemoteDescription(offerer.localDescription);
					await answerer.setLocalDescription();
					if (!await b) return 'invalid answer candidates';
					await offerer.setRemoteDescription(answerer.localDescription);
					const status = (await connection).join();
                    const holdMS = %d;
                    if (status === 'true,true' && holdMS) {
                        hold = true;
                        await new Promise(resolve => setTimeout(resolve, holdMS));
                    }
                    return status;
				} finally {
					if (!hold) {
                        offerer.close();
                        answerer.close();
                    }
				}
			})()`, url, user, password, protocol, holdMS))
			if got != "true,true" {
				t.Fatalf("TURN over %s: %s", protocol, got)
			}
			if holdMS != 0 {
				if count := server.AllocationCount(); count != 2 {
					t.Fatalf("allocations after refresh = %d, want 2", count)
				}
				p.Close()
			}
		})
	}
}

func peerPage(t *testing.T) *browser.Page {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>ICE</title>"))
	}))
	t.Cleanup(site.Close)
	b := browser.New(browser.Options{WebRTC: true})
	t.Cleanup(b.Close)
	p := b.NewPage()
	if err := p.Navigate(t.Context(), site.URL); err != nil {
		t.Fatal(err)
	}
	return p
}

func await(t *testing.T, p *browser.Page, body string) string {
	t.Helper()
	eval := func(code string) js.Value {
		t.Helper()
		var out js.Value
		var evalErr error
		if err := p.Do(func(c *browser.Context) { out, evalErr = c.Evaluate(code) }); err != nil {
			t.Fatal(err)
		}
		if evalErr != nil {
			t.Fatal(evalErr)
		}
		return out
	}
	eval("window.result=null;(" + body + ").then(v=>window.result=String(v),e=>window.result=String(e))")
	for deadline := time.Now().Add(7 * time.Second); time.Now().Before(deadline); {
		if value, ok := eval("window.result").AsString(); ok {
			return value
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("call did not settle")
	return ""
}
