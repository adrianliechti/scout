package passwords

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/adrianliechti/scout/browser"
	"github.com/ugorji/go/codec"
)

// pass-cli writes binary values as JSON arrays of octets. The original
// encoding/json accepts these as well as the base64 form of []byte.
type protonBytes []byte

func (b *protonBytes) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, (*[]byte)(b))
}

// Only these fields from pass-cli's login list go into the index. In
// particular, skip content (which includes a private key) as it streams by.
type protonPasskey struct {
	KeyID        string      `json:"key_id"`
	CredentialID protonBytes `json:"credential_id"`
	RPID         string      `json:"rp_id"`
	Domain       string      `json:"domain"`
	UserName     string      `json:"user_name"`
	DisplayName  string      `json:"user_display_name"`
}

func (p protonPasskey) listed() (Passkey, bool) {
	id := p.CredentialID
	if len(id) == 0 {
		var err error
		id, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(p.KeyID, "="))
		if err != nil {
			return Passkey{}, false
		}
	}
	rp := cmp.Or(p.RPID, p.Domain)
	return Passkey{rp: rp, id: string(id), Username: cmp.Or(p.UserName, p.DisplayName)}, rp != "" && len(id) > 0 && len(id) <= 1023
}

var (
	errPasskeyChanged = errors.New("This passkey is no longer available.")
	errPasskeyFormat  = errors.New("Scout cannot use this Proton Pass passkey format.")
)

// assertPasskey is called only after the user has approved a specific
// account. Recheck the item and the credential inside it. Neither
// the website's login URL nor a passkey's display label establishes its RP.
func (p *proton) assertPasskey(ctx context.Context, k Passkey, r browser.PasskeyRequest, verified bool) (browser.PasskeyCredential, error) {
	var none browser.PasskeyCredential
	var out struct {
		Login *struct {
			Passkeys []struct {
				protonPasskey
				Content    protonBytes `json:"content"`
				UserHandle protonBytes `json:"user_handle"`
			} `json:"passkeys"`
		} `json:"Login"`
	}
	err := protonView(ctx, p, k.login, &out)
	if out.Login != nil {
		for _, saved := range out.Login.Passkeys {
			defer clear(saved.Content)
		}
	}
	if err != nil {
		return none, err
	}
	if out.Login == nil || !k.matches(r) {
		return none, errPasskeyChanged
	}
	for _, saved := range out.Login.Passkeys {
		item, ok := saved.listed()
		if !ok || item.id != k.id || item.rp != k.rp || item.Username != "" && item.Username != k.Username {
			continue
		}
		if err := ctx.Err(); err != nil {
			return none, err
		}
		return protonAssertion(r, k, saved.Content, saved.UserHandle, verified)
	}
	return none, errPasskeyChanged
}

// Proton Pass Common serializes a versioned MessagePack envelope containing
// a second MessagePack document. See its src/passkey/{passkey_handling,
// protonpasskey}.rs. Never propagate decoder errors containing item data.
func unpack(data []byte, out any) bool {
	var h codec.MsgpackHandle
	h.MaxDepth, h.MaxInitLen, h.MaxBytesLen = 16, 128, 65536
	d := codec.NewDecoderBytes(data, &h)
	return len(data) <= 65536 && d.Decode(out) == nil && d.NumBytesRead() == len(data)
}

type protonCredential struct {
	RPID       string `codec:"rid"`
	ID         []byte `codec:"cid"`
	UserHandle []byte `codec:"uhd"`
	Counter    uint32 `codec:"cnt"`
	Key        struct {
		Type       protonLabel      `codec:"kty"`
		Algorithm  protonLabel      `codec:"alg"`
		Parameters [][2]protonValue `codec:"par"`
	} `codec:"key"`
}

type protonLabel struct {
	Tag   string `codec:"t"`
	Value string `codec:"c"`
}

type protonValue struct {
	Tag   string    `codec:"t"`
	Value codec.Raw `codec:"c"`
}

