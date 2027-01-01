package browser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/adrianliechti/scout/js"
	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// PasskeyProvider handles modal WebAuthn sign-in requests for a page.
// PasskeysAvailable reports platform support independently of the site.
// Passkey runs off the event loop. The provider must obtain user consent,
// verify the user when required and dismiss its UI when ctx is canceled.
type PasskeyProvider interface {
	PasskeysAvailable() bool
	Passkey(ctx context.Context, request PasskeyRequest) (PasskeyCredential, error)
}

// SetPasskeyProvider supplies the window's authenticator before navigation.
// Without one, public key requests behave as on a machine with no authenticator.
func (p *Page) SetPasskeyProvider(provider PasskeyProvider) {
	_ = p.Do(func(*Context) { p.passkeys = provider })
}

// PasskeyRequest is an assertion for the requesting document's serialized
// origin. IDs restricts the choice to listed credentials when nonempty.
type PasskeyRequest struct {
	Origin, RPID  string
	Challenge     []byte
	IDs           [][]byte
	Verification  string // required, preferred or discouraged
	UserActivated bool   // a recent gesture in the requesting document
}

// ClientDataJSON returns the bytes to bind to a signature. Authenticators
// that serialize their own client data must return those exact bytes.
func (r PasskeyRequest) ClientDataJSON() []byte {
	data, _ := json.Marshal(struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}{"webauthn.get", base64.RawURLEncoding.EncodeToString(r.Challenge), r.Origin, false})
	return data
}

// PasskeyCredential is the public result of a WebAuthn assertion.
type PasskeyCredential struct {
	ID, ClientDataJSON, AuthenticatorData []byte
	Signature, UserHandle                 []byte
	Attachment                            string // platform or cross-platform
}

// Never take the caller's origin from script, from the address bar, or from
// a form's action. A parent RP must be a registrable suffix, including for
// domains with private suffixes (for example github.io).
func (c *Context) passkeyOrigin(r *PasskeyRequest) bool {
	if c != c.page.ctx || c.disposing || c.disposed || c.unverifiedTLS || c.origin() != c.urlOrigin || c.urlOrigin == "null" {
		return false
	}
	host := strings.ToLower(c.url.Hostname())
	if c.url.Scheme != "https" && !(c.url.Scheme == "http" && host == "localhost") {
		return false
	}
	r.Origin = c.origin()
	rp, err := idna.Lookup.ToASCII(r.RPID)
	if err != nil || rp == "" || strings.HasSuffix(rp, ".") || net.ParseIP(host) != nil {
		return false
	}
	r.RPID = strings.ToLower(rp)
	if r.RPID == "localhost" {
		return host == "localhost"
	}
	_, err = publicsuffix.EffectiveTLDPlusOne(r.RPID)
	return err == nil && (host == r.RPID || strings.HasSuffix(host, "."+r.RPID))
}

func (r PasskeyRequest) valid() bool {
	if len(r.Challenge) == 0 || len(r.Challenge) > 64<<10 || len(r.IDs) > 1024 {
		return false
	}
	for _, id := range r.IDs {
		if len(id) == 0 || len(id) > 1023 {
			return false
		}
	}
	return r.Verification == "required" || r.Verification == "preferred" || r.Verification == "discouraged"
}

// Check the platform response against this request before releasing it to
// the document. Preserve clientDataJSON byte for byte, including extra fields.
func (r PasskeyRequest) accepts(result PasskeyCredential) bool {
	var client struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}
	if json.Unmarshal(result.ClientDataJSON, &client) != nil || client.Origin != r.Origin || client.CrossOrigin ||
		client.Challenge != base64.RawURLEncoding.EncodeToString(r.Challenge) || len(result.ID) == 0 {
		return false
	}
	hash := sha256.Sum256([]byte(r.RPID))
	data := result.AuthenticatorData
	// An assertion must show user presence, meet the site's verification
	// requirement and contain no attested credential data (registration).
	if len(data) < 37 || !bytes.Equal(data[:32], hash[:]) || data[32]&0x41 != 1 ||
		r.Verification == "required" && data[32]&4 == 0 {
		return false
	}
	listed := slices.ContainsFunc(r.IDs, func(id []byte) bool { return bytes.Equal(id, result.ID) })
	return client.Type == "webauthn.get" && len(result.Signature) > 0 && len(result.UserHandle) <= 64 &&
		(listed || len(r.IDs) == 0 && len(result.UserHandle) > 0)
}

type passkeyOperation struct{ cancel context.CancelFunc }

func (c *Context) installPasskeyNatives(n *js.Object) {
	provider := c.page.passkeys
	if provider == nil || c.worker != nil {
		return
	}
	_ = n.Set("passkeysAvailable", newFn(c.realm(), "passkeysAvailable", func(*js.Call) (js.Value, error) {
		return js.Bool(provider.PasskeysAvailable()), nil
	}))
	_ = n.Set("cancelPasskey", newFn(c.realm(), "cancelPasskey", func(*js.Call) (js.Value, error) {
		if c.passkey != nil {
			c.passkey.cancel()
			c.passkey = nil
		}
		return js.Undefined, nil
	}))
	_ = n.Set("passkey", newFn(c.realm(), "passkey", func(call *js.Call) (js.Value, error) {
		var r PasskeyRequest
		raw := call.String(0)
		if len(raw) > 2<<20 || json.Unmarshal([]byte(raw), &r) != nil || !r.valid() {
			return c.rejectedPromise(c.domExceptionValue("NotSupportedError", "Invalid public key options.")), nil
		}
		if !c.passkeyOrigin(&r) {
			return c.rejectedPromise(c.domExceptionValue("SecurityError", "Invalid origin or relying party ID.")), nil
		}
		if c.passkey != nil || !c.documentHasFocus(c.doc) {
			return c.rejectedPromise(c.domExceptionValue("NotAllowedError", "The document is not available.")), nil
		}
		_, r.UserActivated = c.activationState()
		timeout := time.Duration(max(10000, min(600000, toInt(call.Arg(1))))) * time.Millisecond
		ctx, cancel := context.WithTimeout(c.resourceContext(), timeout)
		op := &passkeyOperation{cancel}
		c.passkey = op
		promise, resolve, reject := c.realm().NewPromise()
		go func() {
			result, err := provider.Passkey(ctx, r)
			c.post(func() {
				defer cancel()
				if c.passkey != op || c.disposed {
					return
				}
				c.passkey = nil
				if err == nil && ctx.Err() == nil && !c.page.hidden.Load() && r.accepts(result) {
					if data, err := json.Marshal(result); err == nil {
						resolve(js.Str(string(data)))
						return
					}
				}
				// Don't tell a page which accounts exist, or why a provider failed.
				reject(c.domExceptionValue("NotAllowedError", "The passkey request was not allowed."))
			})
		}()
		return promise.Value(), nil
	}))
}
