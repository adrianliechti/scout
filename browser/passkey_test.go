package browser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type testPasskeys func(context.Context, PasskeyRequest) (PasskeyCredential, error)

func (f testPasskeys) PasskeysAvailable() bool { return true }
func (f testPasskeys) Passkey(ctx context.Context, r PasskeyRequest) (PasskeyCredential, error) {
	return f(ctx, r)
}

func passkeyPage(t *testing.T, site string, provider testPasskeys) *Page {
	t.Helper()
	b := New(Options{Transport: storageSite{}})
	t.Cleanup(b.Close)
	p := b.NewPage()
	p.SetPasskeyProvider(provider)
	if err := p.Navigate(t.Context(), site); err != nil {
		t.Fatal(err)
	}
	return p
}

func testCredential(r PasskeyRequest) PasskeyCredential {
	hash := sha256.Sum256([]byte(r.RPID))
	data := append(hash[:], 5, 0, 0, 0, 0)
	res := PasskeyCredential{ID: []byte{0xfb, 0xff}, AuthenticatorData: data, ClientDataJSON: r.ClientDataJSON(), Attachment: "platform"}
	res.Signature = []byte{4, 5, 6}
	res.UserHandle = []byte{1, 2}
	return res
}

// Pocket ID and other SimpleWebAuthn clients consume both the individual
// ArrayBuffers and the encoded JSON form of a public key credential.
func TestPasskey(t *testing.T) {
	const origin = "https://id.dihei.ai:8443"
	requested := make(chan PasskeyRequest, 2)
	p := passkeyPage(t, origin+"/login", func(_ context.Context, r PasskeyRequest) (PasskeyCredential, error) {
		requested <- r
		return testCredential(r), nil
	})
	if got := await(t, p, `(async () => [await PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable(),
		(await PublicKeyCredential.getClientCapabilities()).passkeyPlatformAuthenticator,
		await PublicKeyCredential.isConditionalMediationAvailable()].join())()`); got != "true,true,false" {
		t.Fatal(got)
	}
	if got := await(t, p, `navigator.credentials.create({publicKey: PublicKeyCredential.parseCreationOptionsFromJSON({
		rp: { name: 'Pocket ID', id: 'dihei.ai' }, user: { id: 'AQI', name: 'user', displayName: 'User' },
		challenge: '-_8', pubKeyCredParams: [{ type: 'public-key', alg: -7 }]
	})}).catch(e=>e.name)`); got != "NotSupportedError" {
		t.Fatalf("create: %s", got)
	}
	if got := await(t, p, `(async () => {
		const a = new Uint8Array([8,9,10,11]), options = {challenge: a.subarray(1,3), userVerification: 'required'};
		const result = navigator.credentials.get({publicKey:options});
		a.fill(0);
		const c = await result, r = c.response, json = c.toJSON();
		const client = JSON.parse(new TextDecoder().decode(r.clientDataJSON));
		return [c instanceof PublicKeyCredential, c instanceof Credential, c.id, c.type, c.authenticatorAttachment,
			Object.prototype.toString.call(r), r instanceof AuthenticatorAssertionResponse,
			c.rawId instanceof ArrayBuffer, c.rawId === c.rawId, c.response === c.response, json.rawId,
			client.origin, client.type, client.challenge, client.crossOrigin, json.response.signature, json.response.userHandle,
			r.signature.byteLength, r.userHandle.byteLength, Object.keys(c.getClientExtensionResults()).length].join(' ');
	})()`); got != "true true -_8 public-key platform [object AuthenticatorAssertionResponse] true true true true -_8 "+origin+" webauthn.get CQo false BAUG AQI 3 2 0" {
		t.Fatalf("get: %s", got)
	}
	r := <-requested
	if r.Origin != origin || r.RPID != "id.dihei.ai" || len(r.IDs) != 0 ||
		!bytes.Equal(r.Challenge, []byte{9, 10}) || r.Verification != "required" {
		t.Fatalf("wrong assertion options: %+v", r)
	}
}

