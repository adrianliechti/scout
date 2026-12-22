package browser

// Keys of the post-quantum and hybrid algorithms of the Modern Algorithms in
// WebCrypto draft (ML-KEM, the hybrid KEMs, ML-DSA): each is generated from a
// seed, which is its private key format, and has a public key.

import (
	"bytes"
	"crypto/mldsa"
	"crypto/rand"
	"encoding/asn1"

	"github.com/adrianliechti/scout/js"
)

// pqScheme is one algorithm; the KEMs set encaps/decaps, the signature
// algorithms sign/verify.
type pqScheme struct {
	name     string
	seedSize int
	oid      asn1.ObjectIdentifier // nil: no spki or pkcs8 format
	expand   func(seed []byte) (pub, priv []byte)
	checkPub func(pub []byte) bool
	encaps   func(pub []byte) (secret, ct []byte, ok bool)
	decaps   func(priv, ct []byte) ([]byte, bool)
	sign     func(priv, msg, ctx []byte) []byte
	verify   func(pub, sig, msg, ctx []byte) bool
}

// pqKey is the material of a key: a private key has its seed and the
// expanded private key, both kinds the public key.
type pqKey struct {
	s    *pqScheme
	seed []byte
	priv []byte
	pub  []byte
}

var pqSchemes = map[string]*pqScheme{}

func init() {
	for i, name := range []string{"ML-KEM-512", "ML-KEM-768", "ML-KEM-1024"} {
		p := mlkemSets[name]
		pqSchemes[name] = &pqScheme{
			name: name, seedSize: 64,
			oid:      asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 4, i + 1},
			expand:   p.keyGen,
			checkPub: p.checkEK,
			encaps: func(pub []byte) ([]byte, []byte, bool) {
				k, c := p.encaps(pub, nil)
				return k, c, true
			},
			decaps: func(priv, ct []byte) ([]byte, bool) {
				if len(ct) != p.ctSize {
					return nil, false
				}
				return p.decaps(priv, ct), true
			},
		}
	}
}

// fromSeed expands a seed, or returns nil if it has no key (a hybrid KEM
// seed whose group seed holds no valid scalar).
func init() {
	for i, params := range []mldsa.Parameters{mldsa.MLDSA44(), mldsa.MLDSA65(), mldsa.MLDSA87()} {
		params := params
		priv := func(seed []byte) *mldsa.PrivateKey {
			k, err := mldsa.NewPrivateKey(params, seed)
			if err != nil {
				return nil
			}
			return k
		}
		pqSchemes[params.String()] = &pqScheme{
			name: params.String(), seedSize: mldsa.PrivateKeySize,
			oid: asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 3, 17 + i},
			// The expanded private key is the seed: the library expands it.
			expand: func(seed []byte) ([]byte, []byte) {
				k := priv(seed)
				if k == nil {
					return nil, nil
				}
				return k.PublicKey().Bytes(), append([]byte(nil), seed...)
			},
			checkPub: func(pub []byte) bool {
				_, err := mldsa.NewPublicKey(params, pub)
				return err == nil
			},
			sign: func(seed, msg, ctx []byte) []byte {
				sig, err := priv(seed).Sign(nil, msg, &mldsa.Options{Context: string(ctx)})
				if err != nil {
					return nil
				}
				return sig
			},
			verify: func(pub, sig, msg, ctx []byte) bool {
				pk, err := mldsa.NewPublicKey(params, pub)
				return err == nil && mldsa.Verify(pk, msg, sig, &mldsa.Options{Context: string(ctx)}) == nil
			},
		}
	}
}

func (s *pqScheme) fromSeed(seed []byte) *pqKey {
	pub, priv := s.expand(seed)
	if pub == nil {
		return nil
	}
	return &pqKey{s: s, seed: append([]byte(nil), seed...), priv: priv, pub: pub}
}

func (k *pqKey) public() *pqKey { return &pqKey{s: k.s, pub: k.pub} }

