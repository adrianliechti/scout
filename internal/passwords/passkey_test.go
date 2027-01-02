package passwords

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/adrianliechti/scout/browser"
	"github.com/ugorji/go/codec"
)

// Like serde's Vec<u8>, use arrays of numbers even in MessagePack.
func octets(b []byte) []int {
	out := make([]int, len(b))
	for i, v := range b {
		out[i] = int(v)
	}
	return out
}

func packed(t *testing.T, value any) []byte {
	t.Helper()
	var data []byte
	if err := codec.NewEncoderBytes(&data, &codec.MsgpackHandle{}).Encode(value); err != nil {
		t.Fatal(err)
	}
	return data
}

func testPasskey(t *testing.T, algorithm string) ([]byte, func([]byte, []byte) bool) {
	t.Helper()
	var verify func([]byte, []byte) bool
	var values [][]byte
	curve, kind := byte(1), "EC2"
	if algorithm == "ES256" {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		pub, _ := key.PublicKey.Bytes()
		priv, _ := key.Bytes()
		values = [][]byte{pub[1:33], pub[33:], priv}
		verify = func(msg, sig []byte) bool {
			hash := sha256.Sum256(msg)
			return ecdsa.VerifyASN1(&key.PublicKey, hash[:], sig)
		}
	} else {
		curve, kind = 6, "OKP"
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		values = [][]byte{pub, key.Seed()}
		verify = func(msg, sig []byte) bool { return ed25519.Verify(pub, msg, sig) }
	}
	tag := func(name string, v any) any { return map[string]any{"t": name, "c": v} }
	params := [][]any{{tag("int", -1), tag("int", map[string]any{"inner": octets(append([]byte{curve}, make([]byte, 15)...))})}}
	for i, b := range values {
		params = append(params, []any{tag("int", -2-i), tag("bytes", octets(b))})
	}
	item := packed(t, map[string]any{
		"key": map[string]any{"kty": tag("assign", kind), "alg": tag("assign", algorithm), "par": params, "kops": []int{}},
		"cid": []int{255, 2, 3}, "rid": "id.dihei.ai", "uhd": []int{9, 8}, "cnt": nil,
	})
	return packed(t, map[string]any{"c": octets(item), "v": 1}), verify
}

