package browser

// X448 (RFC 7748) and Ed448 (RFC 8032), which the standard library lacks,
// on math/big: fast enough for the few operations a page makes.

import (
	"crypto/sha3"
	"encoding/asn1"
	"math/big"
)

var (
	c448P     = new(big.Int).Sub(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 448), new(big.Int).Lsh(big.NewInt(1), 224)), big.NewInt(1))
	c448D     = new(big.Int).Sub(c448P, big.NewInt(39081)) // -39081 mod p
	c448L, _  = new(big.Int).SetString("3fffffffffffffffffffffffffffffffffffffffffffffffffffffff7cca23e9c44edb49aed63690216cc2728dc58f552378c292ab5844f3", 16)
	c448Bx, _ = new(big.Int).SetString("224580040295924300187604334099896036246789641632564134246125461686950415467406032909029192869357953282578032075146446173674602635247710", 10)
	c448By, _ = new(big.Int).SetString("298819210078481492676017930443930673437544040154080242095928241372331506189835876003536878655418784733982303233503462500531545062832660", 10)

	oidEd448 = asn1.ObjectIdentifier{1, 3, 101, 113}
	oidX448  = asn1.ObjectIdentifier{1, 3, 101, 111}
)

// c448Key is an Ed448 or X448 key: priv is the 57- or 56-byte private key
// (nil for a public key), pub the encoded public key.
type c448Key struct {
	ed   bool
	priv []byte
	pub  []byte
}

func (k *c448Key) oid() asn1.ObjectIdentifier {
	if k.ed {
		return oidEd448
	}
	return oidX448
}

func c448Size(ed bool) int {
	if ed {
		return 57
	}
	return 56
}

func leInt(b []byte) *big.Int {
	r := make([]byte, len(b))
	for i, c := range b {
		r[len(b)-1-i] = c
	}
	return new(big.Int).SetBytes(r)
}

func leBytes(x *big.Int, n int) []byte {
	b := x.Bytes()
	out := make([]byte, n)
	for i, c := range b {
		out[len(b)-1-i] = c
	}
	return out
}

func fmod(x *big.Int) *big.Int    { return x.Mod(x, c448P) }
func fmul(a, b *big.Int) *big.Int { return fmod(new(big.Int).Mul(a, b)) }
func fadd(a, b *big.Int) *big.Int { return fmod(new(big.Int).Add(a, b)) }
func fsub(a, b *big.Int) *big.Int { return fmod(new(big.Int).Sub(a, b)) }

// ---------------------------------------------------------------- X448

// x448 is the X448 function of RFC 7748 section 5.
func x448(scalar, u []byte) []byte {
	k := append([]byte(nil), scalar...)
	k[0] &= 252
	k[55] |= 128
	x1 := fmod(leInt(u))
	x2, z2 := big.NewInt(1), big.NewInt(0)
	x3, z3 := new(big.Int).Set(x1), big.NewInt(1)
	a24 := big.NewInt(39081)
	swap := uint(0)
	for t := 447; t >= 0; t-- {
		kt := uint(k[t/8]>>(t%8)) & 1
		if swap^kt == 1 {
			x2, x3 = x3, x2
			z2, z3 = z3, z2
		}
		swap = kt
		A := fadd(x2, z2)
		AA := fmul(A, A)
		B := fsub(x2, z2)
		BB := fmul(B, B)
		E := fsub(AA, BB)
		C := fadd(x3, z3)
		D := fsub(x3, z3)
		DA := fmul(D, A)
		CB := fmul(C, B)
		s := fadd(DA, CB)
		x3 = fmul(s, s)
		d := fsub(DA, CB)
		z3 = fmul(x1, fmul(d, d))
		x2 = fmul(AA, BB)
		z2 = fmul(E, fadd(AA, fmul(a24, E)))
	}
	if swap == 1 {
		x2, z2 = x3, z3
	}
	inv := new(big.Int).Exp(z2, new(big.Int).Sub(c448P, big.NewInt(2)), c448P)
	return leBytes(fmul(x2, inv), 56)
}

var x448Base = append([]byte{5}, make([]byte, 55)...)

// ---------------------------------------------------------------- Ed448

type edPoint struct{ x, y, z *big.Int }

func edIdentity() edPoint { return edPoint{big.NewInt(0), big.NewInt(1), big.NewInt(1)} }

// add is the (complete) addition of RFC 8032 section 5.2.4.
func (p edPoint) add(q edPoint) edPoint {
	A := fmul(p.z, q.z)
	B := fmul(A, A)
	C := fmul(p.x, q.x)
	D := fmul(p.y, q.y)
	E := fmul(c448D, fmul(C, D))
	F := fsub(B, E)
	G := fadd(B, E)
	H := fmul(fadd(p.x, p.y), fadd(q.x, q.y))
	return edPoint{
		x: fmul(A, fmul(F, fsub(fsub(H, C), D))),
		y: fmul(A, fmul(G, fsub(D, C))),
		z: fmul(F, G),
	}
}

func (p edPoint) mul(s *big.Int) edPoint {
	r := edIdentity()
	for i := s.BitLen() - 1; i >= 0; i-- {
		r = r.add(r)
		if s.Bit(i) == 1 {
			r = r.add(p)
		}
	}
	return r
}

func (p edPoint) encode() []byte {
	zi := new(big.Int).Exp(p.z, new(big.Int).Sub(c448P, big.NewInt(2)), c448P)
	x, y := fmul(p.x, zi), fmul(p.y, zi)
	b := leBytes(y, 57)
	b[56] |= byte(x.Bit(0)) << 7
	return b
}

func (p edPoint) equal(q edPoint) bool {
	return fmul(p.x, q.z).Cmp(fmul(q.x, p.z)) == 0 && fmul(p.y, q.z).Cmp(fmul(q.y, p.z)) == 0
}

