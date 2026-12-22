(function (N) {
  'use strict';
  // Web Crypto API (W3C WebCrypto, with the raw-* key formats of the Modern
  // Algorithms draft): Crypto, SubtleCrypto and CryptoKey. Arguments are
  // converted and algorithms normalized here, as WebIDL and the spec order
  // them; the cryptography is the N.wc* natives of webcrypto.go. Every
  // operation runs synchronously and settles the promise it returns.
  const G = globalThis;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });

  const domErr = (name, msg) => new DOMException(msg, name);
  const notSupported = (msg = 'Algorithm: Unrecognized name') => domErr('NotSupportedError', msg);
  const syntaxErr = (msg = 'Cannot create a key using the specified key usages.') => domErr('SyntaxError', msg);
  const dataErr = (msg = 'The provided key data is not valid.') => domErr('DataError', msg);
  const accessErr = (msg = 'The requested operation is not valid for the provided key.') => domErr('InvalidAccessError', msg);
  const opErr = (msg = 'The operation failed for an operation-specific reason.') => domErr('OperationError', msg);

  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const isShared = (b) => typeof G.SharedArrayBuffer === 'function' && b instanceof G.SharedArrayBuffer;

  // ---------------------------------------------------------------- WebIDL conversions
  const domString = (v) => {
    if (typeof v === 'symbol') throw new TypeError('Cannot convert a Symbol value to a string.');
    return String(v);
  };
  // [EnforceRange] integer types.
  function enforceRange(v, max, what) {
    const x = Number(v);
    if (!Number.isFinite(x)) throw new TypeError(`${what}: Value is not a finite number.`);
    const t = Math.trunc(x);
    if (t < 0 || t > max) throw new TypeError(`${what}: Value is outside the range [0, ${max}].`);
    return t + 0;
  }
  // A BufferSource (not [AllowShared]); its bytes are copied later.
  function bufferSource(v, what) {
    if (isObject(v)) {
      if (ArrayBuffer.isView(v)) { if (!isShared(v.buffer)) return v; }
      else if (v instanceof ArrayBuffer && !isShared(v)) return v;
    }
    throw new TypeError(`${what} is not of type '(ArrayBuffer or ArrayBufferView)'.`);
  }
  // The bytes a BufferSource holds now, as a new ArrayBuffer (empty once detached).
  function copyBytes(v) {
    if (ArrayBuffer.isView(v)) {
      const b = v.buffer;
      return b.detached ? new ArrayBuffer(0) : b.slice(v.byteOffset, v.byteOffset + v.byteLength);
    }
    return v.detached ? new ArrayBuffer(0) : v.slice(0);
  }
  function sequence(v, what) {
    const method = isObject(v) ? v[Symbol.iterator] : undefined;
    if (typeof method !== 'function') throw new TypeError(`${what} is not iterable.`);
    const it = method.call(v);
    const out = [];
    for (;;) {
      const r = it.next();
      if (r.done) break;
      out.push(r.value);
    }
    return out;
  }

  // KeyUsage, with the KEM usages of the modern algorithms (no algorithm here
  // allows them, so they fail as bad usages rather than as unknown values).
  const USAGES = ['encrypt', 'decrypt', 'sign', 'verify', 'deriveKey', 'deriveBits', 'wrapKey', 'unwrapKey',
    'encapsulateKey', 'encapsulateBits', 'decapsulateKey', 'decapsulateBits'];
  const toUsages = (v) => sequence(v, 'keyUsages').map((u) => {
    const s = domString(u);
    if (!USAGES.includes(s)) throw new TypeError(`The provided value '${s}' is not a valid enum value of type KeyUsage.`);
    return s;
  });
  // Usages in KeyUsage order, without duplicates.
  const ordered = (usages) => USAGES.filter((u) => usages.includes(u));
  const intersect = (usages, allowed) => USAGES.filter((u) => usages.includes(u) && allowed.includes(u));
  const checkUsages = (usages, allowed) => {
    for (const u of usages) if (!allowed.includes(u)) throw syntaxErr();
  };

  const FORMATS = ['raw', 'spki', 'pkcs8', 'jwk', 'raw-public', 'raw-private', 'raw-seed', 'raw-secret'];
  const keyFormat = (v) => {
    const s = domString(v);
    if (!FORMATS.includes(s)) throw new TypeError(`The provided value '${s}' is not a valid enum value of type KeyFormat.`);
    return s;
  };

  const JWK_MEMBERS = ['alg', 'crv', 'd', 'dp', 'dq', 'e', 'ext', 'k', 'key_ops', 'kty', 'n', 'oth', 'p', 'priv', 'pub', 'q', 'qi', 'use', 'x', 'y'];
  function jsonWebKey(v) {
    const out = {};
    if (v === undefined || v === null) return out;
    if (!isObject(v)) throw new TypeError('The key data is not a JsonWebKey.');
    for (const m of JWK_MEMBERS) {
      const x = v[m];
      if (x === undefined) continue;
      if (m === 'ext') out.ext = !!x;
      else if (m === 'key_ops') out.key_ops = sequence(x, 'key_ops').map(domString);
      else if (m === 'oth') out.oth = sequence(x, 'oth');
      else out[m] = domString(x);
    }
    return out;
  }
  // importKey's (BufferSource or JsonWebKey) keyData.
  function keyDataArg(v) {
    if (isObject(v) && (v instanceof ArrayBuffer || ArrayBuffer.isView(v) || isShared(v))) return { buffer: bufferSource(v, 'keyData') };
    if (v === undefined || v === null || isObject(v)) return { jwk: jsonWebKey(v) };
    throw new TypeError("keyData is not of type '(ArrayBuffer or ArrayBufferView or JsonWebKey)'.");
  }
  const algorithmIdentifier = (v) => (isObject(v) ? v : domString(v));

  // ---------------------------------------------------------------- CryptoKey
  // Each key object has a record { core, algorithm, usages }: the core (its
  // slots and material) never changes and is shared by clones; algorithm and
  // usages cache the objects the getters return.
  const records = new WeakMap();
  const record = (k) => {
    const r = records.get(k);
    if (!r) throw new TypeError('Illegal invocation');
    return r;
  };
  const core = (k) => record(k).core;
  function algorithmObject(a) {
    const o = { name: a.name };
    if (a.length !== undefined) o.length = a.length;
    if (a.namedCurve !== undefined) o.namedCurve = a.namedCurve;
    if (a.modulusLength !== undefined) {
      o.modulusLength = a.modulusLength;
      o.publicExponent = new Uint8Array(a.publicExponent);
    }
    if (a.hash !== undefined) o.hash = { name: a.hash };
    return o;
  }
  class CryptoKey {
    constructor() { throw new TypeError('Illegal constructor'); }
    get type() { return core(this).type; }
    get extractable() { return core(this).extractable; }
    get algorithm() {
      const r = record(this);
      return r.algorithm || (r.algorithm = algorithmObject(r.core.alg));
    }
    get usages() {
      const r = record(this);
      return r.usages || (r.usages = r.core.usages.slice());
    }
    [N.cloneSym]() { return makeKey(core(this)); }
  }
  tag(CryptoKey, 'CryptoKey');
  // Crossing realms (worker.js): the slots, with the material as bytes.
  if (N.realmCloneSym && N.realmDecoders) {
    define(CryptoKey.prototype, N.realmCloneSym, function () {
      const c = core(this);
      return {
        type: 'CryptoKey',
        data: {
          type: c.type, extractable: c.extractable, alg: c.alg, usages: c.usages.slice(),
          secret: c.secret, der: c.h ? N.wcSerialize(c.h) : undefined,
        },
      };
    });
    N.realmDecoders.CryptoKey = (d) => makeKey({
      type: d.type, extractable: d.extractable, alg: d.alg, usages: d.usages,
      secret: d.secret, h: d.der ? N.wcDeserialize(d.type, d.der) : undefined,
    });
  }
  function makeKey(c) {
    const k = Object.create(CryptoKey.prototype);
    records.set(k, { core: c });
    return k;
  }
  const cryptoKey = (v, what) => {
    if (!records.has(v)) throw new TypeError(`${what} is not of type 'CryptoKey'.`);
    return v;
  };
  function keyPair(alg, extractable, usages, privU, pubU, priv, pub) {
    return {
      privateKey: makeKey({ type: 'private', extractable, alg, usages: intersect(usages, privU), h: priv }),
      publicKey: makeKey({ type: 'public', extractable: true, alg, usages: intersect(usages, pubU), h: pub }),
    };
  }
  const ownHalf = (c, type) => {
    if (c.type !== type) throw accessErr(`The key is not a ${type} key.`);
    return c.h;
  };

  // ---------------------------------------------------------------- JWK helpers
  const b64d = (s) => {
    const b = N.wcB64Decode(s);
    if (b === null) throw dataErr('The JWK member is not valid base64url.');
    return b;
  };
  function jwkChecks(jwk, usages, extractable, use) {
    if (usages.length && jwk.use !== undefined && jwk.use !== use) throw dataErr("The JWK's use does not allow these usages.");
    if (jwk.key_ops !== undefined) {
      if (new Set(jwk.key_ops).size !== jwk.key_ops.length) throw dataErr("The JWK's key_ops has duplicates.");
      for (const u of usages) if (!jwk.key_ops.includes(u)) throw dataErr("The JWK's key_ops does not allow these usages.");
    }
    if (jwk.ext === false && extractable) throw dataErr('The JWK is not extractable.');
  }
  // An exported JWK, its members in lexicographic order.
  function jwkOut(members, c) {
    members.key_ops = c.usages.slice();
    members.ext = c.extractable;
    const out = {};
    for (const k of Object.keys(members).sort()) out[k] = members[k];
    return out;
  }
  function parseJwk(bytes) {
    let jwk;
    try {
      jwk = jsonWebKey(JSON.parse(N.decode(bytes, 'utf-8', false)));
    } catch (e) {
      throw dataErr('The unwrapped key is not a JSON Web Key.');
    }
    if (jwk.kty === undefined) throw dataErr('The JWK has no kty.');
    return jwk;
  }
  const unsupportedFormat = (name, format) => notSupported(`${name} keys do not support the '${format}' format.`);

  // ---------------------------------------------------------------- algorithms
  const HASH_LEN = { 'SHA-1': 20, 'SHA-256': 32, 'SHA-384': 48, 'SHA-512': 64 };
  const BLOCK_BITS = { 'SHA-1': 512, 'SHA-256': 512, 'SHA-384': 1024, 'SHA-512': 1024 };
  const ALG = {};

  // AES-CTR, AES-CBC, AES-GCM, AES-KW
  function aesCipher(mode, encrypt, p, c, bytes) {
    if (mode === 'CBC') return N.wcAesCbc(encrypt, c.secret, p.iv, bytes);
    if (mode === 'CTR') {
      if (p.counter.byteLength !== 16) throw opErr('The AES-CTR counter must be 16 bytes.');
      if (p.length === 0 || p.length > 128) throw opErr('The AES-CTR length must be between 1 and 128.');
      return N.wcAesCtr(c.secret, p.counter, p.length, bytes);
    }
    const tagLength = p.tagLength === undefined ? 128 : p.tagLength;
    if (![32, 64, 96, 104, 112, 120, 128].includes(tagLength)) throw opErr('The AES-GCM tag length is not valid.');
    return N.wcAesGcm(encrypt, c.secret, p.iv, p.additionalData === undefined ? null : p.additionalData, tagLength, bytes);
  }
  for (const mode of ['CTR', 'CBC', 'GCM', 'KW']) {
    const name = 'AES-' + mode;
    const allowed = mode === 'KW' ? ['wrapKey', 'unwrapKey'] : ['encrypt', 'decrypt', 'wrapKey', 'unwrapKey'];
    const A = ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, allowed);
        if (![128, 192, 256].includes(p.length)) throw opErr('The AES key length must be 128, 192 or 256 bits.');
        return makeKey({ type: 'secret', extractable, alg: { name, length: p.length }, usages: ordered(usages), secret: N.wcRandom(p.length / 8) });
      },
      importKey(format, data, p, usages, extractable) {
        checkUsages(usages, allowed);
        let bytes;
        if (format === 'raw' || format === 'raw-secret') bytes = data;
        else if (format === 'jwk') {
          if (data.kty !== 'oct') throw dataErr("The JWK's kty must be 'oct'.");
          if (data.k === undefined) throw dataErr('The JWK has no k.');
          bytes = b64d(data.k);
          if (data.alg !== undefined && data.alg !== `A${bytes.byteLength * 8}${mode}`) throw dataErr("The JWK's alg does not match.");
          jwkChecks(data, usages, extractable, 'enc');
        } else throw unsupportedFormat(name, format);
        if (![16, 24, 32].includes(bytes.byteLength)) throw dataErr('AES key data must be 128, 192 or 256 bits.');
        return { type: 'secret', alg: { name, length: bytes.byteLength * 8 }, secret: bytes };
      },
      exportKey(format, c) {
        if (format === 'raw' || format === 'raw-secret') return c.secret.slice(0);
        if (format === 'jwk') return jwkOut({ kty: 'oct', k: N.wcB64Encode(c.secret), alg: `A${c.alg.length}${mode}` }, c);
        throw unsupportedFormat(name, format);
      },
      keyLength(p) {
        if (![128, 192, 256].includes(p.length)) throw opErr('The AES key length must be 128, 192 or 256 bits.');
        return p.length;
      },
    };
    if (mode === 'KW') {
      A.wrap = (p, c, bytes) => N.wcAesKw(true, c.secret, bytes);
      A.unwrap = (p, c, bytes) => N.wcAesKw(false, c.secret, bytes);
    } else {
      A.encrypt = (p, c, bytes) => aesCipher(mode, true, p, c, bytes);
      A.decrypt = (p, c, bytes) => aesCipher(mode, false, p, c, bytes);
    }
  }

  // HMAC
  const hsAlg = (hash) => 'HS' + hash.slice(4);
  ALG.HMAC = {
    generate(p, extractable, usages) {
      checkUsages(usages, ['sign', 'verify']);
      let length;
      if (p.length === undefined) length = BLOCK_BITS[p.hash];
      else if (p.length !== 0) length = p.length;
      else throw opErr('The HMAC key length must not be zero.');
      if (length > 65536) throw opErr('The HMAC key length is too large.');
      const bytes = new Uint8Array(N.wcRandom(Math.ceil(length / 8)));
      if (length % 8) bytes[bytes.length - 1] &= (0xff << (8 - (length % 8))) & 0xff;
      return makeKey({ type: 'secret', extractable, alg: { name: 'HMAC', length, hash: p.hash }, usages: ordered(usages), secret: bytes.buffer });
    },
    importKey(format, data, p, usages, extractable) {
      checkUsages(usages, ['sign', 'verify']);
      let bytes;
      if (format === 'raw' || format === 'raw-secret') bytes = data;
      else if (format === 'jwk') {
        if (data.kty !== 'oct') throw dataErr("The JWK's kty must be 'oct'.");
        if (data.k === undefined) throw dataErr('The JWK has no k.');
        bytes = b64d(data.k);
        if (data.alg !== undefined && data.alg !== hsAlg(p.hash)) throw dataErr("The JWK's alg does not match.");
        jwkChecks(data, usages, extractable, 'sig');
      } else throw unsupportedFormat('HMAC', format);
      let length = bytes.byteLength * 8;
      if (length === 0) throw dataErr('HMAC key data must not be empty.');
      if (p.length !== undefined) {
        if (p.length > length || p.length <= length - 8) throw dataErr('The HMAC key length does not match the key data.');
        length = p.length;
      }
      return { type: 'secret', alg: { name: 'HMAC', length, hash: p.hash }, secret: bytes };
    },
    exportKey(format, c) {
      if (format === 'raw' || format === 'raw-secret') return c.secret.slice(0);
      if (format === 'jwk') return jwkOut({ kty: 'oct', k: N.wcB64Encode(c.secret), alg: hsAlg(c.alg.hash) }, c);
      throw unsupportedFormat('HMAC', format);
    },
    keyLength(p) {
      if (p.length === undefined) return BLOCK_BITS[p.hash];
      if (p.length !== 0) return p.length;
      throw new TypeError('The HMAC key length must not be zero.');
    },
    sign: (p, c, data) => N.wcHmac(c.alg.hash, c.secret, data),
    verify: (p, c, signature, data) => N.wcHmacVerify(c.alg.hash, c.secret, signature, data),
  };

  // HKDF, PBKDF2: raw import and derivation only.
  for (const name of ['HKDF', 'PBKDF2']) {
    ALG[name] = {
      importKey(format, data, p, usages, extractable) {
        if (format !== 'raw' && format !== 'raw-secret') throw unsupportedFormat(name, format);
        checkUsages(usages, ['deriveKey', 'deriveBits']);
        if (extractable) throw syntaxErr(`${name} keys are not extractable.`);
        return { type: 'secret', alg: { name }, secret: data };
      },
      keyLength: () => null,
      deriveBits(p, c, length) {
        if (length === null) throw opErr(`${name} needs a length.`);
        if (length % 8) throw opErr('The length must be a multiple of 8.');
        const size = length / 8;
        if (name === 'HKDF') {
          if (size > 255 * HASH_LEN[p.hash]) throw opErr('The length is too large for HKDF.');
          return N.wcHkdf(p.hash, c.secret, p.salt, p.info, size);
        }
        if (p.iterations === 0) throw opErr('PBKDF2 needs at least one iteration.');
        // The derivation blocks the page: cap its cost (hash blocks times iterations).
        if (Math.ceil(size / HASH_LEN[p.hash]) * p.iterations > 2 ** 24) throw opErr('The PBKDF2 derivation is too costly.');
        return N.wcPbkdf2(p.hash, c.secret, p.salt, p.iterations, size);
      },
    };
  }

  // ECDH and X25519 derivation.
  function sharedBits(p, c, length) {
    if (c.type !== 'private') throw accessErr('The base key is not a private key.');
    const pub = core(p.public);
    if (pub.type !== 'public') throw accessErr('The public member is not a public key.');
    if (pub.alg.name !== c.alg.name) throw accessErr('The public key is not of the same algorithm.');
    if (pub.alg.namedCurve !== c.alg.namedCurve) throw accessErr('The public key is not on the same curve.');
    const secret = N.wcDerive(c.h, pub.h);
    if (length === null) return secret;
    if (length > secret.byteLength * 8) throw opErr('The length is larger than the shared secret.');
    const out = new Uint8Array(secret.slice(0, Math.ceil(length / 8)));
    if (length % 8) out[out.length - 1] &= (0xff << (8 - (length % 8))) & 0xff;
    return out.buffer;
  }

  // ECDSA, ECDH
  const EC_CURVES = ['P-256', 'P-384', 'P-521'];
  const ES_ALG = { 'P-256': 'ES256', 'P-384': 'ES384', 'P-521': 'ES512' };
  for (const name of ['ECDSA', 'ECDH']) {
    const dsa = name === 'ECDSA';
    const privU = dsa ? ['sign'] : ['deriveKey', 'deriveBits'];
    const pubU = dsa ? ['verify'] : [];
    const A = ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, [...privU, ...pubU]);
        if (!EC_CURVES.includes(p.namedCurve)) throw notSupported('Unsupported named curve.');
        const [priv, pub] = N.wcEcGenerate(p.namedCurve);
        return keyPair({ name, namedCurve: p.namedCurve }, extractable, usages, privU, pubU, priv, pub);
      },
      importKey(format, data, p, usages, extractable) {
        const curve = p.namedCurve;
        let type, h;
        if (format === 'spki') {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcImportSpki('EC', data, curve);
        } else if (format === 'pkcs8') {
          checkUsages(usages, privU);
          type = 'private';
          h = N.wcImportPkcs8('EC', data, curve);
        } else if (format === 'jwk') {
          type = data.d !== undefined ? 'private' : 'public';
          checkUsages(usages, type === 'private' ? privU : pubU);
          if (data.kty !== 'EC') throw dataErr("The JWK's kty must be 'EC'.");
          jwkChecks(data, usages, extractable, dsa ? 'sig' : 'enc');
          if (dsa && data.alg !== undefined && data.alg !== ES_ALG[curve]) throw dataErr("The JWK's alg does not match.");
          if (data.crv !== curve) throw dataErr("The JWK's crv does not match.");
          if (!EC_CURVES.includes(curve)) throw notSupported('Unsupported named curve.');
          h = N.wcImportEcJwk(curve, data.x, data.y, type === 'private' ? data.d : undefined);
        } else if (format === 'raw' || format === 'raw-public') {
          checkUsages(usages, pubU);
          if (!EC_CURVES.includes(curve)) throw notSupported('Unsupported named curve.');
          type = 'public';
          h = N.wcImportEcRaw(curve, data);
        } else throw unsupportedFormat(name, format);
        return { type, alg: { name, namedCurve: curve }, h };
      },
      exportKey(format, c) {
        if (format === 'spki') return N.wcExport('spki', ownHalf(c, 'public'));
        if (format === 'pkcs8') return N.wcExport('pkcs8', ownHalf(c, 'private'));
        if (format === 'raw' || format === 'raw-public') return N.wcExport('raw', ownHalf(c, 'public'));
        if (format === 'jwk') {
          const m = N.wcExport('jwk', c.h);
          const j = { kty: 'EC', crv: c.alg.namedCurve, x: m.x, y: m.y };
          if (c.type === 'private') j.d = m.d;
          return jwkOut(j, c);
        }
        throw unsupportedFormat(name, format);
      },
    };
    A.pubUsages = pubU;
    if (dsa) {
      A.sign = (p, c, data) => N.wcEcSign(p.hash, ownHalf(c, 'private'), data);
      A.verify = (p, c, signature, data) => N.wcEcVerify(p.hash, ownHalf(c, 'public'), signature, data);
    } else A.deriveBits = sharedBits;
  }

  // RSASSA-PKCS1-v1_5, RSA-PSS, RSA-OAEP
  for (const name of ['RSASSA-PKCS1-v1_5', 'RSA-PSS', 'RSA-OAEP']) {
    const oaep = name === 'RSA-OAEP';
    const privU = oaep ? ['decrypt', 'unwrapKey'] : ['sign'];
    const pubU = oaep ? ['encrypt', 'wrapKey'] : ['verify'];
    const jwkAlg = (hash) => (oaep
      ? (hash === 'SHA-1' ? 'RSA-OAEP' : 'RSA-OAEP-' + hash.slice(4))
      : (name === 'RSA-PSS' ? 'PS' : 'RS') + hash.slice(4));
    const rsaAlg = (h, hash) => {
      const [modulusLength, e] = N.wcRsaInfo(h);
      return { name, modulusLength, publicExponent: new Uint8Array(e), hash };
    };
    const A = ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, [...privU, ...pubU]);
        const [priv, pub] = N.wcRsaGenerate(p.modulusLength, p.publicExponent);
        return keyPair(rsaAlg(pub, p.hash), extractable, usages, privU, pubU, priv, pub);
      },
      importKey(format, data, p, usages, extractable) {
        let type, h;
        if (format === 'spki') {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcImportSpki('RSA', data, '');
        } else if (format === 'pkcs8') {
          checkUsages(usages, privU);
          type = 'private';
          h = N.wcImportPkcs8('RSA', data, '');
        } else if (format === 'jwk') {
          type = data.d !== undefined ? 'private' : 'public';
          checkUsages(usages, type === 'private' ? privU : pubU);
          if (data.kty !== 'RSA') throw dataErr("The JWK's kty must be 'RSA'.");
          jwkChecks(data, usages, extractable, oaep ? 'enc' : 'sig');
          if (data.alg !== undefined && data.alg !== jwkAlg(p.hash)) throw dataErr("The JWK's alg does not match.");
          if (data.oth !== undefined) throw dataErr('Multi-prime RSA keys are not supported.');
          h = N.wcImportRsaJwk(data.n, data.e, data.d, data.p, data.q, data.dp, data.dq, data.qi);
        } else throw unsupportedFormat(name, format);
        return { type, alg: rsaAlg(h, p.hash), h };
      },
      exportKey(format, c) {
        if (format === 'spki') return N.wcExport('spki', ownHalf(c, 'public'));
        if (format === 'pkcs8') return N.wcExport('pkcs8', ownHalf(c, 'private'));
        if (format === 'jwk') {
          const m = N.wcExport('jwk', c.h);
          const j = { kty: 'RSA', n: m.n, e: m.e, alg: jwkAlg(c.alg.hash) };
          if (c.type === 'private') for (const k of ['d', 'p', 'q', 'dp', 'dq', 'qi']) j[k] = m[k];
          return jwkOut(j, c);
        }
        throw unsupportedFormat(name, format);
      },
    };
    A.pubUsages = pubU;
    if (oaep) {
      const label = (p) => (p.label === undefined ? null : p.label);
      A.encrypt = (p, c, data) => N.wcRsaOaep(true, c.alg.hash, ownHalf(c, 'public'), label(p), data);
      A.decrypt = (p, c, data) => N.wcRsaOaep(false, c.alg.hash, ownHalf(c, 'private'), label(p), data);
    } else if (name === 'RSA-PSS') {
      A.sign = (p, c, data) => N.wcRsaPssSign(c.alg.hash, ownHalf(c, 'private'), p.saltLength, data);
      A.verify = (p, c, signature, data) => N.wcRsaPssVerify(c.alg.hash, ownHalf(c, 'public'), p.saltLength, signature, data);
    } else {
      A.sign = (p, c, data) => N.wcRsaPkcs1Sign(c.alg.hash, ownHalf(c, 'private'), data);
      A.verify = (p, c, signature, data) => N.wcRsaPkcs1Verify(c.alg.hash, ownHalf(c, 'public'), signature, data);
    }
  }

  // Ed25519, X25519, Ed448, X448
  for (const name of ['Ed25519', 'X25519', 'Ed448', 'X448']) {
    const ed = name.startsWith('Ed');
    const c448 = name.endsWith('448');
    const privU = ed ? ['sign'] : ['deriveKey', 'deriveBits'];
    const pubU = ed ? ['verify'] : [];
    const A = ALG[name] = {
      generate(p, extractable, usages) {
        checkUsages(usages, [...privU, ...pubU]);
        const [priv, pub] = c448 ? N.wc448Generate(name) : ed ? N.wcEdGenerate() : N.wcXGenerate();
        return keyPair({ name }, extractable, usages, privU, pubU, priv, pub);
      },
      importKey(format, data, p, usages, extractable) {
        let type, h;
        if (format === 'spki') {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcImportSpki(name, data, '');
        } else if (format === 'pkcs8') {
          checkUsages(usages, privU);
          type = 'private';
          h = N.wcImportPkcs8(name, data, '');
        } else if (format === 'jwk') {
          type = data.d !== undefined ? 'private' : 'public';
          checkUsages(usages, type === 'private' ? privU : pubU);
          if (data.kty !== 'OKP') throw dataErr("The JWK's kty must be 'OKP'.");
          if (data.crv !== name) throw dataErr("The JWK's crv does not match.");
          if (ed && data.alg !== undefined && data.alg !== name && data.alg !== 'EdDSA') throw dataErr("The JWK's alg does not match.");
          jwkChecks(data, usages, extractable, ed ? 'sig' : 'enc');
          if (data.x === undefined) throw dataErr('The JWK has no x.');
          h = N.wcImportOkpJwk(name, data.x, type === 'private' ? data.d : undefined);
        } else if (format === 'raw' || format === 'raw-public') {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcImportOkpRaw(name, data);
        } else throw unsupportedFormat(name, format);
        return { type, alg: { name }, h };
      },
      exportKey(format, c) {
        if (format === 'spki') return N.wcExport('spki', ownHalf(c, 'public'));
        if (format === 'pkcs8') return N.wcExport('pkcs8', ownHalf(c, 'private'));
        if (format === 'raw' || format === 'raw-public') return N.wcExport('raw', ownHalf(c, 'public'));
        if (format === 'jwk') {
          const m = N.wcExport('jwk', c.h);
          const j = { kty: 'OKP', crv: name, x: m.x };
          if (ed) j.alg = name;
          if (c.type === 'private') j.d = m.d;
          return jwkOut(j, c);
        }
        throw unsupportedFormat(name, format);
      },
    };
    A.pubUsages = pubU;
    if (ed) {
      // Ed448's context (Ed448Params), at most 255 bytes.
      const context = (p) => {
        if (p.context !== undefined && p.context.byteLength > 255) throw opErr('The context must be at most 255 bytes.');
        return p.context === undefined ? null : p.context;
      };
      A.sign = (p, c, data) => N.wcEdSign(ownHalf(c, 'private'), data, context(p));
      A.verify = (p, c, signature, data) => N.wcEdVerify(ownHalf(c, 'public'), signature, data, context(p));
      if (c448) A.checkParams = { sign: context, verify: context };
    } else A.deriveBits = sharedBits;
  }

  // ---------------------------------------------------------------- post-quantum algorithms
  // ML-KEM, the hybrid KEMs and ML-DSA: a private key is its seed (raw-seed,
  // pkcs8, the jwk priv), a public key its raw-public bytes (spki, jwk pub).
  // The hybrid KEMs have no spki or pkcs8 format.
  const ML_KEM = ['ML-KEM-512', 'ML-KEM-768', 'ML-KEM-1024'];
  const HYBRID_KEM = ['MLKEM768-P256', 'MLKEM768-X25519', 'MLKEM1024-P384'];
  const ML_DSA = ['ML-DSA-44', 'ML-DSA-65', 'ML-DSA-87'];
  function pqAlg(name, kem, der) {
    const privU = kem ? ['decapsulateKey', 'decapsulateBits'] : ['sign'];
    const pubU = kem ? ['encapsulateKey', 'encapsulateBits'] : ['verify'];
    const A = {
      pubUsages: pubU,
      generate(p, extractable, usages) {
        checkUsages(usages, [...privU, ...pubU]);
        const [priv, pub] = N.wcPqGenerate(name);
        return keyPair({ name }, extractable, usages, privU, pubU, priv, pub);
      },
      importKey(format, data, p, usages, extractable) {
        let type, h;
        if (format === 'raw-public' || (der && format === 'spki')) {
          checkUsages(usages, pubU);
          type = 'public';
          h = N.wcPqImport(name, format, data);
        } else if (format === 'raw-seed' || (der && format === 'pkcs8')) {
          checkUsages(usages, privU);
          type = 'private';
          h = N.wcPqImport(name, format, data);
        } else if (format === 'jwk') {
          type = data.priv !== undefined ? 'private' : 'public';
          checkUsages(usages, type === 'private' ? privU : pubU);
          if (data.kty !== 'AKP') throw dataErr("The JWK's kty must be 'AKP'.");
          if (data.alg !== name) throw dataErr("The JWK's alg does not match.");
          jwkChecks(data, usages, extractable, kem ? 'enc' : 'sig');
          if (data.pub === undefined) throw dataErr('The JWK has no pub.');
          const pub = b64d(data.pub);
          if (type === 'private') {
            h = N.wcPqImport(name, 'raw-seed', b64d(data.priv));
            if (!N.wcEqual(N.wcPqExport('raw-public', h), pub)) throw dataErr("The JWK's pub does not match its priv.");
          } else h = N.wcPqImport(name, 'raw-public', pub);
        } else throw unsupportedFormat(name, format);
        return { type, alg: { name }, h };
      },
      exportKey(format, c) {
        if (format === 'raw-public' || (der && format === 'spki')) return N.wcPqExport(format, ownHalf(c, 'public'));
        if (format === 'raw-seed' || (der && format === 'pkcs8')) return N.wcPqExport(format, ownHalf(c, 'private'));
        if (format === 'jwk') {
          const j = { kty: 'AKP', alg: name, pub: N.wcB64Encode(N.wcPqExport('raw-public', c.h)) };
          if (c.type === 'private') j.priv = N.wcB64Encode(N.wcPqExport('raw-seed', c.h));
          return jwkOut(j, c);
        }
        throw unsupportedFormat(name, format);
      },
    };
    if (kem) {
      A.sharedKeyLength = 256;
      A.encapsulate = (p, c) => {
        if (c.type !== 'public') throw accessErr('The key is not a public key.');
        const [sharedKey, ciphertext] = N.wcPqEncaps(c.h);
        return { sharedKey, ciphertext };
      };
      A.decapsulate = (p, c, ct) => {
        if (c.type !== 'private') throw accessErr('The key is not a private key.');
        return N.wcPqDecaps(c.h, ct);
      };
    } else {
      const context = (p) => {
        if (p.context !== undefined && p.context.byteLength > 255) throw opErr('The context must be at most 255 bytes.');
        return p.context === undefined ? null : p.context;
      };
      A.sign = (p, c, data) => N.wcPqSign(ownHalf(c, 'private'), data, context(p));
      A.verify = (p, c, signature, data) => N.wcPqVerify(ownHalf(c, 'public'), signature, data, context(p));
      A.checkParams = { sign: context, verify: context };
    }
    return A;
  }
  for (const name of ML_KEM) ALG[name] = pqAlg(name, true, true);
  for (const name of HYBRID_KEM) ALG[name] = pqAlg(name, true, false);
  for (const name of ML_DSA) ALG[name] = pqAlg(name, false, true);

  // ---------------------------------------------------------------- modern symmetric algorithms
  // A secret key of the Modern Algorithms draft: raw-secret and jwk only.
  // spec: { name, allowed, use, sizes (bytes, or null for any), jwkAlg(bits),
  // alg(bits, p) (the key algorithm) }.
  function secretKeyAlg(spec) {
    const { name, allowed, use, sizes } = spec;
    return {
      importKey(format, data, p, usages, extractable) {
        checkUsages(usages, allowed);
        let bytes;
        if (format === 'raw-secret') bytes = data;
        else if (format === 'jwk') {
          if (data.kty !== 'oct') throw dataErr("The JWK's kty must be 'oct'.");
          if (data.k === undefined) throw dataErr('The JWK has no k.');
          bytes = b64d(data.k);
          if (data.alg !== undefined && data.alg !== spec.jwkAlg(bytes.byteLength * 8)) throw dataErr("The JWK's alg does not match.");
          jwkChecks(data, usages, extractable, use);
        } else throw unsupportedFormat(name, format);
        if (sizes ? !sizes.includes(bytes.byteLength) : bytes.byteLength === 0) throw dataErr(`The ${name} key data is not a valid length.`);
        return { type: 'secret', alg: spec.alg(bytes.byteLength * 8, p), secret: bytes };
      },
      exportKey(format, c) {
        if (format === 'raw-secret') return c.secret.slice(0);
        if (format === 'jwk') return jwkOut({ kty: 'oct', k: N.wcB64Encode(c.secret), alg: spec.jwkAlg(c.secret.byteLength * 8) }, c);
        throw unsupportedFormat(name, format);
      },
    };
  }
  const AEAD_USAGES = ['encrypt', 'decrypt', 'wrapKey', 'unwrapKey'];
  const aad = (p) => (p.additionalData === undefined ? null : p.additionalData);

  // AES-OCB
  const ocbTag = (p) => {
    const t = p.tagLength === undefined ? 128 : p.tagLength;
    if (![64, 96, 128].includes(t)) throw opErr('The AES-OCB tag length must be 64, 96 or 128.');
    return t;
  };
  const ocbCheck = (p) => {
    if (p.iv.byteLength === 0 || p.iv.byteLength > 15) throw opErr('The AES-OCB iv must be 1 to 15 bytes.');
    return ocbTag(p);
  };
  ALG['AES-OCB'] = {
    ...secretKeyAlg({
      name: 'AES-OCB', allowed: AEAD_USAGES, use: 'enc', sizes: [16, 24, 32],
      jwkAlg: (bits) => `A${bits}OCB`, alg: (bits) => ({ name: 'AES-OCB', length: bits }),
    }),
    generate(p, extractable, usages) {
      checkUsages(usages, AEAD_USAGES);
      ALG['AES-OCB'].keyLength(p);
      return makeKey({ type: 'secret', extractable, alg: { name: 'AES-OCB', length: p.length }, usages: ordered(usages), secret: N.wcRandom(p.length / 8) });
    },
    keyLength(p) {
      if (![128, 192, 256].includes(p.length)) throw opErr('The AES key length must be 128, 192 or 256 bits.');
      return p.length;
    },
    encrypt: (p, c, bytes) => N.wcAesOcb(true, c.secret, p.iv, aad(p), ocbCheck(p), bytes),
    decrypt(p, c, bytes) {
      const tag = ocbCheck(p);
      if (bytes.byteLength < tag / 8) throw opErr('The AES-OCB ciphertext is shorter than its tag.');
      return N.wcAesOcb(false, c.secret, p.iv, aad(p), tag, bytes);
    },
    checkParams: { encrypt: ocbCheck, decrypt: ocbCheck },
  };

  // ChaCha20-Poly1305
  const chachaCheck = (p) => {
    if (p.iv.byteLength !== 12) throw opErr('The ChaCha20-Poly1305 iv must be 12 bytes.');
    if (p.tagLength !== undefined && p.tagLength !== 128) throw opErr('The ChaCha20-Poly1305 tag length must be 128.');
  };
  ALG['ChaCha20-Poly1305'] = {
    ...secretKeyAlg({
      name: 'ChaCha20-Poly1305', allowed: AEAD_USAGES, use: 'enc', sizes: [32],
      jwkAlg: () => 'C20P', alg: () => ({ name: 'ChaCha20-Poly1305' }),
    }),
    generate(p, extractable, usages) {
      checkUsages(usages, AEAD_USAGES);
      return makeKey({ type: 'secret', extractable, alg: { name: 'ChaCha20-Poly1305' }, usages: ordered(usages), secret: N.wcRandom(32) });
    },
    keyLength: () => 256,
    encrypt(p, c, bytes) {
      chachaCheck(p);
      return N.wcChaChaPoly(true, c.secret, p.iv, aad(p), bytes);
    },
    decrypt(p, c, bytes) {
      chachaCheck(p);
      if (bytes.byteLength < 16) throw opErr('The ChaCha20-Poly1305 ciphertext is shorter than its tag.');
      return N.wcChaChaPoly(false, c.secret, p.iv, aad(p), bytes);
    },
    checkParams: { encrypt: chachaCheck, decrypt: chachaCheck },
  };

  // KMAC128, KMAC256
  for (const name of ['KMAC128', 'KMAC256']) {
    const defaultLength = name === 'KMAC128' ? 128 : 256;
    const kmacOut = (p) => {
      if (p.outputLength % 8) throw opErr('The KMAC output length must be a multiple of 8.');
      return p.outputLength / 8;
    };
    const kmac = (p, c, data) => N.wcKmac(name, c.secret, data, kmacOut(p), p.customization === undefined ? null : p.customization);
    const base = secretKeyAlg({
      name, allowed: ['sign', 'verify'], use: 'sig', sizes: null,
      jwkAlg: () => 'K' + name.slice(4), alg: (bits) => ({ name, length: bits }),
    });
    ALG[name] = {
      ...base,
      importKey(format, data, p, usages, extractable) {
        const r = base.importKey(format, data, p, usages, extractable);
        if (p.length !== undefined) {
          if (p.length > r.alg.length || p.length <= r.alg.length - 8) throw dataErr('The KMAC key length does not match the key data.');
          r.alg.length = p.length;
        }
        return r;
      },
      generate(p, extractable, usages) {
        checkUsages(usages, ['sign', 'verify']);
        const length = ALG[name].keyLength(p);
        const bytes = new Uint8Array(N.wcRandom(Math.ceil(length / 8)));
        if (length % 8) bytes[bytes.length - 1] &= (0xff << (8 - (length % 8))) & 0xff;
        return makeKey({ type: 'secret', extractable, alg: { name, length }, usages: ordered(usages), secret: bytes.buffer });
      },
      keyLength(p) {
        const length = p.length === undefined ? defaultLength : p.length;
        if (length === 0) throw opErr('The KMAC key length must not be zero.');
        return length;
      },
      sign: kmac,
      verify: (p, c, signature, data) => N.wcEqual(kmac(p, c, data), signature),
      checkParams: { sign: kmacOut, verify: kmacOut },
    };
  }

  // Digests with parameters: cSHAKE, TurboSHAKE, KangarooTwelve.
  const XOF = {};
  const xofOut = (p, zeroOk) => {
    if (p.outputLength % 8) throw opErr('The output length must be a multiple of 8.');
    if (p.outputLength === 0 && !zeroOk) throw opErr('The output length must not be zero.');
    return p.outputLength / 8;
  };
  const opt = (b) => (b === undefined ? null : b);
  for (const name of ['cSHAKE128', 'cSHAKE256']) {
    XOF[name] = (p, data) => N.wcXof(name, data, xofOut(p, true), opt(p.functionName), opt(p.customization));
  }
  for (const name of ['TurboSHAKE128', 'TurboSHAKE256']) {
    XOF[name] = (p, data) => {
      const d = p.domainSeparation === undefined ? 0x1f : p.domainSeparation;
      if (d < 0x01 || d > 0x7f) throw opErr('The TurboSHAKE domain separation must be between 0x01 and 0x7F.');
      return N.wcXof(name, data, xofOut(p, false), d);
    };
  }
  for (const name of ['KT128', 'KT256']) {
    XOF[name] = (p, data) => N.wcXof(name, data, xofOut(p, false), opt(p.customization));
  }

  // ---------------------------------------------------------------- normalization
  // Dictionary members in WebIDL conversion order: inherited dictionaries
  // first, then lexicographic. [member, type, required]
  const DICTS = {
    None: [],
    RsaHashedKeyGenParams: [['modulusLength', 'ulong', true], ['publicExponent', 'bigint', true], ['hash', 'hash', true]],
    RsaHashedImportParams: [['hash', 'hash', true]],
    RsaPssParams: [['saltLength', 'ulong', true]],
    RsaOaepParams: [['label', 'buffer', false]],
    EcdsaParams: [['hash', 'hash', true]],
    EcKeyGenParams: [['namedCurve', 'string', true]],
    EcKeyImportParams: [['namedCurve', 'string', true]],
    EcdhKeyDeriveParams: [['public', 'key', true]],
    AesCtrParams: [['counter', 'buffer', true], ['length', 'octet', true]],
    AesCbcParams: [['iv', 'buffer', true]],
    AesGcmParams: [['additionalData', 'buffer', false], ['iv', 'buffer', true], ['tagLength', 'octet', false]],
    AesKeyGenParams: [['length', 'ushort', true]],
    AesDerivedKeyParams: [['length', 'ushort', true]],
    HmacImportParams: [['hash', 'hash', true], ['length', 'ulong', false]],
    HmacKeyGenParams: [['hash', 'hash', true], ['length', 'ulong', false]],
    HkdfParams: [['hash', 'hash', true], ['info', 'buffer', true], ['salt', 'buffer', true]],
    Pbkdf2Params: [['hash', 'hash', true], ['iterations', 'ulong', true], ['salt', 'buffer', true]],
    AeadParams: [['additionalData', 'buffer', false], ['iv', 'buffer', true], ['tagLength', 'octet', false]],
    CShakeParams: [['customization', 'buffer', false], ['functionName', 'buffer', false], ['outputLength', 'ulong', true]],
    TurboShakeParams: [['domainSeparation', 'octet', false], ['outputLength', 'ulong', true]],
    KangarooTwelveParams: [['customization', 'buffer', false], ['outputLength', 'ulong', true]],
    KmacKeyGenParams: [['length', 'ulong', false]],
    KmacImportParams: [['length', 'ulong', false]],
    KmacParams: [['customization', 'buffer', false], ['outputLength', 'ulong', true]],
    ContextParams: [['context', 'buffer', false]],
    Ed448Params: [['context', 'buffer', false]],
  };
  const each = (names, dict) => Object.fromEntries(names.map((n) => [n, dict]));
  const AES = ['AES-CTR', 'AES-CBC', 'AES-GCM', 'AES-KW'];
  const RSA = ['RSASSA-PKCS1-v1_5', 'RSA-PSS', 'RSA-OAEP'];
  const KMAC = ['KMAC128', 'KMAC256'];
  const PQ_NAMES = [...ML_KEM, ...HYBRID_KEM, ...ML_DSA].filter((n) => ALG[n]);
  const CIPHERS = {
    'RSA-OAEP': 'RsaOaepParams', 'AES-CTR': 'AesCtrParams', 'AES-CBC': 'AesCbcParams', 'AES-GCM': 'AesGcmParams',
    'AES-OCB': 'AeadParams', 'ChaCha20-Poly1305': 'AeadParams',
  };
  const SIGNERS = {
    'RSASSA-PKCS1-v1_5': 'None', 'RSA-PSS': 'RsaPssParams', ECDSA: 'EcdsaParams', Ed25519: 'None', HMAC: 'None',
    ...each(KMAC, 'KmacParams'), ...each(ML_DSA.filter((n) => ALG[n]), 'ContextParams'), Ed448: 'Ed448Params',
  };
  // The registered algorithms of each operation, and their params dictionary.
  const REGISTRY = {
    encrypt: CIPHERS,
    decrypt: CIPHERS,
    sign: SIGNERS,
    verify: SIGNERS,
    digest: {
      ...each(['SHA-1', 'SHA-256', 'SHA-384', 'SHA-512', 'SHA3-256', 'SHA3-384', 'SHA3-512'], 'None'),
      ...each(['cSHAKE128', 'cSHAKE256'], 'CShakeParams'), ...each(['TurboSHAKE128', 'TurboSHAKE256'], 'TurboShakeParams'),
      ...each(['KT128', 'KT256'], 'KangarooTwelveParams'),
    },
    deriveBits: {
      ECDH: 'EcdhKeyDeriveParams', X25519: 'EcdhKeyDeriveParams', X448: 'EcdhKeyDeriveParams', HKDF: 'HkdfParams', PBKDF2: 'Pbkdf2Params',
    },
    wrapKey: { 'AES-KW': 'None' },
    unwrapKey: { 'AES-KW': 'None' },
    generateKey: {
      ...each(RSA, 'RsaHashedKeyGenParams'), ECDSA: 'EcKeyGenParams', ECDH: 'EcKeyGenParams',
      Ed25519: 'None', X25519: 'None', Ed448: 'None', X448: 'None', ...each(AES, 'AesKeyGenParams'), HMAC: 'HmacKeyGenParams',
      'AES-OCB': 'AesKeyGenParams', 'ChaCha20-Poly1305': 'None', ...each(KMAC, 'KmacKeyGenParams'),
      ...each(PQ_NAMES, 'None'),
    },
    importKey: {
      ...each(RSA, 'RsaHashedImportParams'), ECDSA: 'EcKeyImportParams', ECDH: 'EcKeyImportParams',
      Ed25519: 'None', X25519: 'None', Ed448: 'None', X448: 'None', ...each(AES, 'None'), HMAC: 'HmacImportParams', HKDF: 'None', PBKDF2: 'None',
      'AES-OCB': 'None', 'ChaCha20-Poly1305': 'None', ...each(KMAC, 'KmacImportParams'),
      ...each(PQ_NAMES, 'None'),
    },
    'get key length': {
      ...each(AES, 'AesDerivedKeyParams'), HMAC: 'HmacImportParams', HKDF: 'None', PBKDF2: 'None',
      'AES-OCB': 'AesDerivedKeyParams', 'ChaCha20-Poly1305': 'None', ...each(KMAC, 'KmacImportParams'),
    },
  };
  REGISTRY.exportKey = each(Object.keys(ALG).filter((n) => ALG[n].exportKey), 'None');
  REGISTRY.encapsulate = each(Object.keys(ALG).filter((n) => ALG[n].encapsulate), 'None');
  REGISTRY.decapsulate = each(Object.keys(ALG).filter((n) => ALG[n].decapsulate), 'None');
  REGISTRY['get shared key length'] = REGISTRY.encapsulate;
  // ASCII case-insensitive, as the spec matches names (U+212A KELVIN SIGN is not "k").
  const asciiLower = (s) => s.replace(/[A-Z]+/g, (c) => c.toLowerCase());
  function lookup(op, name) {
    const l = asciiLower(name);
    for (const k of Object.keys(REGISTRY[op])) if (asciiLower(k) === l) return k;
    return null;
  }
  // The algorithm's name, read once.
  function algorithmName(alg) {
    const obj = typeof alg === 'string' ? { name: alg } : alg;
    const raw = obj.name;
    if (raw === undefined) throw new TypeError("Algorithm: name: Missing or not a string.");
    return [obj, domString(raw)];
  }
  function normalize(op, alg) {
    const [obj, name] = algorithmName(alg);
    return convert(op, obj, name);
  }
  // wrapKey/unwrapKey fall back to encrypt/decrypt for algorithms without them.
  function normalizeWrap(op, fallback, alg) {
    const [obj, name] = algorithmName(alg);
    return convert(lookup(op, name) ? op : fallback, obj, name);
  }
  function convert(op, alg, name) {
    const canonical = lookup(op, name);
    if (!canonical) throw notSupported();
    const dict = REGISTRY[op][canonical];
    const out = { name: canonical };
    const later = [];
    for (const [m, type, required] of DICTS[dict]) {
      const v = alg[m];
      if (v === undefined) {
        if (required) throw new TypeError(`${dict}: Missing required member '${m}'.`);
        continue;
      }
      switch (type) {
        case 'ulong': out[m] = enforceRange(v, 0xffffffff, m); break;
        case 'ushort': out[m] = enforceRange(v, 0xffff, m); break;
        case 'octet': out[m] = enforceRange(v, 0xff, m); break;
        case 'string': out[m] = domString(v); break;
        case 'key': out[m] = cryptoKey(v, m); break;
        case 'hash': out[m] = algorithmIdentifier(v); later.push([m, type]); break;
        case 'bigint':
          if (!(v instanceof Uint8Array) || isShared(v.buffer)) throw new TypeError(`${m} is not of type 'Uint8Array'.`);
          out[m] = v; later.push([m, type]); break;
        default: out[m] = bufferSource(v, m); later.push([m, type]);
      }
    }
    // Once the dictionary is read: copy its buffers, normalize its hash.
    for (const [m, type] of later) {
      if (type === 'hash') {
        out[m] = normalize('digest', out[m]).name;
        if (!HASH_LEN[out[m]]) throw notSupported(`${out[m]} is not supported as a hash here.`);
      }
      else if (type === 'bigint') out[m] = new Uint8Array(copyBytes(out[m]));
      else out[m] = copyBytes(out[m]);
    }
    return out;
  }

  // ---------------------------------------------------------------- supports()
  // The checks of each operation's steps that come before the key or data is
  // used ("determine support from operation steps"): each throws when the
  // operation would fail whatever the key or data.
  const CHECKS = {};
  const addCheck = (names, ops, fn) => {
    for (const n of names) for (const op of ops) (CHECKS[n] || (CHECKS[n] = {}))[op] = fn;
  };
  const fail = () => { throw opErr(); };
  addCheck([...AES, 'AES-OCB'], ['generateKey'], (p) => ALG[p.name].keyLength(p));
  addCheck(KMAC, ['generateKey'], (p) => ALG[p.name].keyLength(p));
  addCheck(['HMAC'], ['generateKey'], (p) => { if (p.length === 0 || p.length > 65536) fail(); });
  addCheck(['HMAC', ...KMAC], ['importKey'], (p) => { if (p.length === 0) fail(); });
  addCheck(['ECDSA', 'ECDH'], ['generateKey', 'importKey'], (p) => { if (!EC_CURVES.includes(p.namedCurve)) fail(); });
  addCheck(RSA, ['generateKey'], (p) => {
    const m = p.modulusLength;
    if (m < 256 || m > 4096 || m % 8) fail();
    const e = p.publicExponent;
    let v = 0;
    for (const b of e) {
      v = v * 256 + b;
      if (v > 0x7fffffff) fail();
    }
    if (v < 3 || v % 2 === 0) fail();
  });
  addCheck(['AES-CBC'], ['encrypt', 'decrypt'], (p) => { if (p.iv.byteLength !== 16) fail(); });
  addCheck(['AES-CTR'], ['encrypt', 'decrypt'], (p) => {
    if (p.counter.byteLength !== 16 || p.length === 0 || p.length > 128) fail();
  });
  addCheck(['AES-GCM'], ['encrypt', 'decrypt'], (p) => {
    if (p.tagLength !== undefined && ![32, 64, 96, 104, 112, 120, 128].includes(p.tagLength)) fail();
  });
  for (const n of Object.keys(ALG)) {
    for (const [op, fn] of Object.entries(ALG[n].checkParams || {})) addCheck([n], [op], fn);
  }
  const SHARED_BITS = { 'P-256': 256, 'P-384': 384, 'P-521': 528 };
  addCheck(['ECDH', 'X25519', 'X448'], ['deriveBits'], (p, length) => {
    const pub = core(p.public);
    if (pub.type !== 'public' || pub.alg.name !== p.name) fail();
    const max = p.name === 'X25519' ? 256 : p.name === 'X448' ? 448 : SHARED_BITS[pub.alg.namedCurve];
    if (length !== null && length > max) fail();
  });
  addCheck(['HKDF', 'PBKDF2'], ['deriveBits'], (p, length) => {
    if (length === null || length % 8) fail();
    if (p.name === 'HKDF' && length > 255 * 8 * HASH_LEN[p.hash]) fail();
    if (p.name === 'PBKDF2' && p.iterations === 0) fail();
  });
  for (const n of Object.keys(XOF)) {
    addCheck([n], ['digest'], (p) => {
      const zeroOk = n.startsWith('cSHAKE');
      xofOut(p, zeroOk);
      if (p.domainSeparation !== undefined && (p.domainSeparation < 1 || p.domainSeparation > 0x7f)) fail();
    });
  }

  const OPERATIONS = ['encrypt', 'decrypt', 'sign', 'verify', 'digest', 'generateKey', 'deriveKey', 'deriveBits', 'importKey',
    'exportKey', 'wrapKey', 'unwrapKey', 'encapsulateKey', 'encapsulateBits', 'decapsulateKey', 'decapsulateBits', 'getPublicKey'];
  const METHOD = {
    generateKey: 'generate', importKey: 'importKey', exportKey: 'exportKey', encrypt: 'encrypt', decrypt: 'decrypt',
    sign: 'sign', verify: 'verify', deriveBits: 'deriveBits', wrapKey: 'wrap', unwrapKey: 'unwrap',
    encapsulate: 'encapsulate', decapsulate: 'decapsulate', 'get key length': 'keyLength',
  };
  const succeeds = (fn) => {
    try {
      fn();
      return true;
    } catch (e) {
      return false;
    }
  };
  function determineSupport(op, p, length) {
    if (op === 'get key length') return succeeds(() => ALG[p.name].keyLength(p));
    if (op !== 'digest' && !ALG[p.name][METHOD[op]]) return false;
    const check = CHECKS[p.name] && CHECKS[p.name][op];
    return !check || succeeds(() => check(p, length));
  }
  function checkSupport(op, alg, length) {
    if (op === 'encapsulateKey' || op === 'encapsulateBits') op = 'encapsulate';
    else if (op === 'decapsulateKey' || op === 'decapsulateBits') op = 'decapsulate';
    else if (op === 'deriveKey') op = 'deriveBits';
    let p;
    if (op === 'getPublicKey') return succeeds(() => { p = normalize('exportKey', alg); }) && !!ALG[p.name].pubUsages;
    if (!succeeds(() => { p = normalize(op, alg); })) {
      if (op === 'wrapKey') return checkSupport('encrypt', alg, length);
      if (op === 'unwrapKey') return checkSupport('decrypt', alg, length);
      return false;
    }
    return determineSupport(op, p, length);
  }
  function supports(operation, algorithm, extra) {
    const op = domString(operation);
    const alg = algorithmIdentifier(algorithm);
    // Overload resolution: a number (or nothing) is the length, an object or
    // string the additional algorithm.
    if (extra === undefined || extra === null || typeof extra === 'number' || typeof extra === 'boolean' || typeof extra === 'bigint') {
      const length = extra === undefined || extra === null ? null : enforceRange(extra, 0xffffffff, 'length');
      return OPERATIONS.includes(op) && checkSupport(op, alg, length);
    }
    const additional = algorithmIdentifier(extra);
    if (!OPERATIONS.includes(op)) return false;
    if ((op === 'deriveKey' || op === 'unwrapKey') && !checkSupport('importKey', additional, null)) return false;
    if (op === 'wrapKey' && !checkSupport('exportKey', additional, null)) return false;
    if (op === 'encapsulateKey' || op === 'decapsulateKey') {
      let p, imp;
      if (!succeeds(() => { p = normalize('get shared key length', alg); })) return false;
      const bits = ALG[p.name].sharedKeyLength;
      if (!succeeds(() => { imp = normalize('importKey', additional); })) return false;
      if (!determineSupport('importKey', imp, null)) return false;
      if (!succeeds(() => ALG[imp.name].importKey('raw-secret', new ArrayBuffer(bits / 8), imp, [], false))) return false;
    }
    let length = null;
    let target = op;
    if (op === 'deriveKey') {
      if (!checkSupport('get key length', additional, null)) return false;
      const kl = normalize('get key length', additional);
      length = ALG[kl.name].keyLength(kl);
      target = 'deriveBits';
    }
    return checkSupport(target, alg, length);
  }

  // ---------------------------------------------------------------- SubtleCrypto
  const run = (fn) => {
    try {
      return Promise.resolve(fn());
    } catch (e) {
      return Promise.reject(e);
    }
  };
  function checkKey(p, c, usage) {
    if (p.name !== c.alg.name) throw accessErr(`The key is not a ${p.name} key.`);
    if (!c.usages.includes(usage)) throw accessErr(`The key does not allow '${usage}'.`);
  }
  function importKeyOp(format, data, p, extractable, usages) {
    const r = ALG[p.name].importKey(format, data, p, usages, extractable);
    if (r.type !== 'public' && usages.length === 0) throw syntaxErr();
    return makeKey({ type: r.type, extractable, alg: r.alg, usages: ordered(usages), secret: r.secret, h: r.h });
  }
  function exportKeyOp(format, c) {
    const A = ALG[c.alg.name];
    if (!A.exportKey) throw notSupported(`${c.alg.name} keys can't be exported.`);
    if (!c.extractable) throw accessErr('The key is not extractable.');
    return A.exportKey(format, c);
  }
  function cipher(op, algorithm, key, data) {
    const alg = algorithmIdentifier(algorithm);
    const k = cryptoKey(key, 'key');
    const d = bufferSource(data, 'data');
    const p = normalize(op, alg);
    const bytes = copyBytes(d);
    const c = core(k);
    checkKey(p, c, op);
    return ALG[p.name][op](p, c, bytes);
  }

  class SubtleCrypto {
    constructor() { throw new TypeError('Illegal constructor'); }
    encrypt(algorithm, key, data) { return run(() => cipher('encrypt', algorithm, key, data)); }
    decrypt(algorithm, key, data) { return run(() => cipher('decrypt', algorithm, key, data)); }
    sign(algorithm, key, data) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const k = cryptoKey(key, 'key');
        const d = bufferSource(data, 'data');
        const p = normalize('sign', alg);
        const bytes = copyBytes(d);
        const c = core(k);
        checkKey(p, c, 'sign');
        return ALG[p.name].sign(p, c, bytes);
      });
    }
    verify(algorithm, key, signature, data) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const k = cryptoKey(key, 'key');
        const s = bufferSource(signature, 'signature');
        const d = bufferSource(data, 'data');
        const p = normalize('verify', alg);
        const sig = copyBytes(s);
        const bytes = copyBytes(d);
        const c = core(k);
        checkKey(p, c, 'verify');
        return ALG[p.name].verify(p, c, sig, bytes);
      });
    }
    digest(algorithm, data) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const d = bufferSource(data, 'data');
        const p = normalize('digest', alg);
        const bytes = copyBytes(d);
        return XOF[p.name] ? XOF[p.name](p, bytes) : N.wcDigest(p.name, bytes);
      });
    }
    generateKey(algorithm, extractable, keyUsages) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalize('generateKey', alg);
        const result = ALG[p.name].generate(p, ext, usages);
        if (records.has(result)) {
          const c = core(result);
          if (c.type !== 'public' && c.usages.length === 0) throw syntaxErr();
        } else if (core(result.privateKey).usages.length === 0) throw syntaxErr();
        return result;
      });
    }
    deriveKey(algorithm, baseKey, derivedKeyType, extractable, keyUsages) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const k = cryptoKey(baseKey, 'baseKey');
        const type = algorithmIdentifier(derivedKeyType);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalize('deriveBits', alg);
        const imp = normalize('importKey', type);
        const len = normalize('get key length', type);
        const c = core(k);
        checkKey(p, c, 'deriveKey');
        const length = ALG[len.name].keyLength(len);
        const secret = ALG[p.name].deriveBits(p, c, length);
        return importKeyOp('raw', secret, imp, ext, usages);
      });
    }
    deriveBits(algorithm, baseKey, length) {
      return run(() => {
        const alg = algorithmIdentifier(algorithm);
        const k = cryptoKey(baseKey, 'baseKey');
        const len = length === undefined || length === null ? null : enforceRange(length, 0xffffffff, 'length');
        const p = normalize('deriveBits', alg);
        const c = core(k);
        checkKey(p, c, 'deriveBits');
        return ALG[p.name].deriveBits(p, c, len);
      });
    }
    importKey(format, keyData, algorithm, extractable, keyUsages) {
      return run(() => {
        const fmt = keyFormat(format);
        const kd = keyDataArg(keyData);
        const alg = algorithmIdentifier(algorithm);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalize('importKey', alg);
        let data;
        if (fmt === 'jwk') {
          if (!kd.jwk) throw new TypeError('The key data is not a JsonWebKey.');
          data = kd.jwk;
        } else {
          if (!kd.buffer) throw new TypeError(`The key data for the '${fmt}' format is not a BufferSource.`);
          data = copyBytes(kd.buffer);
        }
        return importKeyOp(fmt, data, p, ext, usages);
      });
    }
    exportKey(format, key) {
      return run(() => {
        const fmt = keyFormat(format);
        const k = cryptoKey(key, 'key');
        return exportKeyOp(fmt, core(k));
      });
    }
    wrapKey(format, key, wrappingKey, wrapAlgorithm) {
      return run(() => {
        const fmt = keyFormat(format);
        const k = cryptoKey(key, 'key');
        const wk = cryptoKey(wrappingKey, 'wrappingKey');
        const alg = algorithmIdentifier(wrapAlgorithm);
        const p = normalizeWrap('wrapKey', 'encrypt', alg);
        const wc = core(wk);
        checkKey(p, wc, 'wrapKey');
        let bytes = exportKeyOp(fmt, core(k));
        if (fmt === 'jwk') bytes = N.utf8Encode(JSON.stringify(bytes));
        return p.name === 'AES-KW' ? ALG[p.name].wrap(p, wc, bytes) : ALG[p.name].encrypt(p, wc, bytes);
      });
    }
    unwrapKey(format, wrappedKey, unwrappingKey, unwrapAlgorithm, unwrappedKeyAlgorithm, extractable, keyUsages) {
      return run(() => {
        const fmt = keyFormat(format);
        const w = bufferSource(wrappedKey, 'wrappedKey');
        const uk = cryptoKey(unwrappingKey, 'unwrappingKey');
        const alg = algorithmIdentifier(unwrapAlgorithm);
        const keyAlg = algorithmIdentifier(unwrappedKeyAlgorithm);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalizeWrap('unwrapKey', 'decrypt', alg);
        const imp = normalize('importKey', keyAlg);
        const wrapped = copyBytes(w);
        const uc = core(uk);
        checkKey(p, uc, 'unwrapKey');
        const bytes = p.name === 'AES-KW' ? ALG[p.name].unwrap(p, uc, wrapped) : ALG[p.name].decrypt(p, uc, wrapped);
        return importKeyOp(fmt, fmt === 'jwk' ? parseJwk(bytes) : bytes, imp, ext, usages);
      });
    }
  }
  for (const [name, fn] of Object.entries({
    encapsulateKey(encapsulationAlgorithm, encapsulationKey, sharedKeyAlgorithm, extractable, keyUsages) {
      return run(() => {
        const alg = algorithmIdentifier(encapsulationAlgorithm);
        const k = cryptoKey(encapsulationKey, 'encapsulationKey');
        const shared = algorithmIdentifier(sharedKeyAlgorithm);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalize('encapsulate', alg);
        const imp = normalize('importKey', shared);
        const c = core(k);
        checkKey(p, c, 'encapsulateKey');
        const r = ALG[p.name].encapsulate(p, c);
        return { sharedKey: importKeyOp('raw-secret', r.sharedKey, imp, ext, usages), ciphertext: r.ciphertext };
      });
    },
    encapsulateBits(encapsulationAlgorithm, encapsulationKey) {
      return run(() => {
        const alg = algorithmIdentifier(encapsulationAlgorithm);
        const k = cryptoKey(encapsulationKey, 'encapsulationKey');
        const p = normalize('encapsulate', alg);
        const c = core(k);
        checkKey(p, c, 'encapsulateBits');
        const r = ALG[p.name].encapsulate(p, c);
        return { sharedKey: r.sharedKey, ciphertext: r.ciphertext };
      });
    },
    decapsulateKey(decapsulationAlgorithm, decapsulationKey, ciphertext, sharedKeyAlgorithm, extractable, keyUsages) {
      return run(() => {
        const alg = algorithmIdentifier(decapsulationAlgorithm);
        const k = cryptoKey(decapsulationKey, 'decapsulationKey');
        const ct = bufferSource(ciphertext, 'ciphertext');
        const shared = algorithmIdentifier(sharedKeyAlgorithm);
        const ext = !!extractable;
        const usages = toUsages(keyUsages);
        const p = normalize('decapsulate', alg);
        const imp = normalize('importKey', shared);
        const bytes = copyBytes(ct);
        const c = core(k);
        checkKey(p, c, 'decapsulateKey');
        const secret = ALG[p.name].decapsulate(p, c, bytes);
        return importKeyOp('raw-secret', secret, imp, ext, usages);
      });
    },
    decapsulateBits(decapsulationAlgorithm, decapsulationKey, ciphertext) {
      return run(() => {
        const alg = algorithmIdentifier(decapsulationAlgorithm);
        const k = cryptoKey(decapsulationKey, 'decapsulationKey');
        const ct = bufferSource(ciphertext, 'ciphertext');
        const p = normalize('decapsulate', alg);
        const bytes = copyBytes(ct);
        const c = core(k);
        checkKey(p, c, 'decapsulateBits');
        return ALG[p.name].decapsulate(p, c, bytes);
      });
    },
    getPublicKey(key, keyUsages) {
      return run(() => {
        const k = cryptoKey(key, 'key');
        const usages = toUsages(keyUsages);
        const c = core(k);
        const A = ALG[c.alg.name];
        if (!A.pubUsages) throw notSupported(`${c.alg.name} keys have no public key.`);
        if (c.type !== 'private') throw accessErr('The key is not a private key.');
        checkUsages(usages, A.pubUsages);
        const h = A.publicOf ? A.publicOf(c) : N.wcPublicOf(c.h);
        return makeKey({ type: 'public', extractable: true, alg: c.alg, usages: ordered(usages), h });
      });
    },
  })) define(SubtleCrypto.prototype, name, fn);
  // static supports(operation, algorithm, optional length or additionalAlgorithm)
  define(SubtleCrypto, 'supports', function supports_(operation, algorithm) {
    if (arguments.length < 2) throw new TypeError(`Failed to execute 'supports' on 'SubtleCrypto': 2 arguments required, but only ${arguments.length} present.`);
    return supports(operation, algorithm, arguments[2]);
  });
  Object.defineProperty(SubtleCrypto.supports, 'name', { value: 'supports' });
  tag(SubtleCrypto, 'SubtleCrypto');
  const subtle = Object.create(SubtleCrypto.prototype);

  // ---------------------------------------------------------------- Crypto
  // The name of a typed array's type, of any realm; undefined for others.
  const arrayType = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(Uint8Array.prototype), Symbol.toStringTag).get;
  class Crypto {
    constructor() { throw new TypeError('Illegal constructor'); }
    get subtle() { return subtle; }
    getRandomValues(array) {
      if (!ArrayBuffer.isView(array) || isShared(array.buffer)) {
        throw new TypeError("Failed to execute 'getRandomValues' on 'Crypto': parameter 1 is not of type 'ArrayBufferView'.");
      }
      const type = arrayType.call(array) || 'DataView';
      if (type === 'DataView' || type.startsWith('Float')) {
        throw domErr('TypeMismatchError', `Failed to execute 'getRandomValues' on 'Crypto': The provided ArrayBufferView is of type '${type}', which is not an integer array type.`);
      }
      const n = array.byteLength;
      if (n > 65536) {
        throw domErr('QuotaExceededError', `Failed to execute 'getRandomValues' on 'Crypto': The ArrayBufferView's byte length (${n}) exceeds the number of bytes of entropy available via this API (65536).`);
      }
      if (n) new Uint8Array(array.buffer, array.byteOffset, n).set(new Uint8Array(N.wcRandom(n)));
      return array;
    }
    randomUUID() {
      const b = new Uint8Array(N.wcRandom(16));
      b[6] = (b[6] & 0x0f) | 0x40;
      b[8] = (b[8] & 0x3f) | 0x80;
      const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
      return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
    }
  }
  tag(Crypto, 'Crypto');
  const crypto = Object.create(Crypto.prototype);

  defineGlobal('Crypto', Crypto);
  defineGlobal('SubtleCrypto', SubtleCrypto);
  defineGlobal('CryptoKey', CryptoKey);
  Object.defineProperty(G, 'crypto', { get() { return crypto; }, enumerable: true, configurable: true }); // a readonly attribute
})