func TestProtonPasskey(t *testing.T) {
	for _, alg := range []string{"ES256", "EdDSA"} {
		t.Run(alg, func(t *testing.T) {
			content, verify := testPasskey(t, alg)
			encoded, _ := json.Marshal(octets(content))
			item := `{"id":"i","share_id":"s","content":{"title":"Pocket ID","content":{"Login":{
				"urls":["https://other.example"],"passkeys":[
					{"rp_id":"different.example","credential_id":[1]},
					{"rp_id":"id.dihei.ai","user_name":"Ada","credential_id":[255,2,3],"user_handle":[9,8],"content":` + string(encoded) + `}]}}}}`
			views, locked := 0, false
			p := newProton(func(_ context.Context, args []string, read func(io.Reader) error) error {
				var value string
				switch strings.Join(args, " ") {
				case "vault list --output json":
					value = `{"vaults":[{"share_id":"s","name":"Personal"},{"share_id":"w","name":"Work"}]}`
				case "item list --share-id=s --filter-type login --filter-state active --show-secrets --output json":
					value = `{"items":[` + item + `,` + strings.Replace(item, `"share_id":"s"`, `"share_id":"w"`, 1) + `]}`
				case "item view --output json pass://s/i":
					views++
					if locked {
						return ErrLocked
					}
					value = `{"item":` + item + `}`
				default:
					return fmt.Errorf("unexpected arguments %q", args)
				}
				return read(strings.NewReader(value))
			})
			m := NewManager(t.Context())
			m.open = func(string) (Provider, error) { return p, nil }
			set := Settings{Provider: "proton", Vaults: []string{"s"}, Passkeys: true}
			m.Use(set)
			r := browser.PasskeyRequest{Origin: "https://id.dihei.ai", RPID: "id.dihei.ai", Challenge: []byte{1, 2, 3}, Verification: "required"}
			for _, other := range []browser.PasskeyRequest{{RPID: "other.example"}, {RPID: "dihei.ai"}, {RPID: r.RPID, IDs: [][]byte{{1}}}} {
				_, err := m.UsePasskey(t.Context(), other, func(context.Context, []Passkey) (PasskeyChoice, error) {
					t.Fatal("offered wrong account")
					return PasskeyChoice{}, nil
				})
				if !errors.Is(err, ErrNoPasskey) {
					t.Fatalf("wrong RP or credential: %v", err)
				}
			}
			choose := func(_ context.Context, keys []Passkey) (PasskeyChoice, error) {
				if len(keys) != 1 || keys[0].Username != "Ada" || keys[0].Vault != "Personal" {
					t.Fatalf("choices: %+v", keys)
				}
				return PasskeyChoice{Verified: r.Verification == "required"}, nil
			}
			if _, err := m.UsePasskey(t.Context(), r, func(context.Context, []Passkey) (PasskeyChoice, error) {
				return PasskeyChoice{}, context.Canceled
			}); !errors.Is(err, context.Canceled) || views != 0 {
				t.Fatalf("canceled: %v, fetched %d times", err, views)
			}
			if _, err := m.UsePasskey(t.Context(), r, func(context.Context, []Passkey) (PasskeyChoice, error) {
				return PasskeyChoice{Index: 0}, nil
			}); !errors.Is(err, context.Canceled) || views != 0 {
				t.Fatalf("required verification skipped: %v, fetched %d times", err, views)
			}
			flags := byte(0x1d)
			if alg == "EdDSA" {
				r.Verification = "preferred"
				flags = 0x19 // no user verification for an ordinary confirmation
				r.IDs = [][]byte{{1}, {255, 2, 3}}
			}
			out, err := m.UsePasskey(t.Context(), r, choose)
			if err != nil || views != 1 {
				t.Fatalf("assertion: %v, fetched %d times", err, views)
			}
			hash := sha256.Sum256([]byte(r.RPID))
			if !bytes.Equal(out.ID, []byte{255, 2, 3}) || !bytes.Equal(out.UserHandle, []byte{9, 8}) ||
				!bytes.Equal(out.ClientDataJSON, r.ClientDataJSON()) || !bytes.Equal(out.AuthenticatorData, append(hash[:], flags, 0, 0, 0, 0)) {
				t.Fatal("wrong assertion data")
			}
			client := sha256.Sum256(out.ClientDataJSON)
			if !verify(append(out.AuthenticatorData, client[:]...), out.Signature) {
				t.Fatal("signature failed verification")
			}
			_, err = m.UsePasskey(t.Context(), r, func(context.Context, []Passkey) (PasskeyChoice, error) {
				set.Passkeys = false
				m.Use(set)
				return PasskeyChoice{Verified: r.Verification == "required"}, nil
			})
			if err == nil || views != 1 || m.PasskeysEnabled() {
				t.Fatalf("settings changed: %v, fetched %d times", err, views)
			}
			if _, err = m.UsePasskey(t.Context(), r, choose); !errors.Is(err, ErrNoPasskey) {
				t.Fatalf("disabled: %v", err)
			}
			// The CLI can lock between listing and confirmation. A previously
			// successful assertion must not leave a usable key in the index.
			set.Passkeys = true
			m.Use(set)
			out, err = m.UsePasskey(t.Context(), r, func(ctx context.Context, keys []Passkey) (PasskeyChoice, error) {
				locked = true
				return choose(ctx, keys)
			})
			if !errors.Is(err, ErrLocked) || len(out.Signature) != 0 || views != 2 || len(m.SearchLogins("").Items) != 0 {
				t.Fatalf("locked: %v, fetched %d times", err, views)
			}
		})
	}
}

func TestProtonPasskeyRejectsChangedData(t *testing.T) {
	content, _ := testPasskey(t, "ES256")
	id := string([]byte{255, 2, 3})
	for _, tt := range []struct {
		rp, id       string
		data, handle []byte
	}{
		{"other.example", id, content, nil},
		{"id.dihei.ai", "wrong", content, nil},
		{"id.dihei.ai", id, content, []byte{1}},
		{"id.dihei.ai", id, content[:len(content)-1], nil},
		{"id.dihei.ai", id, append(bytes.Clone(content), 0), nil},
		{"id.dihei.ai", id, packed(t, map[string]any{"v": 2, "c": octets(content)}), nil},
		{"id.dihei.ai", id, []byte("not a key"), nil},
	} {
		out, err := protonAssertion(browser.PasskeyRequest{RPID: tt.rp}, Passkey{id: tt.id}, tt.data, tt.handle, true)
		if err == nil || len(out.Signature) != 0 {
			t.Fatal("signed with mismatched or invalid passkey")
		}
	}
}

func TestPasskeyIndex(t *testing.T) {
	// Some items have only the encoded ID and domain in their metadata.
	key, ok := (protonPasskey{Domain: "id.dihei.ai", KeyID: "_wID", DisplayName: "Ada"}).listed()
	if !ok || key.Username != "Ada" || !key.matches(browser.PasskeyRequest{RPID: "id.dihei.ai", IDs: [][]byte{{255, 2, 3}}}) {
		t.Fatal("did not recognize the saved credential")
	}
	logins := []Login{{Passkeys: []Passkey{key}}}
	if len(index(logins, false)[0].Passkeys) != 0 || len(index(logins, true)[0].Passkeys) != 1 {
		t.Fatal("the index should retain passkeys only while enabled")
	}
}