// edDecode is point decoding (RFC 8032 section 5.2.3).
func edDecode(b []byte) (edPoint, bool) {
	if len(b) != 57 || b[56]&0x7f != 0 {
		return edPoint{}, false
	}
	x0 := uint(b[56] >> 7)
	y := leInt(b[:56])
	if y.Cmp(c448P) >= 0 {
		return edPoint{}, false
	}
	yy := fmul(y, y)
	u := fsub(yy, big.NewInt(1))
	v := fsub(fmul(c448D, yy), big.NewInt(1))
	// x = u^3 v (u^5 v^3)^((p-3)/4)
	u3v := fmul(fmul(fmul(u, u), u), v)
	u5v3 := fmul(fmul(u3v, fmul(u, u)), fmul(v, v))
	e := new(big.Int).Rsh(new(big.Int).Sub(c448P, big.NewInt(3)), 2)
	x := fmul(u3v, new(big.Int).Exp(u5v3, e, c448P))
	if fmul(v, fmul(x, x)).Cmp(u) != 0 {
		return edPoint{}, false
	}
	if x.Sign() == 0 && x0 == 1 {
		return edPoint{}, false
	}
	if x.Bit(0) != x0 {
		x = new(big.Int).Sub(c448P, x)
	}
	return edPoint{x, y, big.NewInt(1)}, true
}

func edBase() edPoint { return edPoint{c448Bx, c448By, big.NewInt(1)} }

func shake114(parts ...[]byte) []byte {
	h := sha3.NewSHAKE256()
	for _, p := range parts {
		h.Write(p)
	}
	out := make([]byte, 114)
	h.Read(out)
	return out
}

func dom4(ctx []byte) []byte {
	return append(append([]byte("SigEd448"), 0, byte(len(ctx))), ctx...)
}

// ed448Expand is the secret scalar and prefix of a private key.
func ed448Expand(priv []byte) (*big.Int, []byte) {
	h := shake114(priv)
	s := append([]byte(nil), h[:57]...)
	s[0] &= 0xfc
	s[55] |= 0x80
	s[56] = 0
	return leInt(s), h[57:]
}

func ed448Public(priv []byte) []byte {
	s, _ := ed448Expand(priv)
	return edBase().mul(s).encode()
}

func ed448Sign(priv, msg, ctx []byte) []byte {
	s, prefix := ed448Expand(priv)
	A := edBase().mul(s).encode()
	r := new(big.Int).Mod(leInt(shake114(dom4(ctx), prefix, msg)), c448L)
	R := edBase().mul(r).encode()
	k := new(big.Int).Mod(leInt(shake114(dom4(ctx), R, A, msg)), c448L)
	S := new(big.Int).Mod(new(big.Int).Add(r, new(big.Int).Mul(k, s)), c448L)
	return append(R, leBytes(S, 57)...)
}

func ed448Verify(pub, msg, sig, ctx []byte) bool {
	if len(sig) != 114 {
		return false
	}
	A, ok := edDecode(pub)
	if !ok {
		return false
	}
	R, ok := edDecode(sig[:57])
	if !ok {
		return false
	}
	S := leInt(sig[57:])
	if S.Cmp(c448L) >= 0 {
		return false
	}
	k := new(big.Int).Mod(leInt(shake114(dom4(ctx), sig[:57], pub, msg)), c448L)
	four := big.NewInt(4)
	lhs := edBase().mul(S).mul(four)
	rhs := R.add(A.mul(k)).mul(four)
	return lhs.equal(rhs)
}

// c448FromPrivate derives the key of a private key's bytes.
func c448FromPrivate(ed bool, priv []byte) *c448Key {
	k := &c448Key{ed: ed, priv: append([]byte(nil), priv...)}
	if ed {
		k.pub = ed448Public(priv)
	} else {
		k.pub = x448(priv, x448Base)
	}
	return k
}

func (k *c448Key) public() *c448Key { return &c448Key{ed: k.ed, pub: k.pub} }

func (k *c448Key) spki() []byte {
	der, _ := asn1.Marshal(pqSPKI{Alg: pqAlgID{OID: k.oid()}, Pub: asn1.BitString{Bytes: k.pub, BitLength: 8 * len(k.pub)}})
	return der
}

func (k *c448Key) pkcs8() []byte {
	inner, _ := asn1.Marshal(k.priv)
	der, _ := asn1.Marshal(pqPKCS8{Alg: pqAlgID{OID: k.oid()}, Key: inner})
	return der
}

func c448ParseSpki(ed bool, der []byte) *c448Key {
	var v pqSPKI
	oid := oidX448
	if ed {
		oid = oidEd448
	}
	rest, err := asn1.Unmarshal(der, &v)
	if err != nil || len(rest) != 0 || !v.Alg.OID.Equal(oid) || len(v.Alg.Params.FullBytes) != 0 ||
		v.Pub.BitLength != 8*c448Size(ed) {
		return nil
	}
	return &c448Key{ed: ed, pub: append([]byte(nil), v.Pub.Bytes...)}
}

func c448ParsePkcs8(ed bool, der []byte) *c448Key {
	var v pqPKCS8
	oid := oidX448
	if ed {
		oid = oidEd448
	}
	rest, err := asn1.Unmarshal(der, &v)
	if err != nil || len(rest) != 0 || v.Version > 1 || !v.Alg.OID.Equal(oid) || len(v.Alg.Params.FullBytes) != 0 {
		return nil
	}
	var priv []byte
	if rest, err := asn1.Unmarshal(v.Key, &priv); err != nil || len(rest) != 0 || len(priv) != c448Size(ed) {
		return nil
	}
	return c448FromPrivate(ed, priv)
}
