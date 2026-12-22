package browser

// Web Crypto natives (N.wc*): the primitives behind webcrypto.js. The JS side
// does the WebIDL conversions, algorithm normalization, usage and key-type
// checks; these functions only do the cryptography and parse or serialize
// key material, throwing OperationError or DataError when that fails.
//
// Secret keys stay bytes in JS. Asymmetric keys are a *wcKey, which JS holds
// as an opaque value and passes back.

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash"
	"math/big"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// wcKey is the material of an asymmetric CryptoKey: one of the fields is set.
type wcKey struct {
	rsaPriv *rsa.PrivateKey
	rsaPub  *rsa.PublicKey
	ecPriv  *ecdsa.PrivateKey
	ecPub   *ecdsa.PublicKey
	edPriv  ed25519.PrivateKey
	edPub   ed25519.PublicKey
	xPriv   *ecdh.PrivateKey
	xPub    *ecdh.PublicKey
	pq      *pqKey
	c448    *c448Key
}

func (k *wcKey) public() any {
	switch {
	case k.rsaPub != nil:
		return k.rsaPub
	case k.ecPub != nil:
		return k.ecPub
	case k.edPub != nil:
		return k.edPub
	case k.xPub != nil:
		return k.xPub
	}
	return nil
}

func (k *wcKey) private() any {
	switch {
	case k.rsaPriv != nil:
		return k.rsaPriv
	case k.ecPriv != nil:
		return k.ecPriv
	case k.edPriv != nil:
		return k.edPriv
	case k.xPriv != nil:
		return k.xPriv
	}
	return nil
}

func (k *wcKey) rsaPublic() *rsa.PublicKey {
	if k.rsaPriv != nil {
		return &k.rsaPriv.PublicKey
	}
	return k.rsaPub
}

func wcHashFunc(name string) func() hash.Hash {
	switch name {
	case "SHA-1":
		return sha1.New
	case "SHA-256":
		return sha256.New
	case "SHA-384":
		return sha512.New384
	case "SHA-512":
		return sha512.New
	}
	return nil
}

// DER DigestInfo prefixes of EMSA-PKCS1-v1_5 (RFC 8017, section 9.2).
var wcDigestInfo = map[string][]byte{
	"SHA-1":   {0x30, 0x21, 0x30, 0x09, 0x06, 0x05, 0x2b, 0x0e, 0x03, 0x02, 0x1a, 0x05, 0x00, 0x04, 0x14},
	"SHA-256": {0x30, 0x31, 0x30, 0x0d, 0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x02, 0x01, 0x05, 0x00, 0x04, 0x20},
	"SHA-384": {0x30, 0x41, 0x30, 0x0d, 0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x02, 0x02, 0x05, 0x00, 0x04, 0x30},
	"SHA-512": {0x30, 0x51, 0x30, 0x0d, 0x06, 0x09, 0x60, 0x86, 0x48, 0x01, 0x65, 0x03, 0x04, 0x02, 0x03, 0x05, 0x00, 0x04, 0x40},
}

func wcCurve(name string) elliptic.Curve {
	switch name {
	case "P-256":
		return elliptic.P256()
	case "P-384":
		return elliptic.P384()
	case "P-521":
		return elliptic.P521()
	}
	return nil
}

func wcCurveSize(c elliptic.Curve) int { return (c.Params().BitSize + 7) / 8 }

func wcBytes(v js.Value) []byte {
	if isNullish(v) {
		return nil
	}
	return bytesOf(v)
}

func wcB64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

