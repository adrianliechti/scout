package browser

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestCredentials checks Credential Management, WebAuthn and FedCM
// against Chrome 158 on a machine with no authenticator; the values were
// measured in Chromium 158.
func TestCredentials(t *testing.T) {
	p := fingerprintPage(t, Options{UserAgent: chromeMacUA})
	expectEval(t, p, [][2]string{
		{`Object.getOwnPropertyNames(PublicKeyCredential).join()`, "length,name,prototype,getClientCapabilities,isConditionalMediationAvailable,isUserVerifyingPlatformAuthenticatorAvailable,parseCreationOptionsFromJSON,parseRequestOptionsFromJSON,signalAllAcceptedCredentials,signalCurrentUserDetails,signalUnknownCredential"},
		{`Object.getOwnPropertyNames(PublicKeyCredential.prototype).join() + ' ' + Object.getPrototypeOf(PublicKeyCredential) .name`, "rawId,response,authenticatorAttachment,getClientExtensionResults,toJSON,constructor Credential"},
		{`[Object.prototype.toString.call(navigator.credentials), typeof AuthenticatorAttestationResponse, typeof IdentityCredential, Credential.length].join()`, "[object CredentialsContainer],function,function,0"},
		{`(() => { try { new PublicKeyCredential(); } catch (e) { return e.message; } })()`, "Failed to construct 'PublicKeyCredential': Illegal constructor"},
		{`(() => { const c = new PasswordCredential({ id: 'a', password: 'b' }); return [c.id, c.type, c.password, c.name, c.iconURL, c instanceof Credential].join(); })()`, "a,password,b,,,true"},
		{`(() => { try { new PasswordCredential({ id: 'a' }); } catch (e) { return e.message; } })()`, "Failed to construct 'PasswordCredential': Failed to read the 'password' property from 'PasswordCredentialData': Required member is undefined."},
		{`(() => { try { new PasswordCredential({ id: '', password: 'a' }); } catch (e) { return e.message; } })()`, "Failed to construct 'PasswordCredential': 'id' must not be empty."},
		{`(() => { document.body.innerHTML = '<form><input name=u autocomplete=username value=me><input name=p type=password autocomplete=current-password value=pw></form>'; const c = new PasswordCredential(document.forms[0]); return [c.id, c.password, c.name].join(); })()`, "me,pw,"},
		{`(() => { const c = new FederatedCredential({ id: 'a', provider: 'https://idp.example/x' }); return [c.id, c.type, c.provider, c.protocol, c.name, c.iconURL].join(); })()`, "a,federated,https://idp.example,,,"},
		{`(() => { const o = PublicKeyCredential.parseCreationOptionsFromJSON({ challenge: 'AAAA', rp: { name: 'x' }, user: { id: 'AQID', name: 'u', displayName: 'U' }, pubKeyCredParams: [{ type: 'public-key', alg: -7 }] });
		   return [Object.keys(o).join(), Object.prototype.toString.call(o.challenge), o.challenge.byteLength, o.user.id.byteLength, JSON.stringify(o.rp), JSON.stringify(o.pubKeyCredParams)].join(' '); })()`,
			`attestation,challenge,excludeCredentials,hints,pubKeyCredParams,rp,user [object ArrayBuffer] 3 3 {"name":"x"} [{"alg":-7,"type":"public-key"}]`},
		{`(() => { try { PublicKeyCredential.parseCreationOptionsFromJSON({ challenge: '!!' }); } catch (e) { return e.message; } })()`, "Failed to execute 'parseCreationOptionsFromJSON' on 'PublicKeyCredential': Failed to read the 'pubKeyCredParams' property from 'PublicKeyCredentialCreationOptionsJSON': Required member is undefined."},
		{`Object.keys(PublicKeyCredential.parseRequestOptionsFromJSON({ challenge: 'AAAA', allowCredentials: [{ type: 'public-key', id: 'AQ' }], userVerification: 'required' })).join()`, "allowCredentials,challenge,hints,userVerification"},
		{`(() => { const e = new IdentityCredentialError('m', { error: 'e', code: 'c', url: 'u' }); return [e.name, e.message, e.error, e.code, e.url, e instanceof DOMException].join(); })()`, "IdentityCredentialError,m,e,e,u,true"},
	})
	for _, c := range [][2]string{
		{`PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable()`, "false"},
		{`Promise.all([PublicKeyCredential.isConditionalMediationAvailable(), Credential.isConditionalMediationAvailable()]).then(String)`, "true,false"},
		{`PublicKeyCredential.getClientCapabilities().then(c => Object.keys(c).length + ' ' + c.userVerifyingPlatformAuthenticator + ' ' + c.conditionalGet + ' ' + c['extension:prf'])`, "24 false true true"},
		// an IP address is no relying party
		{`navigator.credentials.create({ publicKey: { challenge: new Uint8Array(8), rp: { name: 'x' }, user: { id: new Uint8Array(8), name: 'u', displayName: 'U' }, pubKeyCredParams: [{ type: 'public-key', alg: -7 }] } }).catch(e => e.name + ': ' + e.message)`,
			"SecurityError: This is an invalid domain."},
		{`navigator.credentials.create({ publicKey: { challenge: new Uint8Array(8) } }).catch(e => e.message)`,
			"Failed to execute 'create' on 'CredentialsContainer': Failed to read the 'publicKey' property from 'CredentialCreationOptions': Failed to read the 'pubKeyCredParams' property from 'PublicKeyCredentialCreationOptions': Required member is undefined."},
		{`navigator.credentials.get().catch(e => e.name + ': ' + e.message)`, "NotSupportedError: No credential type was specified in the request."},
		{`navigator.credentials.create({}).catch(e => e.name + ': ' + e.message)`, "NotSupportedError: Only exactly one of 'password', 'federated', and 'publicKey' credential types are currently supported."},
		{`Promise.all([navigator.credentials.get({ password: true }), navigator.credentials.get({ federated: { providers: ['https://x.com'] } })]).then(String)`, ","},
		{`navigator.credentials.create({ password: { id: 'a', password: 'b', name: 'n', iconURL: 'https://x/i.png' } }).then(c => [Object.prototype.toString.call(c), c.id, c.name, c.iconURL].join())`, "[object PasswordCredential],a,n,https://x/i.png"},
		{`navigator.credentials.store(new PasswordCredential({ id: 'a', password: 'b' })).then(String)`, "undefined"},
		{`navigator.credentials.store({}).catch(e => e.message)`, "Failed to execute 'store' on 'CredentialsContainer': parameter 1 is not of type 'Credential'."},
		{`IdentityProvider.getUserInfo({ configURL: 'https://idp.example/c.json', clientId: '1' }).catch(e => e.name + ': ' + e.message)`, "InvalidStateError: UserInfo request must be initiated from a frame that is the same origin with the provider."},
	} {
		if g := await(t, p, c[0]); g != c[1] {
			t.Errorf("%s\n got %q\nwant %q", strings.TrimSpace(c[0]), g, c[1])
		}
	}
}