func TestPasskeyScope(t *testing.T) {
	var calls atomic.Int32
	provider := func(_ context.Context, r PasskeyRequest) (PasskeyCredential, error) {
		calls.Add(1)
		return testCredential(r), nil
	}
	p := passkeyPage(t, "https://user.github.io/", provider)
	const get = `navigator.credentials.get({publicKey:{challenge:new Uint8Array(16),rpId:`
	for _, rp := range []string{"io", "github.io", "r.github.io", "other.github.io", ".", "", "user.github.io:443", "user.github.io."} {
		if got := await(t, p, get+"'"+rp+"'}}).catch(e=>e.name)"); got != "SecurityError" {
			t.Errorf("RP %q: %s", rp, got)
		}
	}
	const request = `navigator.credentials.get({publicKey:{challenge:new Uint8Array(16)}}).catch(e=>e.name)`
	if got := await(t, p, `navigator.credentials.get({mediation:'conditional',publicKey:{challenge:new Uint8Array(16)}}).catch(e=>e.name)`); got != "NotSupportedError" {
		t.Errorf("conditional: %s", got)
	}
	p.SetVisible(false)
	if got := await(t, p, request); got != "NotAllowedError" {
		t.Errorf("hidden: %s", got)
	}
	p.SetVisible(true)
	if err := p.Do(func(c *Context) { c.unverifiedTLS = true }); err != nil {
		t.Fatal(err)
	}
	if got := await(t, p, request); got != "SecurityError" {
		t.Errorf("certificate exception: %s", got)
	}
	if calls.Load() != 0 {
		t.Error("an unauthorized request reached the provider")
	}
}

func TestPasskeyRelyingParty(t *testing.T) {
	// A parent domain can be the RP. The challenge still binds the exact
	// origin, including the requesting subdomain and port.
	const origin = "https://id.dihei.ai:8443"
	request := make(chan PasskeyRequest, 1)
	p := passkeyPage(t, origin+"/login", func(_ context.Context, r PasskeyRequest) (PasskeyCredential, error) {
		request <- r
		res := testCredential(r)
		res.UserHandle = nil // allowed with an explicit credential ID
		return res, nil
	})
	if got := await(t, p, `navigator.credentials.get({publicKey:PublicKeyCredential.parseRequestOptionsFromJSON({
		rpId:'dihei.ai',challenge:'AQID',allowCredentials:[{type:'public-key',id:'-_8'}]
	})}).then(c => [c.id, c.response.userHandle === null, 'userHandle' in c.toJSON().response].join())`); got != "-_8,true,false" {
		t.Fatal(got)
	}
	r := <-request
	if r.Origin != origin || r.RPID != "dihei.ai" || len(r.IDs) != 1 || !bytes.Equal(r.IDs[0], []byte{251, 255}) {
		t.Fatalf("wrong relying party or credential restrictions: %+v", r)
	}
}

func TestPasskeyCancel(t *testing.T) {
	for _, action := range []string{"abort", "hide", "navigate", "close"} {
		t.Run(action, func(t *testing.T) {
			started, canceled := make(chan struct{}), make(chan struct{})
			p := passkeyPage(t, "https://example.org/", func(ctx context.Context, r PasskeyRequest) (PasskeyCredential, error) {
				close(started)
				<-ctx.Done()
				close(canceled)
				return testCredential(r), nil // a late success must not reach the page
			})
			eval(t, p, `window.ac = new AbortController();
				window.result = navigator.credentials.get({signal:ac.signal, publicKey:{challenge:new Uint8Array(32)}})
				.then(() => 'success', e => e.name); 0`)
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("no prompt")
			}
			switch action {
			case "abort":
				eval(t, p, "ac.abort()")
			case "hide":
				p.SetVisible(false)
			case "navigate":
				if err := p.Navigate(t.Context(), "https://example.net/"); err != nil {
					t.Fatal(err)
				}
			case "close":
				p.Close()
			}
			select {
			case <-canceled:
			case <-time.After(time.Second):
				t.Fatal("prompt was left open")
			}
			if action == "abort" && await(t, p, "result") != "AbortError" ||
				action == "hide" && await(t, p, "result") != "NotAllowedError" {
				t.Error("the canceled operation resolved")
			}
		})
	}
}

func TestPasskeyResponseChecks(t *testing.T) {
	for _, change := range []func(*PasskeyCredential){
		func(c *PasskeyCredential) { c.ID = []byte{99} },
		func(c *PasskeyCredential) { c.AuthenticatorData[0]++ },
		func(c *PasskeyCredential) { c.AuthenticatorData[32] &^= 1 },
		func(c *PasskeyCredential) { c.AuthenticatorData[32] &^= 4 },
		func(c *PasskeyCredential) { c.AuthenticatorData[32] |= 0x40 },
		func(c *PasskeyCredential) { c.ClientDataJSON = []byte("{}") },
		nil,
	} {
		p := passkeyPage(t, "https://example.org/", func(ctx context.Context, r PasskeyRequest) (PasskeyCredential, error) {
			if change == nil {
				return PasskeyCredential{}, errors.New("sensitive provider error")
			}
			res := testCredential(r)
			change(&res)
			return res, nil
		})
		if got := await(t, p, `navigator.credentials.get({publicKey:PublicKeyCredential.parseRequestOptionsFromJSON({
			challenge:'AQID', userVerification:'required', allowCredentials:[{type:'public-key',id:'-_8'}]
		})}).catch(e=>e.name+': '+e.message)`); got != "NotAllowedError: The passkey request was not allowed." {
			t.Errorf("bad response: %s", got)
		}
	}
}
