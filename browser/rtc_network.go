package browser

import (
	"context"
	"crypto"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/adrianliechti/scout/internal/codec/mp4"
	"github.com/adrianliechti/scout/internal/rtcdtls"
	"github.com/adrianliechti/scout/internal/rtcice"
	"github.com/adrianliechti/scout/js"
)

func (c *Context) installRTCNetwork(n *js.Object, keys *js.ObjectMap[crypto.Signer], sources *js.ObjectMap[*rtcMediaRef], access context.Context) {
	realm := c.realm()
	agents := make(map[*rtcice.Agent]func())
	c.onDispose = append(c.onDispose, func() {
		for _, closeAgent := range agents {
			closeAgent()
		}
	})

	_ = n.Set("rtcRemoteSource", newFn(realm, "rtcRemoteSource", func(call *js.Call) (js.Value, error) {
		source := &rtcMediaSource{kind: mp4.Audio, timescale: 48000}
		if call.String(0) == "video" {
			source.kind, source.timescale = mp4.Video, 90000
		}
		handle := realm.NewObject()
		sources.Set(handle, newRTCMediaRef(source))
		return handle.Value(), nil
	}))

	_ = n.Set("rtcOpenICE", newFn(realm, "rtcOpenICE", func(call *js.Call) (js.Value, error) {
		if access.Err() != nil {
			return js.Undefined, js.DOMException("NotAllowedError", "WebRTC is disabled.")
		}
		callback, ok := assertFunction(call.Arg(5))
		if !ok {
			return js.Undefined, js.TypeError("ICE callback required")
		}
		var agent *rtcice.Agent
		deliver := func(event, value string) {
			c.post(func() {
				closeAgent := agents[agent]
				if closeAgent == nil || c.disposed {
					return
				}
				if access.Err() != nil {
					closeAgent()
					event, value = "connection", "failed"
				}
				if _, err := callback(js.Undefined, js.Str(event), js.Str(value)); err != nil {
					c.reportException(err)
				}
			})
		}
		loopback := false
		if c.url != nil {
			host := c.url.Hostname()
			addr, _ := netip.ParseAddr(host)
			loopback = host == "localhost" || addr.IsLoopback()
		}
		a, err := rtcice.Open(rtcice.Config{
			Fragment: call.String(0), Password: call.String(1), Controlling: call.Bool(2),
			RelayOnly: call.Bool(3), Servers: exportStrings(call.Arg(4)), Loopback: loopback,
			Gathering:  func(state string) { deliver("gathering", state) },
			Candidate:  func(candidate string) { deliver("candidate", candidate) },
			Connection: func(state string) { deliver("connection", state) },
		})
		if err != nil {
			return js.Undefined, js.DOMException("OperationError", err.Error())
		}
		agent = a
		session := &rtcMediaSession{ice: a, tracks: make(map[string]*rtcMediaBinding), notify: deliver}
		// Shut down the socket even if the page's event loop is busy. Keep
		// session cleanup and notification on the page thread.
		unwatch := context.AfterFunc(access, func() {
			a.Close()
			deliver("connection", "failed")
		})
		agents[a] = func() {
			delete(agents, a)
			unwatch()
			a.Close()
			session.stop()
		}
		object := realm.NewObject()
		_ = object.Set("remote", newFn(realm, "remote", func(call *js.Call) (js.Value, error) {
			if access.Err() == nil {
				a.SetRemote(call.String(0), call.String(1), call.Bool(2))
			}
			return js.Undefined, nil
		}))
		_ = object.Set("candidate", newFn(realm, "candidate", func(call *js.Call) (js.Value, error) {
			if access.Err() != nil {
				return js.Undefined, nil
			}
			host := strings.Trim(call.String(0), "[]")
			port := uint16(toInt(call.Arg(1)))
			if ip, err := netip.ParseAddr(host); err == nil {
				a.AddRemote(netip.AddrPortFrom(ip, port))
			} else if strings.HasSuffix(strings.ToLower(host), ".local") {
				go func() {
					ctx, cancel := context.WithTimeout(access, 2*time.Second)
					defer cancel()
					addresses, _ := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
					for _, addr := range addresses {
						a.AddRemote(netip.AddrPortFrom(addr, port))
					}
				}()
			}
			return js.Undefined, nil
		}))
		_ = object.Set("secure", newFn(realm, "secure", func(call *js.Call) (js.Value, error) {
			if access.Err() != nil {
				return js.Undefined, nil
			}
			raw := strings.ReplaceAll(call.String(0), ":", "")
			fp, err := hex.DecodeString(raw)
			handle, _ := asObj(call.Arg(1))
			if err != nil || len(fp) != 32 || handle == nil || keys.Get(handle) == nil {
				deliver("dtls", "failed")
				return js.Undefined, nil
			}
			var fingerprint [32]byte
			copy(fingerprint[:], fp)
			session.start(rtcdtls.Config{Fingerprint: fingerprint, PrivateKey: keys.Get(handle),
				Certificate: bytesOf(call.Arg(2))}, call.Bool(3))
			return js.Undefined, nil
		}))
		_ = object.Set("media", newFn(realm, "media", func(call *js.Call) (js.Value, error) {
			if access.Err() != nil {
				return js.Undefined, nil
			}
			var config rtcMediaConfig
			if err := json.Unmarshal([]byte(call.String(0)), &config); err != nil {
				return js.Undefined, js.DOMException("OperationError", "Invalid WebRTC media configuration.")
			}
			get := func(val js.Value) *rtcMediaRef {
				if handle, ok := asObj(val); ok {
					return sources.Get(handle)
				}
				return nil
			}
			session.configure(config, get(call.Arg(1)), get(call.Arg(2)))
			return js.Undefined, nil
		}))
		_ = object.Set("senderStats", newFn(realm, "senderStats", func(call *js.Call) (js.Value, error) {
			stats := session.senderStats(call.String(0))
			o := realm.NewObject()
			_ = o.Set("packetsSent", js.Number(float64(stats.packets)))
			_ = o.Set("bytesSent", js.Number(float64(stats.payload)))
			_ = o.Set("headerBytesSent", js.Number(float64(stats.headers)))
			if call.String(1) == "video" {
				_ = o.Set("framesSent", js.Number(float64(stats.frames)))
				_ = o.Set("framesEncoded", js.Number(float64(stats.encoded)))
				_ = o.Set("keyFramesEncoded", js.Number(float64(stats.keyFrames)))
			}
			return o.Value(), nil
		}))
		_ = object.Set("transportStats", newFn(realm, "transportStats", func(*js.Call) (js.Value, error) {
			stats := a.Stats()
			o := realm.NewObject()
			_ = o.Set("packetsSent", js.Number(float64(stats.PacketsSent)))
			_ = o.Set("bytesSent", js.Number(float64(stats.BytesSent)))
			_ = o.Set("packetsReceived", js.Number(float64(stats.PacketsReceived)))
			_ = o.Set("bytesReceived", js.Number(float64(stats.BytesReceived)))
			return o.Value(), nil
		}))
		_ = object.Set("close", newFn(realm, "close", func(*js.Call) (js.Value, error) {
			if closeAgent := agents[a]; closeAgent != nil {
				closeAgent()
			}
			return js.Undefined, nil
		}))
		return object.Value(), nil
	}))
}