// TestWebAuthnNoAuthenticator checks WebAuthn requests on a domain: with
// no authenticator a modal request waits for its timeout (an abort ends
// it), a conditional one waits for the user, and one request runs at a
// time, as in Chromium 158.
func TestWebAuthnNoAuthenticator(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<!doctype html><title>webauthn</title>`))
	}))
	t.Cleanup(srv.Close)
	b := New(Options{UserAgent: chromeMacUA})
	t.Cleanup(b.Close)
	p := b.NewPage()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Navigate(ctx, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)+"/"); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{
		{`(async () => { const out = [], ch = new Uint8Array(32), ac = new AbortController();
		   const settle = (p, ms) => Promise.race([p.then((v) => 'ok ' + v, (e) => e.name + ': ' + e.message), new Promise((r) => setTimeout(() => r('pending'), ms))]);
		   const cond = navigator.credentials.get({ mediation: 'conditional', publicKey: { challenge: ch }, signal: ac.signal });
		   out.push(await settle(cond, 100));
		   out.push(await settle(navigator.credentials.get({ publicKey: { challenge: ch, timeout: 100 } }), 100));
		   ac.abort(); out.push(await settle(cond, 100));
		   const ac2 = new AbortController(); const modal = navigator.credentials.get({ publicKey: { challenge: ch, timeout: 100 }, signal: ac2.signal });
		   out.push(await settle(modal, 200));
		   ac2.abort(); out.push(await settle(modal, 100));
		   out.push(await settle(PublicKeyCredential.signalUnknownCredential({ rpId: location.hostname, credentialId: 'AQ' }), 100));
		   out.push(await settle(PublicKeyCredential.signalUnknownCredential({ rpId: 'example.com', credentialId: 'AQ' }), 1000));
		   return out.join(' | '); })()`,
			"pending | OperationError: A request is already pending. | AbortError: signal is aborted without reason | pending | AbortError: signal is aborted without reason | ok undefined | " +
				"SecurityError: The relying party ID is not a registrable domain suffix of, nor equal to the current domain. Subsequently, an attempt to fetch the .well-known/webauthn resource of the claimed RP ID failed."},
	} {
		if g := await(t, p, c[0]); g != c[1] {
			t.Errorf("%s\n got %q\nwant %q", strings.TrimSpace(c[0]), g, c[1])
		}
	}
}