func protonAssertion(r browser.PasskeyRequest, k Passkey, content, handle []byte, verified bool) (browser.PasskeyCredential, error) {
	var none browser.PasskeyCredential
	var envelope struct {
		Version uint8  `codec:"v"`
		Data    []byte `codec:"c"`
	}
	var key protonCredential
	ok := unpack(content, &envelope)
	defer clear(envelope.Data)
	if !ok || envelope.Version != 1 {
		return none, errPasskeyFormat
	}
	ok = unpack(envelope.Data, &key)
	// A tagged value may hold private material even if we reject the
	// credential before signing.
	defer func() {
		for _, pair := range key.Key.Parameters {
			clear(pair[1].Value)
		}
	}()
	if !ok {
		return none, errPasskeyFormat
	}
	if key.RPID != r.RPID || string(key.ID) != k.id || len(key.UserHandle) > 64 ||
		len(handle) > 0 && !bytes.Equal(handle, key.UserHandle) || len(r.IDs) == 0 && len(key.UserHandle) == 0 {
		return none, errPasskeyChanged
	}
	// Synced Proton credentials have both backup flags set and no counter.
	// We can't update a stateful counter through the read-only integration.
	if key.Counter != 0 {
		return none, errPasskeyFormat
	}
	hash := sha256.Sum256([]byte(r.RPID))
	flags := byte(0x19) // user present, backup eligible, backed up
	if verified {
		flags |= 0x04 // user verified for this request
	}
	auth := append(hash[:], flags, 0, 0, 0, 0)
	client := r.ClientDataJSON()
	digest := sha256.Sum256(client)
	sig, err := key.sign(append(auth, digest[:]...))
	if err != nil {
		return none, err
	}
	return browser.PasskeyCredential{ID: key.ID, Attachment: "platform", ClientDataJSON: client,
		AuthenticatorData: auth, UserHandle: key.UserHandle, Signature: sig}, nil
}

// Proton stores COSE labels and values as tagged pairs. Check the assigned
// algorithm, curve and public key before using the private key.
func (c *protonCredential) sign(message []byte) ([]byte, error) {
	k := c.Key
	if k.Type.Tag != "assign" || k.Algorithm.Tag != "assign" {
		return nil, errPasskeyFormat
	}
	var curve struct {
		Inner []byte `codec:"inner"`
	}
	var params [5][]byte
	for _, pair := range k.Parameters {
		label, value := pair[0], pair[1]
		var n int
		if label.Tag != "int" || !unpack(label.Value, &n) || n < -4 || n > -1 {
			return nil, errPasskeyFormat
		}
		if n == -1 {
			if value.Tag != "int" || curve.Inner != nil || !unpack(value.Value, &curve) {
				return nil, errPasskeyFormat
			}
		} else {
			if value.Tag != "bytes" || params[-n] != nil || !unpack(value.Value, &params[-n]) {
				return nil, errPasskeyFormat
			}
			defer clear(params[-n])
		}
	}
	// The curve is an i128 in little-endian order.
	if len(curve.Inner) != 16 || !bytes.Equal(curve.Inner[1:], make([]byte, 15)) {
		return nil, errPasskeyFormat
	}
	switch k.Algorithm.Value {
	case "ES256", "ESP256":
		if k.Type.Value != "EC2" || curve.Inner[0] != 1 {
			return nil, errPasskeyFormat
		}
		key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), params[4])
		if err != nil {
			return nil, errPasskeyFormat
		}
		pub, err := key.PublicKey.Bytes()
		if err != nil || !bytes.Equal(params[2], pub[1:33]) || !bytes.Equal(params[3], pub[33:]) {
			return nil, errPasskeyFormat
		}
		hash := sha256.Sum256(message)
		return ecdsa.SignASN1(rand.Reader, key, hash[:])
	case "EdDSA", "Ed25519":
		if k.Type.Value != "OKP" || curve.Inner[0] != 6 || len(params[3]) != ed25519.SeedSize || params[4] != nil {
			return nil, errPasskeyFormat
		}
		key := ed25519.NewKeyFromSeed(params[3])
		defer clear(key)
		if !bytes.Equal(params[2], key.Public().(ed25519.PublicKey)) {
			return nil, errPasskeyFormat
		}
		return ed25519.Sign(key, message), nil
	default:
		return nil, errPasskeyFormat
	}
}