type pqAlgID struct {
	OID    asn1.ObjectIdentifier
	Params asn1.RawValue `asn1:"optional"`
}

type pqSPKI struct {
	Alg pqAlgID
	Pub asn1.BitString
}

type pqPKCS8 struct {
	Version int
	Alg     pqAlgID
	Key     []byte
	Attrs   asn1.RawValue `asn1:"optional,tag:0"`
	Public  asn1.RawValue `asn1:"optional,tag:1"`
}

type pqBoth struct {
	Seed     []byte
	Expanded []byte
}

// pqSerialized marks a key serialized for a structured clone.
var pqSerialized = []byte("\xffPQ:")

func (c *Context) installWebCryptoPQ(set func(string, func(*js.Call) (js.Value, error)), ab func([]byte) js.Value) {
	vm := c.realm()
	opErr := func(msg string) { c.throwDOM("OperationError", msg) }
	dataErr := func(msg string) { c.throwDOM("DataError", msg) }
	arg := func(call *js.Call, i int) []byte { return wcBytes(call.Arg(i)) }
	handle := func(k *pqKey) js.Value { return toValue(vm, &wcKey{pq: k}) }
	key := func(call *js.Call, i int) *pqKey {
		k, ok := exportValue(call.Arg(i)).(*wcKey)
		if !ok || k == nil || k.pq == nil {
			c.throwDOM("InvalidAccessError", "The key is not usable for this operation.")
		}
		return k.pq
	}
	scheme := func(call *js.Call, i int) *pqScheme {
		s := pqSchemes[call.String(i)]
		if s == nil {
			c.throwDOM("NotSupportedError", "Algorithm: Unrecognized name")
		}
		return s
	}
	publicKey := func(s *pqScheme, b []byte) *pqKey {
		if !s.checkPub(b) {
			dataErr("The public key is not valid.")
		}
		return &pqKey{s: s, pub: append([]byte(nil), b...)}
	}
	seedKey := func(s *pqScheme, b []byte) *pqKey {
		k := (*pqKey)(nil)
		if len(b) == s.seedSize {
			k = s.fromSeed(b)
		}
		if k == nil {
			dataErr("The seed is not valid.")
		}
		return k
	}

	set("wcPqGenerate", func(call *js.Call) (js.Value, error) {
		s := scheme(call, 0)
		seed := make([]byte, s.seedSize)
		var k *pqKey
		for k == nil {
			_, _ = rand.Read(seed)
			k = s.fromSeed(seed)
		}
		return vm.NewArray(handle(k), handle(k.public())).Value(), nil
	})
	// (name, format, data): raw-public, raw-seed, spki or pkcs8.
	set("wcPqImport", func(call *js.Call) (js.Value, error) {
		s, data := scheme(call, 0), arg(call, 2)
		switch call.String(1) {
		case "raw-public":
			return handle(publicKey(s, data)), nil
		case "raw-seed":
			return handle(seedKey(s, data)), nil
		case "spki":
			var v pqSPKI
			rest, err := asn1.Unmarshal(data, &v)
			if err != nil || len(rest) != 0 || !v.Alg.OID.Equal(s.oid) || len(v.Alg.Params.FullBytes) != 0 || v.Pub.BitLength%8 != 0 {
				dataErr("Invalid SubjectPublicKeyInfo.")
			}
			return handle(publicKey(s, v.Pub.Bytes)), nil
		case "pkcs8":
			var v pqPKCS8
			rest, err := asn1.Unmarshal(data, &v)
			if err != nil || len(rest) != 0 || v.Version > 1 || !v.Alg.OID.Equal(s.oid) || len(v.Alg.Params.FullBytes) != 0 || len(v.Key) == 0 {
				dataErr("Invalid PrivateKeyInfo.")
			}
			var inner asn1.RawValue
			if rest, err := asn1.Unmarshal(v.Key, &inner); err != nil || len(rest) != 0 {
				dataErr("Invalid private key.")
			}
			switch {
			case inner.Class == asn1.ClassContextSpecific && inner.Tag == 0 && !inner.IsCompound:
				return handle(seedKey(s, inner.Bytes)), nil
			case inner.Class == asn1.ClassUniversal && inner.Tag == asn1.TagSequence:
				var both pqBoth
				if _, err := asn1.Unmarshal(v.Key, &both); err != nil {
					dataErr("Invalid private key.")
				}
				k := seedKey(s, both.Seed)
				if s.sign == nil && !bytes.Equal(k.priv, both.Expanded) {
					dataErr("The expanded key does not match the seed.")
				}
				return handle(k), nil
			case inner.Class == asn1.ClassUniversal && inner.Tag == asn1.TagOctetString:
				c.throwDOM("NotSupportedError", "Expanded private keys are not supported.")
			}
			dataErr("Invalid private key.")
		}
		c.throwDOM("NotSupportedError", "Unsupported key format.")
		return js.Undefined, nil
	})
	// (format, key)
	set("wcPqExport", func(call *js.Call) (js.Value, error) {
		k := key(call, 1)
		switch call.String(0) {
		case "raw-public":
			return ab(k.pub), nil
		case "raw-seed":
			return ab(k.seed), nil
		case "spki":
			der, err := asn1.Marshal(pqSPKI{Alg: pqAlgID{OID: k.s.oid}, Pub: asn1.BitString{Bytes: k.pub, BitLength: 8 * len(k.pub)}})
			if err != nil {
				opErr(err.Error())
			}
			return ab(der), nil
		case "pkcs8":
			inner, _ := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, Bytes: k.seed})
			der, err := asn1.Marshal(pqPKCS8{Alg: pqAlgID{OID: k.s.oid}, Key: inner})
			if err != nil {
				opErr(err.Error())
			}
			return ab(der), nil
		}
		c.throwDOM("NotSupportedError", "Unsupported key format.")
		return js.Undefined, nil
	})
	set("wcPqEncaps", func(call *js.Call) (js.Value, error) {
		k := key(call, 0)
		secret, ct, ok := k.s.encaps(k.pub)
		if !ok {
			opErr("Encapsulation failed.")
		}
		return vm.NewArray(ab(secret), ab(ct)).Value(), nil
	})
	set("wcPqDecaps", func(call *js.Call) (js.Value, error) {
		k := key(call, 0)
		secret, ok := k.s.decaps(k.priv, arg(call, 1))
		if !ok {
			opErr("Decapsulation failed.")
		}
		return ab(secret), nil
	})
	// (key, data, context)
	set("wcPqSign", func(call *js.Call) (js.Value, error) {
		k := key(call, 0)
		sig := k.s.sign(k.priv, arg(call, 1), arg(call, 2))
		if sig == nil {
			opErr("Signing failed.")
		}
		return ab(sig), nil
	})
	// (key, signature, data, context)
	set("wcPqVerify", func(call *js.Call) (js.Value, error) {
		k := key(call, 0)
		return js.Bool(k.s.verify(k.pub, arg(call, 1), arg(call, 2), arg(call, 3))), nil
	})
}

// pqSerialize and pqDeserialize carry a key across a structured clone.
func pqSerialize(k *pqKey) []byte {
	b := append(append([]byte(nil), pqSerialized...), k.s.name...)
	b = append(b, 0)
	if k.seed != nil {
		return append(b, k.seed...)
	}
	return append(b, k.pub...)
}

func pqDeserialize(private bool, b []byte) *pqKey {
	if !bytes.HasPrefix(b, pqSerialized) {
		return nil
	}
	b = b[len(pqSerialized):]
	i := bytes.IndexByte(b, 0)
	if i < 0 {
		return nil
	}
	s := pqSchemes[string(b[:i])]
	if s == nil {
		return nil
	}
	if private {
		if len(b[i+1:]) != s.seedSize {
			return nil
		}
		return s.fromSeed(b[i+1:])
	}
	if !s.checkPub(b[i+1:]) {
		return nil
	}
	return &pqKey{s: s, pub: append([]byte(nil), b[i+1:]...)}
}