func wcB64Enc(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// derSingle reports whether der is exactly one DER SEQUENCE, with nothing
// after it.
func wcDerSingle(der []byte) bool {
	var rv asn1.RawValue
	rest, err := asn1.Unmarshal(der, &rv)
	return err == nil && len(rest) == 0 && rv.Class == asn1.ClassUniversal && rv.Tag == asn1.TagSequence && rv.IsCompound
}

// Small-order Ed25519 points (and non-canonical encodings of them), compared
// with the sign bit cleared.
var wcEdSmallOrder = func() [][]byte {
	hexes := []string{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0100000000000000000000000000000000000000000000000000000000000000",
		"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
		"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	}
	out := make([][]byte, len(hexes))
	for i, h := range hexes {
		b := make([]byte, 32)
		for j := 0; j < 32; j++ {
			b[j] = wcHexByte(h[2*j])<<4 | wcHexByte(h[2*j+1])
		}
		out[i] = b
	}
	return out
}()

func wcHexByte(c byte) byte {
	if c >= 'a' {
		return c - 'a' + 10
	}
	return c - '0'
}

func wcIsSmallOrder(p []byte) bool {
	if len(p) != 32 {
		return true
	}
	q := append([]byte(nil), p...)
	q[31] &= 0x7f
	for _, s := range wcEdSmallOrder {
		if bytes.Equal(q, s) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// AES

// wcCTR encrypts data in CTR mode where only the rightmost length bits of
// the counter block increment (and wrap), as WebCrypto's AES-CTR asks.
func wcCTR(block cipher.Block, ctr []byte, length int, data []byte) ([]byte, bool) {
	out := make([]byte, len(data))
	if len(data) == 0 {
		return out, true
	}
	nblocks := big.NewInt(int64((len(data) + 15) / 16))
	space := new(big.Int).Lsh(big.NewInt(1), uint(length))
	if nblocks.Cmp(space) > 0 {
		return nil, false
	}
	cv := new(big.Int).SetBytes(ctr)
	low := new(big.Int).Mod(cv, space)
	left := new(big.Int).Sub(space, low)
	iv := append([]byte(nil), ctr...)
	if nblocks.Cmp(left) <= 0 {
		cipher.NewCTR(block, iv).XORKeyStream(out, data)
		return out, true
	}
	first := int(left.Int64()) * 16
	cipher.NewCTR(block, iv).XORKeyStream(out[:first], data[:first])
	base := new(big.Int).Sub(cv, low).FillBytes(make([]byte, 16))
	cipher.NewCTR(block, base).XORKeyStream(out[first:], data[first:])
	return out, true
}

var wcKWIV = []byte{0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6, 0xa6}

// RFC 3394 key wrap.
func wcKeyWrap(block cipher.Block, p []byte) []byte {
	n := len(p) / 8
	a := append([]byte(nil), wcKWIV...)
	r := append([]byte(nil), p...)
	b := make([]byte, 16)
	for j := 0; j < 6; j++ {
		for i := 0; i < n; i++ {
			copy(b[:8], a)
			copy(b[8:], r[i*8:i*8+8])
			block.Encrypt(b, b)
			binary.BigEndian.PutUint64(a, binary.BigEndian.Uint64(b[:8])^uint64(n*j+i+1))
			copy(r[i*8:], b[8:])
		}
	}
	return append(a, r...)
}

func wcKeyUnwrap(block cipher.Block, c []byte) ([]byte, bool) {
	n := len(c)/8 - 1
	a := append([]byte(nil), c[:8]...)
	r := append([]byte(nil), c[8:]...)
	b := make([]byte, 16)
	for j := 5; j >= 0; j-- {
		for i := n - 1; i >= 0; i-- {
			binary.BigEndian.PutUint64(b[:8], binary.BigEndian.Uint64(a)^uint64(n*j+i+1))
			copy(b[8:], r[i*8:i*8+8])
			block.Decrypt(b, b)
			copy(a, b[:8])
			copy(r[i*8:], b[8:])
		}
	}
	if subtle.ConstantTimeCompare(a, wcKWIV) != 1 {
		return nil, false
	}
	return r, true
}

// ---------------------------------------------------------------------------
// RSA

// wcRsaGenerate makes a key Go's rsa.GenerateKey won't: one smaller than
// 1024 bits or with an exponent other than 65537.
func wcRsaGenerate(bits, e int) (*rsa.PrivateKey, error) {
	E := big.NewInt(int64(e))
	one := big.NewInt(1)
	// A prime p with gcd(e, p-1) = 1.
	prime := func(size int) (*big.Int, error) {
		for {
			p, err := rand.Prime(rand.Reader, size)
			if err != nil {
				return nil, err
			}
			if new(big.Int).GCD(nil, nil, E, new(big.Int).Sub(p, one)).Cmp(one) == 0 {
				return p, nil
			}
		}
	}
	for i := 0; i < 1000; i++ {
		p, err := prime((bits + 1) / 2)
		if err != nil {
			return nil, err
		}
		q, err := prime(bits / 2)
		if err != nil {
			return nil, err
		}
		if p.Cmp(q) == 0 {
			continue
		}
		n := new(big.Int).Mul(p, q)
		if n.BitLen() != bits {
			continue
		}
		phi := new(big.Int).Mul(new(big.Int).Sub(p, one), new(big.Int).Sub(q, one))
		d := new(big.Int).ModInverse(E, phi)
		if d == nil {
			continue
		}
		if p.Cmp(q) < 0 {
			p, q = q, p
		}
		k := &rsa.PrivateKey{PublicKey: rsa.PublicKey{N: n, E: e}, D: d, Primes: []*big.Int{p, q}}
		k.Precompute()
		return k, nil
	}
	return nil, errors.New("rsa: key generation failed")
}

// wcRsaCRT returns d mod (p-1), d mod (q-1) and q^-1 mod p.
func wcRsaCRT(k *rsa.PrivateKey) (dp, dq, qi *big.Int) {
	one := big.NewInt(1)
	p, q := k.Primes[0], k.Primes[1]
	dp = new(big.Int).Mod(k.D, new(big.Int).Sub(p, one))
	dq = new(big.Int).Mod(k.D, new(big.Int).Sub(q, one))
	qi = new(big.Int).ModInverse(q, p)
	return
}

// wcRsaPublicOp is RSAVP1 on a signature of exactly the modulus size.
func wcRsaPublicOp(pub *rsa.PublicKey, s []byte) ([]byte, bool) {
	k := (pub.N.BitLen() + 7) / 8
	if len(s) != k {
		return nil, false
	}
	x := new(big.Int).SetBytes(s)
	if x.Cmp(pub.N) >= 0 {
		return nil, false
	}
	m := new(big.Int).Exp(x, big.NewInt(int64(pub.E)), pub.N)
	return m.FillBytes(make([]byte, k)), true
}

// wcRsaPrivateOp is RSASP1, with the CRT when the key has two primes.
func wcRsaPrivateOp(priv *rsa.PrivateKey, em []byte) []byte {
	k := (priv.N.BitLen() + 7) / 8
	m := new(big.Int).SetBytes(em)
	var s *big.Int
	if len(priv.Primes) == 2 {
		dp, dq, qi := wcRsaCRT(priv)
		if qi != nil {
			p, q := priv.Primes[0], priv.Primes[1]
			m1 := new(big.Int).Exp(m, dp, p)
			m2 := new(big.Int).Exp(m, dq, q)
			h := new(big.Int).Sub(m1, m2)
			h.Mul(h, qi)
			h.Mod(h, p)
			s = h.Mul(h, q)
			s.Add(s, m2)
		}
	}
	if s == nil || new(big.Int).Exp(s, big.NewInt(int64(priv.E)), priv.N).Cmp(m) != 0 {
		s = new(big.Int).Exp(m, priv.D, priv.N)
	}
	return s.FillBytes(make([]byte, k))
}

func wcPkcs1Encode(hashName string, digest []byte, k int) ([]byte, bool) {
	prefix := wcDigestInfo[hashName]
	tLen := len(prefix) + len(digest)
	if k < tLen+11 {
		return nil, false
	}
	em := make([]byte, k)
	em[1] = 1
	for i := 2; i < k-tLen-1; i++ {
		em[i] = 0xff
	}
	copy(em[k-tLen:], prefix)
	copy(em[k-len(digest):], digest)
	return em, true
}

func wcMGF1(h func() hash.Hash, seed []byte, n int) []byte {
	out := make([]byte, 0, n+64)
	var c [4]byte
	for i := uint32(0); len(out) < n; i++ {
		binary.BigEndian.PutUint32(c[:], i)
		hh := h()
		hh.Write(seed)
		hh.Write(c[:])
		out = hh.Sum(out)
	}
	return out[:n]
}

func wcPssHash(h func() hash.Hash, mHash, salt []byte) []byte {
	hh := h()
	hh.Write(make([]byte, 8))
	hh.Write(mHash)
	hh.Write(salt)
	return hh.Sum(nil)
}

// EMSA-PSS-ENCODE (RFC 8017, section 9.1.1).
func wcPssEncode(h func() hash.Hash, mHash, salt []byte, emBits int) ([]byte, bool) {
	hLen, sLen := len(mHash), len(salt)
	emLen := (emBits + 7) / 8
	if emLen < hLen+sLen+2 {
		return nil, false
	}
	H := wcPssHash(h, mHash, salt)
	db := make([]byte, emLen-hLen-1)
	db[emLen-sLen-hLen-2] = 1
	copy(db[emLen-sLen-hLen-1:], salt)
	subtle.XORBytes(db, db, wcMGF1(h, H, len(db)))
	db[0] &= byte(0xff) >> uint(8*emLen-emBits)
	em := append(db, H...)
	return append(em, 0xbc), true
}

// EMSA-PSS-VERIFY (RFC 8017, section 9.1.2), for a salt of exactly sLen.
func wcPssVerify(h func() hash.Hash, mHash, em []byte, emBits, sLen int) bool {
	hLen := len(mHash)
	emLen := (emBits + 7) / 8
	if len(em) != emLen || sLen < 0 || emLen < hLen+sLen+2 || em[emLen-1] != 0xbc {
		return false
	}
	mask := byte(0xff) >> uint(8*emLen-emBits)
	db := append([]byte(nil), em[:emLen-hLen-1]...)
	H := em[emLen-hLen-1 : emLen-1]
	if db[0]&^mask != 0 {
		return false
	}
	subtle.XORBytes(db, db, wcMGF1(h, H, len(db)))
	db[0] &= mask
	ps := emLen - hLen - sLen - 2
	for i := 0; i < ps; i++ {
		if db[i] != 0 {
			return false
		}
	}
	if db[ps] != 1 {
		return false
	}
	return subtle.ConstantTimeCompare(wcPssHash(h, mHash, db[len(db)-sLen:]), H) == 1
}

type wcAlgID struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue
}

type wcPkcs1Key struct {
	Version                     int
	N, E, D, P, Q, Dp, Dq, Qinv *big.Int
}

type wcPkcs8Key struct {
	Version int
	Algo    wcAlgID
	Key     []byte
}

func wcRsaPkcs8(k *rsa.PrivateKey) ([]byte, error) {
	if len(k.Primes) != 2 {
		return nil, errors.New("multi-prime RSA")
	}
	dp, dq, qi := wcRsaCRT(k)
	inner, err := asn1.Marshal(wcPkcs1Key{N: k.N, E: big.NewInt(int64(k.E)), D: k.D, P: k.Primes[0], Q: k.Primes[1], Dp: dp, Dq: dq, Qinv: qi})
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(wcPkcs8Key{
		Algo: wcAlgID{Algorithm: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}, Parameters: asn1.NullRawValue},
		Key:  inner,
	})
}

// wcParseRsaPkcs8 reads back what wcRsaPkcs8 wrote, without the key-size
// checks of x509 (a structured clone keeps any key it was given).
func wcParseRsaPkcs8(der []byte) *rsa.PrivateKey {
	var outer wcPkcs8Key
	if rest, err := asn1.Unmarshal(der, &outer); err != nil || len(rest) != 0 ||
		!outer.Algo.Algorithm.Equal(asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}) {
		return nil
	}
	var in wcPkcs1Key
	if rest, err := asn1.Unmarshal(outer.Key, &in); err != nil || len(rest) != 0 || !in.E.IsInt64() {
		return nil
	}
	k := &rsa.PrivateKey{PublicKey: rsa.PublicKey{N: in.N, E: int(in.E.Int64())}, D: in.D, Primes: []*big.Int{in.P, in.Q}}
	k.Precompute()
	return k
}

// ---------------------------------------------------------------------------
// Key import

func wcFromPublic(pub any, kind, curve string) *wcKey {
	switch p := pub.(type) {
	case *rsa.PublicKey:
		if kind == "RSA" {
			return &wcKey{rsaPub: p}
		}
	case *ecdsa.PublicKey:
		if kind == "EC" && p.Curve.Params().Name == curve {
			return &wcKey{ecPub: p}
		}
	case ed25519.PublicKey:
		if kind == "Ed25519" && len(p) == ed25519.PublicKeySize {
			return &wcKey{edPub: p}
		}
	case *ecdh.PublicKey:
		if kind == "X25519" && p.Curve() == ecdh.X25519() {
			return &wcKey{xPub: p}
		}
	}
	return nil
}

func wcFromPrivate(priv any, kind, curve string) *wcKey {
	switch p := priv.(type) {
	case *rsa.PrivateKey:
		if kind == "RSA" && len(p.Primes) == 2 {
			return &wcKey{rsaPriv: p}
		}
	case *ecdsa.PrivateKey:
		if kind == "EC" && p.Curve.Params().Name == curve {
			return &wcKey{ecPriv: p}
		}
	case ed25519.PrivateKey:
		if kind == "Ed25519" && len(p) == ed25519.PrivateKeySize {
			return &wcKey{edPriv: p}
		}
	case *ecdh.PrivateKey:
		if kind == "X25519" && p.Curve() == ecdh.X25519() {
			return &wcKey{xPriv: p}
		}
	}
	return nil
}

func wcEcPoint(cv elliptic.Curve, data []byte) (*ecdsa.PublicKey, bool) {
	size := wcCurveSize(cv)
	raw := data
	switch {
	case len(data) == 1+2*size && data[0] == 4:
	case len(data) == 1+size && (data[0] == 2 || data[0] == 3):
		x, y := elliptic.UnmarshalCompressed(cv, data)
		if x == nil {
			return nil, false
		}
		raw = make([]byte, 1+2*size)
		raw[0] = 4
		x.FillBytes(raw[1 : 1+size])
		y.FillBytes(raw[1+size:])
	default:
		return nil, false
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(cv, raw)
	if err != nil {
		return nil, false
	}
	return pub, true
}

// ---------------------------------------------------------------------------
// Natives

func (c *Context) installWebCrypto(n *js.Object) {
	vm := c.realm()
	set := func(name string, fn func(*js.Call) (js.Value, error)) { _ = n.Set(name, newFn(vm, "", fn)) }
	ab := func(b []byte) js.Value {
		if b == nil {
			b = []byte{}
		}
		return vm.NewArrayBuffer(b).Value()
	}
	handle := func(k *wcKey) js.Value { return toValue(vm, k) }
	opErr := func(msg string) { c.throwDOM("OperationError", msg) }
	dataErr := func(msg string) { c.throwDOM("DataError", msg) }
	arg := func(call *js.Call, i int) []byte { return wcBytes(call.Arg(i)) }
	key := func(call *js.Call, i int) *wcKey {
		k, ok := exportValue(call.Arg(i)).(*wcKey)
		if !ok || k == nil {
			c.throwDOM("InvalidAccessError", "The key is not usable for this operation.")
		}
		return k
	}
	hashOf := func(call *js.Call, i int) func() hash.Hash {
		h := wcHashFunc(call.String(i))
		if h == nil {
			c.throwDOM("NotSupportedError", "Algorithm: Unrecognized name")
		}
		return h
	}
	digest := func(h func() hash.Hash, data []byte) []byte {
		hh := h()
		hh.Write(data)
		return hh.Sum(nil)
	}
	aesBlock := func(k []byte) cipher.Block {
		b, err := aes.NewCipher(k)
		if err != nil {
			opErr("Invalid AES key length.")
		}
		return b
	}
	b64 := func(v js.Value, size int, minimal bool) []byte {
		if isNullish(v) {
			dataErr("The JWK is missing a required member.")
		}
		b, err := wcB64(toStr(v))
		if err != nil || len(b) == 0 || (size > 0 && len(b) != size) || (minimal && b[0] == 0) {
			dataErr("The JWK member is not a valid base64url-encoded value.")
		}
		return b
	}

	set("wcRandom", func(call *js.Call) (js.Value, error) {
		b := make([]byte, int(toInt(call.Arg(0))))
		_, _ = rand.Read(b)
		return ab(b), nil
	})
	set("wcDigest", func(call *js.Call) (js.Value, error) {
		if d := wcSha3(call.String(0), arg(call, 1)); d != nil {
			return ab(d), nil
		}
		return ab(digest(hashOf(call, 0), arg(call, 1))), nil
	})
	c.installWebCryptoModern(set, ab)
	c.installWebCryptoPQ(set, ab)
	set("wcB64Decode", func(call *js.Call) (js.Value, error) {
		b, err := wcB64(call.String(0))
		if err != nil {
			return js.Null, nil
		}
		return ab(b), nil
	})
	set("wcB64Encode", func(call *js.Call) (js.Value, error) {
		return js.Str(wcB64Enc(arg(call, 0))), nil
	})

	// HMAC (hash, key, data) / (hash, key, signature, data)
	set("wcHmac", func(call *js.Call) (js.Value, error) {
		m := hmac.New(hashOf(call, 0), arg(call, 1))
		m.Write(arg(call, 2))
		return ab(m.Sum(nil)), nil
	})
	set("wcHmacVerify", func(call *js.Call) (js.Value, error) {
		m := hmac.New(hashOf(call, 0), arg(call, 1))
		m.Write(arg(call, 3))
		return js.Bool(hmac.Equal(m.Sum(nil), arg(call, 2))), nil
	})

	// AES-CBC (encrypt, key, iv, data)
	set("wcAesCbc", func(call *js.Call) (js.Value, error) {
		block := aesBlock(arg(call, 1))
		iv, data := arg(call, 2), arg(call, 3)
		if len(iv) != 16 {
			opErr("The AES-CBC iv must be 16 bytes.")
		}
		if call.Bool(0) {
			pad := 16 - len(data)%16
			buf := make([]byte, len(data)+pad)
			copy(buf, data)
			for i := len(data); i < len(buf); i++ {
				buf[i] = byte(pad)
			}
			cipher.NewCBCEncrypter(block, iv).CryptBlocks(buf, buf)
			return ab(buf), nil
		}
		if len(data) == 0 || len(data)%16 != 0 {
			opErr("The AES-CBC ciphertext is not a whole number of blocks.")
		}
		out := make([]byte, len(data))
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
		pad := int(out[len(out)-1])
		if pad == 0 || pad > 16 {
			opErr("The AES-CBC padding is invalid.")
		}
		for _, b := range out[len(out)-pad:] {
			if int(b) != pad {
				opErr("The AES-CBC padding is invalid.")
			}
		}
		return ab(out[:len(out)-pad]), nil
	})
	// AES-CTR (key, counter, length, data)
	set("wcAesCtr", func(call *js.Call) (js.Value, error) {
		block := aesBlock(arg(call, 0))
		ctr, length, data := arg(call, 1), int(toInt(call.Arg(2))), arg(call, 3)
		if len(ctr) != 16 {
			opErr("The AES-CTR counter must be 16 bytes.")
		}
		if length < 1 || length > 128 {
			opErr("The AES-CTR length must be between 1 and 128.")
		}
		out, ok := wcCTR(block, ctr, length, data)
		if !ok {
			opErr("The data is too long for the AES-CTR counter.")
		}
		return ab(out), nil
	})
	// AES-GCM (encrypt, key, iv, additionalData, tagLength, data)
	set("wcAesGcm", func(call *js.Call) (js.Value, error) {
		block := aesBlock(arg(call, 1))
		iv, aad, tl, data := arg(call, 2), arg(call, 3), int(toInt(call.Arg(4)))/8, arg(call, 5)
		if len(iv) == 0 {
			opErr("The AES-GCM iv must not be empty.")
		}
		g, err := cipher.NewGCMWithNonceSize(block, len(iv))
		if err != nil {
			opErr(err.Error())
		}
		if call.Bool(0) {
			sealed := g.Seal(nil, iv, data, aad)
			return ab(sealed[:len(data)+tl]), nil
		}
		if len(data) < tl {
			opErr("The AES-GCM ciphertext is shorter than its tag.")
		}
		if tl == g.Overhead() {
			pt, err := g.Open(nil, iv, data, aad)
			if err != nil {
				opErr("The AES-GCM tag does not match.")
			}
			return ab(pt), nil
		}
		// A truncated tag: decrypt with the keystream, then check the
		// leftmost bits of the recomputed tag.
		ct, tag := data[:len(data)-tl], data[len(data)-tl:]
		ks := g.Seal(nil, iv, make([]byte, len(ct)), aad)[:len(ct)]
		pt := make([]byte, len(ct))
		subtle.XORBytes(pt, ct, ks)
		full := g.Seal(nil, iv, pt, aad)[len(pt):]
		if subtle.ConstantTimeCompare(full[:tl], tag) != 1 {
			opErr("The AES-GCM tag does not match.")
		}
		return ab(pt), nil
	})
	// AES-KW (wrap, key, data)
	set("wcAesKw", func(call *js.Call) (js.Value, error) {
		block := aesBlock(arg(call, 1))
		data := arg(call, 2)
		if call.Bool(0) {
			if len(data) < 16 || len(data)%8 != 0 {
				opErr("AES-KW wraps a multiple of 8 bytes, at least 16.")
			}
			return ab(wcKeyWrap(block, data)), nil
		}
		if len(data) < 24 || len(data)%8 != 0 {
			opErr("The AES-KW wrapped key is not a valid length.")
		}
		out, ok := wcKeyUnwrap(block, data)
		if !ok {
			opErr("The AES-KW integrity check failed.")
		}
		return ab(out), nil
	})

	// PBKDF2 (hash, password, salt, iterations, bytes); HKDF (hash, key, salt, info, bytes)
	set("wcPbkdf2", func(call *js.Call) (js.Value, error) {
		h := hashOf(call, 0)
		size := int(toInt(call.Arg(4)))
		if size == 0 {
			return ab(nil), nil
		}
		out, err := pbkdf2.Key(h, string(arg(call, 1)), arg(call, 2), int(toInt(call.Arg(3))), size)
		if err != nil {
			opErr(err.Error())
		}
		return ab(out), nil
	})
	set("wcHkdf", func(call *js.Call) (js.Value, error) {
		h := hashOf(call, 0)
		size := int(toInt(call.Arg(4)))
		if size == 0 {
			return ab(nil), nil
		}
		out, err := hkdf.Key(h, arg(call, 1), arg(call, 2), string(arg(call, 3)), size)
		if err != nil {
			opErr(err.Error())
		}
		return ab(out), nil
	})

	// RSA
	set("wcRsaGenerate", func(call *js.Call) (js.Value, error) {
		bits := int(toInt(call.Arg(0)))
		e := new(big.Int).SetBytes(arg(call, 1))
		if bits < 256 || bits > 4096 || bits%8 != 0 {
			opErr("The RSA modulus length must be a multiple of 8 between 256 and 4096.")
		}
		if !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 || e.Bit(0) == 0 {
			opErr("The RSA public exponent is not supported.")
		}
		var k *rsa.PrivateKey
		var err error
		if e.Int64() == 65537 && bits >= 1024 {
			k, err = rsa.GenerateKey(rand.Reader, bits)
		} else {
			k, err = wcRsaGenerate(bits, int(e.Int64()))
		}
		if err != nil {
			opErr(err.Error())
		}
		return vm.NewArray(handle(&wcKey{rsaPriv: k}), handle(&wcKey{rsaPub: &k.PublicKey})).Value(), nil
	})
	// The public half of a private key.
	set("wcPublicOf", func(call *js.Call) (js.Value, error) {
		k := key(call, 0)
		switch {
		case k.pq != nil && k.pq.seed != nil:
			return handle(&wcKey{pq: k.pq.public()}), nil
		case k.c448 != nil && k.c448.priv != nil:
			return handle(&wcKey{c448: k.c448.public()}), nil
		case k.rsaPriv != nil:
			return handle(&wcKey{rsaPub: &k.rsaPriv.PublicKey}), nil
		case k.ecPriv != nil:
			return handle(&wcKey{ecPub: &k.ecPriv.PublicKey}), nil
		case k.edPriv != nil:
			return handle(&wcKey{edPub: k.edPriv.Public().(ed25519.PublicKey)}), nil
		case k.xPriv != nil:
			return handle(&wcKey{xPub: k.xPriv.PublicKey()}), nil
		}
		opErr("The key has no public half.")
		return js.Undefined, nil
	})
	set("wcRsaInfo", func(call *js.Call) (js.Value, error) {
		pub := key(call, 0).rsaPublic()
		if pub == nil {
			return js.Undefined, js.TypeError("not an RSA key")
		}
		return vm.NewArray(js.Int(int64(pub.N.BitLen())), ab(big.NewInt(int64(pub.E)).Bytes())).Value(), nil
	})
	// (hash, key, data) / (hash, key, signature, data)
	set("wcRsaPkcs1Sign", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		h, k := hashOf(call, 0), key(call, 1)
		if k.rsaPriv == nil {
			return js.Undefined, js.DOMException("InvalidAccessError", "The key is not a private key.")
		}
		em, ok := wcPkcs1Encode(name, digest(h, arg(call, 2)), (k.rsaPriv.N.BitLen()+7)/8)
		if !ok {
			opErr("The RSA modulus is too short for this hash.")
		}
		return ab(wcRsaPrivateOp(k.rsaPriv, em)), nil
	})
	set("wcRsaPkcs1Verify", func(call *js.Call) (js.Value, error) {
		name := call.String(0)
		h, k := hashOf(call, 0), key(call, 1)
		pub := k.rsaPublic()
		m, ok := wcRsaPublicOp(pub, arg(call, 2))
		if !ok {
			return js.Bool(false), nil
		}
		em, ok := wcPkcs1Encode(name, digest(h, arg(call, 3)), len(m))
		return js.Bool(ok && subtle.ConstantTimeCompare(em, m) == 1), nil
	})
	// (hash, key, saltLength, data) / (hash, key, saltLength, signature, data)
	set("wcRsaPssSign", func(call *js.Call) (js.Value, error) {
		h, k := hashOf(call, 0), key(call, 1)
		if k.rsaPriv == nil {
			return js.Undefined, js.DOMException("InvalidAccessError", "The key is not a private key.")
		}
		sLen := toInt(call.Arg(2))
		modBits := k.rsaPriv.N.BitLen()
		if sLen < 0 || sLen > int64(modBits) {
			opErr("The salt is too long for this key.")
		}
		salt := make([]byte, sLen)
		_, _ = rand.Read(salt)
		em, ok := wcPssEncode(h, digest(h, arg(call, 3)), salt, modBits-1)
		if !ok {
			opErr("The salt is too long for this key.")
		}
		return ab(wcRsaPrivateOp(k.rsaPriv, em)), nil
	})
	set("wcRsaPssVerify", func(call *js.Call) (js.Value, error) {
		h, k := hashOf(call, 0), key(call, 1)
		pub := k.rsaPublic()
		sLen := toInt(call.Arg(2))
		m, ok := wcRsaPublicOp(pub, arg(call, 3))
		if !ok || sLen < 0 || sLen > int64(len(m))*8 {
			return js.Bool(false), nil
		}
		emBits := pub.N.BitLen() - 1
		emLen := (emBits + 7) / 8
		for _, b := range m[:len(m)-emLen] {
			if b != 0 {
				return js.Bool(false), nil
			}
		}
		return js.Bool(wcPssVerify(h, digest(h, arg(call, 4)), m[len(m)-emLen:], emBits, int(sLen))), nil
	})
	// (encrypt, hash, key, label, data)
	set("wcRsaOaep", func(call *js.Call) (js.Value, error) {
		h, k, label, data := hashOf(call, 1), key(call, 2), arg(call, 3), arg(call, 4)
		var out []byte
		var err error
		if call.Bool(0) {
			out, err = rsa.EncryptOAEP(h(), rand.Reader, k.rsaPublic(), data, label)
		} else {
			if k.rsaPriv == nil {
				return js.Undefined, js.DOMException("InvalidAccessError", "The key is not a private key.")
			}
			out, err = rsa.DecryptOAEP(h(), rand.Reader, k.rsaPriv, data, label)
		}
		if err != nil {
			opErr(err.Error())
		}
		return ab(out), nil
	})

	// EC (ECDSA and ECDH)
	set("wcEcGenerate", func(call *js.Call) (js.Value, error) {
		cv := wcCurve(call.String(0))
		if cv == nil {
			return js.Undefined, js.DOMException("NotSupportedError", "Unsupported named curve.")
		}
		k, err := ecdsa.GenerateKey(cv, rand.Reader)
		if err != nil {
			opErr(err.Error())
		}
		return vm.NewArray(handle(&wcKey{ecPriv: k}), handle(&wcKey{ecPub: &k.PublicKey})).Value(), nil
	})
	// (hash, key, data) / (hash, key, signature, data)
	set("wcEcSign", func(call *js.Call) (js.Value, error) {
		h, k := hashOf(call, 0), key(call, 1)
		if k.ecPriv == nil {
			return js.Undefined, js.DOMException("InvalidAccessError", "The key is not a private key.")
		}
		r, s, err := ecdsa.Sign(rand.Reader, k.ecPriv, digest(h, arg(call, 2)))
		if err != nil {
			opErr(err.Error())
		}
		size := wcCurveSize(k.ecPriv.Curve)
		out := make([]byte, 2*size)
		r.FillBytes(out[:size])
		s.FillBytes(out[size:])
		return ab(out), nil
	})
	set("wcEcVerify", func(call *js.Call) (js.Value, error) {
		h, k := hashOf(call, 0), key(call, 1)
		if k.ecPub == nil {
			return js.Undefined, js.DOMException("InvalidAccessError", "The key is not a public key.")
		}
		sig := arg(call, 2)
		size := wcCurveSize(k.ecPub.Curve)
		if len(sig) != 2*size {
			return js.Bool(false), nil
		}
		r := new(big.Int).SetBytes(sig[:size])
		s := new(big.Int).SetBytes(sig[size:])
		return js.Bool(ecdsa.Verify(k.ecPub, digest(h, arg(call, 3)), r, s)), nil
	})
	// (privateKey, publicKey) -> the whole shared secret (ECDH or X25519)
	set("wcDerive", func(call *js.Call) (js.Value, error) {
		a, b := key(call, 0), key(call, 1)
		var out []byte
		var err error
		switch {
		case a.ecPriv != nil && b.ecPub != nil:
			var p *ecdh.PrivateKey
			var q *ecdh.PublicKey
			if p, err = a.ecPriv.ECDH(); err == nil {
				if q, err = b.ecPub.ECDH(); err == nil {
					out, err = p.ECDH(q)
				}
			}
		case a.xPriv != nil && b.xPub != nil:
			out, err = a.xPriv.ECDH(b.xPub)
		case a.c448 != nil && a.c448.priv != nil && !a.c448.ed && b.c448 != nil && !b.c448.ed:
			out = x448(a.c448.priv, b.c448.pub)
			if subtle.ConstantTimeCompare(out, make([]byte, len(out))) == 1 {
				opErr("The shared secret is zero.")
			}
		default:
			return js.Undefined, js.DOMException("InvalidAccessError", "The keys don't agree on an algorithm.")
		}
		if err != nil {
			opErr(err.Error())
		}
		return ab(out), nil
	})

	// Ed25519 and X25519
	set("wcEdGenerate", func(call *js.Call) (js.Value, error) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			opErr(err.Error())
		}
		return vm.NewArray(handle(&wcKey{edPriv: priv}), handle(&wcKey{edPub: pub})).Value(), nil
	})
	set("wcEdSign", func(call *js.Call) (js.Value, error) {
		k := key(call, 0)
		if k.c448 != nil && k.c448.ed && k.c448.priv != nil {
			return ab(ed448Sign(k.c448.priv, arg(call, 1), arg(call, 2))), nil
		}
		if k.edPriv == nil {
			return js.Undefined, js.DOMException("InvalidAccessError", "The key is not a private key.")
		}
		return ab(ed25519.Sign(k.edPriv, arg(call, 1))), nil
	})
	set("wcEdVerify", func(call *js.Call) (js.Value, error) {
		k := key(call, 0)
		sig := arg(call, 1)
		if k.c448 != nil {
			return js.Bool(k.c448.ed && ed448Verify(k.c448.pub, arg(call, 2), sig, arg(call, 3))), nil
		}
		if k.edPub == nil || len(sig) != ed25519.SignatureSize || wcIsSmallOrder(k.edPub) || wcIsSmallOrder(sig[:32]) {
			return js.Bool(false), nil
		}
		return js.Bool(ed25519.Verify(k.edPub, arg(call, 2), sig)), nil
	})
	// Ed448 and X448 (name)
	set("wc448Generate", func(call *js.Call) (js.Value, error) {
		ed := call.String(0) == "Ed448"
		priv := make([]byte, c448Size(ed))
		_, _ = rand.Read(priv)
		k := c448FromPrivate(ed, priv)
		return vm.NewArray(handle(&wcKey{c448: k}), handle(&wcKey{c448: k.public()})).Value(), nil
	})
	set("wcXGenerate", func(call *js.Call) (js.Value, error) {
		k, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			opErr(err.Error())
		}
		return vm.NewArray(handle(&wcKey{xPriv: k}), handle(&wcKey{xPub: k.PublicKey()})).Value(), nil
	})

	// Import: (kind, der, curve) with kind RSA, EC, Ed25519 or X25519.
	set("wcImportSpki", func(call *js.Call) (js.Value, error) {
		if n := call.String(0); n == "Ed448" || n == "X448" {
			k := c448ParseSpki(n == "Ed448", arg(call, 1))
			if k == nil {
				dataErr("Invalid SubjectPublicKeyInfo.")
			}
			return handle(&wcKey{c448: k}), nil
		}
		pub, err := x509.ParsePKIXPublicKey(arg(call, 1))
		if err != nil {
			dataErr("Invalid SubjectPublicKeyInfo.")
		}
		k := wcFromPublic(pub, call.String(0), call.String(2))
		if k == nil {
			dataErr("The key is not of the requested algorithm.")
		}
		return handle(k), nil
	})
	set("wcImportPkcs8", func(call *js.Call) (js.Value, error) {
		der := arg(call, 1)
		if n := call.String(0); n == "Ed448" || n == "X448" {
			k := c448ParsePkcs8(n == "Ed448", der)
			if k == nil {
				dataErr("Invalid PrivateKeyInfo.")
			}
			return handle(&wcKey{c448: k}), nil
		}
		if !wcDerSingle(der) {
			dataErr("Invalid PrivateKeyInfo.")
		}
		priv, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			dataErr("Invalid PrivateKeyInfo.")
		}
		k := wcFromPrivate(priv, call.String(0), call.String(2))
		if k == nil {
			dataErr("The key is not of the requested algorithm.")
		}
		return handle(k), nil
	})
	// (curve, point): an uncompressed or compressed point.
	set("wcImportEcRaw", func(call *js.Call) (js.Value, error) {
		cv := wcCurve(call.String(0))
		if cv == nil {
			return js.Undefined, js.DOMException("NotSupportedError", "Unsupported named curve.")
		}
		pub, ok := wcEcPoint(cv, arg(call, 1))
		if !ok {
			dataErr("The point is not a valid public key of this curve.")
		}
		return handle(&wcKey{ecPub: pub}), nil
	})
	// (kind, bytes)
	set("wcImportOkpRaw", func(call *js.Call) (js.Value, error) {
		data := arg(call, 1)
		if n := call.String(0); n == "Ed448" || n == "X448" {
			if len(data) != c448Size(n == "Ed448") {
				dataErr("The key is not the right length.")
			}
			return handle(&wcKey{c448: &c448Key{ed: n == "Ed448", pub: append([]byte(nil), data...)}}), nil
		}
		if len(data) != 32 {
			dataErr("The key must be 32 bytes.")
		}
		if call.String(0) == "Ed25519" {
			return handle(&wcKey{edPub: append(ed25519.PublicKey(nil), data...)}), nil
		}
		pub, err := ecdh.X25519().NewPublicKey(data)
		if err != nil {
			dataErr(err.Error())
		}
		return handle(&wcKey{xPub: pub}), nil
	})
	// (n, e, d, p, q, dp, dq, qi): base64url strings, or undefined.
	set("wcImportRsaJwk", func(call *js.Call) (js.Value, error) {
		num := func(i int, minimal bool) *big.Int {
			if isNullish(call.Arg(i)) {
				return nil
			}
			return new(big.Int).SetBytes(b64(call.Arg(i), 0, minimal))
		}
		nn, e := num(0, true), num(1, true)
		if nn == nil || e == nil {
			dataErr("The JWK is missing n or e.")
		}
		if !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
			dataErr("The RSA public exponent is not supported.")
		}
		pub := rsa.PublicKey{N: nn, E: int(e.Int64())}
		d := num(2, false)
		if d == nil {
			return handle(&wcKey{rsaPub: &pub}), nil
		}
		p, q, dp, dq, qi := num(3, false), num(4, false), num(5, false), num(6, false), num(7, false)
		if p == nil || q == nil || dp == nil || dq == nil || qi == nil {
			dataErr("The JWK is missing a private key member.")
		}
		k := &rsa.PrivateKey{PublicKey: pub, D: d, Primes: []*big.Int{p, q}}
		one := big.NewInt(1)
		cdp, cdq, cqi := wcRsaCRT(k)
		pm, qm := new(big.Int).Sub(p, one), new(big.Int).Sub(q, one)
		ok := new(big.Int).Mul(p, q).Cmp(nn) == 0 && cqi != nil &&
			cdp.Cmp(dp) == 0 && cdq.Cmp(dq) == 0 && cqi.Cmp(qi) == 0 &&
			new(big.Int).Mod(new(big.Int).Mul(e, dp), pm).Cmp(one) == 0 &&
			new(big.Int).Mod(new(big.Int).Mul(e, dq), qm).Cmp(one) == 0
		if !ok {
			dataErr("The JWK is not a valid RSA private key.")
		}
		k.Precompute()
		return handle(&wcKey{rsaPriv: k}), nil
	})
	// (curve, x, y, d)
	set("wcImportEcJwk", func(call *js.Call) (js.Value, error) {
		cv := wcCurve(call.String(0))
		if cv == nil {
			return js.Undefined, js.DOMException("NotSupportedError", "Unsupported named curve.")
		}
		size := wcCurveSize(cv)
		raw := append([]byte{4}, b64(call.Arg(1), size, false)...)
		raw = append(raw, b64(call.Arg(2), size, false)...)
		if isNullish(call.Arg(3)) {
			pub, err := ecdsa.ParseUncompressedPublicKey(cv, raw)
			if err != nil {
				dataErr("The point is not a valid public key of this curve.")
			}
			return handle(&wcKey{ecPub: pub}), nil
		}
		priv, err := ecdsa.ParseRawPrivateKey(cv, b64(call.Arg(3), size, false))
		if err != nil {
			dataErr("Invalid EC private key.")
		}
		if pb, err := priv.PublicKey.Bytes(); err != nil || !bytes.Equal(pb, raw) {
			dataErr("The JWK's x and y are not its d's public key.")
		}
		return handle(&wcKey{ecPriv: priv}), nil
	})
	// (kind, x, d)
	set("wcImportOkpJwk", func(call *js.Call) (js.Value, error) {
		if n := call.String(0); n == "Ed448" || n == "X448" {
			ed := n == "Ed448"
			x := b64(call.Arg(1), c448Size(ed), false)
			if isNullish(call.Arg(2)) {
				return handle(&wcKey{c448: &c448Key{ed: ed, pub: x}}), nil
			}
			k := c448FromPrivate(ed, b64(call.Arg(2), c448Size(ed), false))
			if !bytes.Equal(k.pub, x) {
				dataErr("The JWK's x is not its d's public key.")
			}
			return handle(&wcKey{c448: k}), nil
		}
		x := b64(call.Arg(1), 32, false)
		ed := call.String(0) == "Ed25519"
		if isNullish(call.Arg(2)) {
			if ed {
				return handle(&wcKey{edPub: ed25519.PublicKey(x)}), nil
			}
			pub, err := ecdh.X25519().NewPublicKey(x)
			if err != nil {
				dataErr(err.Error())
			}
			return handle(&wcKey{xPub: pub}), nil
		}
		d := b64(call.Arg(2), 32, false)
		if ed {
			priv := ed25519.NewKeyFromSeed(d)
			if !bytes.Equal(priv[32:], x) {
				dataErr("The JWK's x is not its d's public key.")
			}
			return handle(&wcKey{edPriv: priv}), nil
		}
		priv, err := ecdh.X25519().NewPrivateKey(d)
		if err != nil {
			dataErr(err.Error())
		}
		if !bytes.Equal(priv.PublicKey().Bytes(), x) {
			dataErr("The JWK's x is not its d's public key.")
		}
		return handle(&wcKey{xPriv: priv}), nil
	})

	// Crossing realms (workers): a key's material as DER (pkcs8 for a
	// private key, spki for a public one), whether or not it is extractable,
	// and back.
	set("wcSerialize", func(call *js.Call) (js.Value, error) {
		k := key(call, 0)
		var der []byte
		var err error
		switch {
		case k.pq != nil:
			der = pqSerialize(k.pq)
		case k.c448 != nil && k.c448.priv != nil:
			der = k.c448.pkcs8()
		case k.c448 != nil:
			der = k.c448.spki()
		case k.rsaPriv != nil:
			der, err = wcRsaPkcs8(k.rsaPriv)
		case k.private() != nil:
			der, err = x509.MarshalPKCS8PrivateKey(k.private())
		default:
			der, err = x509.MarshalPKIXPublicKey(k.public())
		}
		if err != nil {
			return js.Undefined, js.DOMException("DataCloneError", "The key could not be cloned.")
		}
		return ab(der), nil
	})
	set("wcDeserialize", func(call *js.Call) (js.Value, error) {
		der := arg(call, 1)
		var k *wcKey
		if pk := pqDeserialize(call.String(0) == "private", der); pk != nil {
			k = &wcKey{pq: pk}
		} else if call.String(0) == "public" {
			if pub, err := x509.ParsePKIXPublicKey(der); err == nil {
				switch p := pub.(type) {
				case *rsa.PublicKey:
					k = &wcKey{rsaPub: p}
				case *ecdsa.PublicKey:
					k = &wcKey{ecPub: p}
				case ed25519.PublicKey:
					k = &wcKey{edPub: p}
				case *ecdh.PublicKey:
					k = &wcKey{xPub: p}
				}
			}
		} else if r := wcParseRsaPkcs8(der); r != nil {
			k = &wcKey{rsaPriv: r}
		} else if priv, err := x509.ParsePKCS8PrivateKey(der); err == nil {
			switch p := priv.(type) {
			case *ecdsa.PrivateKey:
				k = &wcKey{ecPriv: p}
			case ed25519.PrivateKey:
				k = &wcKey{edPriv: p}
			case *ecdh.PrivateKey:
				k = &wcKey{xPriv: p}
			}
		}
		for _, ed := range []bool{true, false} {
			if k != nil {
				break
			}
			if c := c448ParseSpki(ed, der); c != nil && call.String(0) == "public" {
				k = &wcKey{c448: c}
			} else if c := c448ParsePkcs8(ed, der); c != nil && call.String(0) == "private" {
				k = &wcKey{c448: c}
			}
		}
		if k == nil {
			return js.Undefined, js.DOMException("DataCloneError", "The key could not be deserialized.")
		}
		return handle(k), nil
	})

	// Export: (format, key) with format spki, pkcs8, raw or jwk. JS checks
	// the key's type fits the format first; jwk returns the key's members.
	set("wcExport", func(call *js.Call) (js.Value, error) {
		k := key(call, 1)
		switch call.String(0) {
		case "spki":
			if k.c448 != nil {
				return ab(k.c448.spki()), nil
			}
			der, err := x509.MarshalPKIXPublicKey(k.public())
			if err != nil {
				opErr(err.Error())
			}
			return ab(der), nil
		case "pkcs8":
			var der []byte
			var err error
			switch {
			case k.c448 != nil:
				der = k.c448.pkcs8()
			case k.rsaPriv != nil:
				der, err = wcRsaPkcs8(k.rsaPriv)
			default:
				der, err = x509.MarshalPKCS8PrivateKey(k.private())
			}
			if err != nil {
				opErr(err.Error())
			}
			return ab(der), nil
		case "raw":
			switch {
			case k.ecPub != nil:
				b, err := k.ecPub.Bytes()
				if err != nil {
					opErr(err.Error())
				}
				return ab(b), nil
			case k.edPub != nil:
				return ab(append([]byte(nil), k.edPub...)), nil
			case k.xPub != nil:
				return ab(k.xPub.Bytes()), nil
			case k.c448 != nil:
				return ab(k.c448.pub), nil
			}
		case "jwk":
			o := vm.NewObject()
			put := func(name string, b []byte) { _ = o.Set(name, js.Str(wcB64Enc(b))) }
			switch {
			case k.rsaPub != nil || k.rsaPriv != nil:
				pub := k.rsaPublic()
				put("n", pub.N.Bytes())
				put("e", big.NewInt(int64(pub.E)).Bytes())
				if r := k.rsaPriv; r != nil {
					dp, dq, qi := wcRsaCRT(r)
					put("d", r.D.Bytes())
					put("p", r.Primes[0].Bytes())
					put("q", r.Primes[1].Bytes())
					put("dp", dp.Bytes())
					put("dq", dq.Bytes())
					put("qi", qi.Bytes())
				}
			case k.ecPub != nil || k.ecPriv != nil:
				pub := k.ecPub
				if k.ecPriv != nil {
					pub = &k.ecPriv.PublicKey
					d, err := k.ecPriv.Bytes()
					if err != nil {
						opErr(err.Error())
					}
					put("d", d)
				}
				raw, err := pub.Bytes()
				if err != nil {
					opErr(err.Error())
				}
				size := (len(raw) - 1) / 2
				put("x", raw[1:1+size])
				put("y", raw[1+size:])
			case k.edPub != nil:
				put("x", k.edPub)
			case k.edPriv != nil:
				put("x", k.edPriv[32:])
				put("d", k.edPriv.Seed())
			case k.xPub != nil:
				put("x", k.xPub.Bytes())
			case k.xPriv != nil:
				put("x", k.xPriv.PublicKey().Bytes())
				put("d", k.xPriv.Bytes())
			case k.c448 != nil:
				put("x", k.c448.pub)
				if k.c448.priv != nil {
					put("d", k.c448.priv)
				}
			}
			return o.Value(), nil
		}
		return js.Undefined, js.DOMException("NotSupportedError", "The key can't be exported in this format.")
	})
}
