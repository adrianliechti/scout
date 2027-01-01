(function (N) {
  'use strict';
  // Credential Management, WebAuthn and FedCM. A window can supply a
  // passkey provider (passkey.go). Without one a modal WebAuthn request
  // times out and a conditional one waits. [SecureContext] interfaces only.
  const G = globalThis;
  if (typeof Navigator !== 'function' || !G.navigator || !G.isSecureContext || typeof G.document !== 'object') return;
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const defineGlobal = (name, value) => define(G, name, value);
  const tag = (cls, name) =>
    Object.defineProperty(cls.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const KEY = {};
  const illegal = () => { throw new TypeError('Illegal constructor'); };
  const invalid = () => { throw new TypeError('Illegal invocation'); };
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const apply = Reflect.apply;
  const setTimeout_ = setTimeout, clearTimeout_ = clearTimeout;
  const later = (fn, ms = 0) => apply(setTimeout_, G, [fn, ms]);
  const native = (fn) => (N.nativeFn ? N.nativeFn(fn) : fn);
  const ctorMsg = (iface, msg) => `Failed to construct '${iface}': ${msg}`;
  const execMsg = (method, iface, msg) => `Failed to execute '${method}' on '${iface}': ${msg}`;
  const args = (n, have) => `${n} argument${n > 1 ? 's' : ''} required, but only ${have} present.`;
  const need = (a, n, prefix) => { if (a.length < n) throw new TypeError(prefix + args(n, a.length)); };
  const domError = (msg, name) => new DOMException(msg, name);
  const promise = (fn) => { try { return Promise.resolve(fn()); } catch (e) { return Promise.reject(e); } };
  const members = (proto, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) {
      Object.defineProperty(proto, k, d.get || d.set
        ? { get: d.get, set: d.set, enumerable: true, configurable: true }
        : { value: d.value, writable: true, enumerable: true, configurable: true });
    }
  };
  const statics = (cls, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) Object.defineProperty(cls, k, { value: d.value, writable: true, enumerable: true, configurable: true });
  };
  const iface = (cls, name) => { tag(cls, name); defineGlobal(name, cls); return cls; };
  const getters = (cls, map, keys) => {
    const m = {};
    for (const k of keys) Object.defineProperty(m, k, { get: { get [k]() { const s = map.get(this); if (!s) invalid(); return s[k]; } }.__lookupGetter__(k), enumerable: true, configurable: true });
    members(cls.prototype, m);
  };
  // read reads a dictionary member with WebIDL's message prefix.
  const readPrefix = (dict, key) => `Failed to read the '${key}' property from '${dict}': `;
  const requiredMember = (o, key, dict, prefix) => {
    const v = o[key];
    if (v === undefined) throw new TypeError(prefix + readPrefix(dict, key) + 'Required member is undefined.');
    return v;
  };
  const isBufferSource = (v) => v instanceof ArrayBuffer || ArrayBuffer.isView(v);
  const bytesOf = (v) => (v instanceof ArrayBuffer ? new Uint8Array(v) : new Uint8Array(v.buffer, v.byteOffset, v.byteLength));
  const bufferMember = (o, key, dict, prefix, required) => {
    const v = required ? requiredMember(o, key, dict, prefix) : o[key];
    if (v === undefined) return undefined;
    if (!isBufferSource(v)) throw new TypeError(prefix + readPrefix(dict, key) + "The provided value is not of type '(ArrayBuffer or ArrayBufferView)'.");
    return v;
  };
  const dict = (v, type, prefix) => {
    if (v !== undefined && v !== null && !isObject(v)) throw new TypeError(`${prefix}The provided value is not of type '${type}'.`);
    return v === undefined || v === null ? {} : v;
  };
  const B64URL = /^[A-Za-z0-9_-]*$/;
  // fromBase64url decodes base64url (padding optional), null if invalid.
  const fromBase64url = (s) => {
    s = String(s).replace(/=+$/, '');
    if (!B64URL.test(s) || s.length % 4 === 1) return null;
    const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (s.length % 4)) % 4));
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out.buffer;
  };

  // ---------------------------------------------------------------- relying party checks
  const host = () => (G.location ? G.location.hostname : '');
  const isIP = (h) => /^\d+\.\d+\.\d+\.\d+$/.test(h) || h.startsWith('[') || h.includes(':');
  const INVALID_DOMAIN = () => domError('This is an invalid domain.', 'SecurityError');
  const BAD_RP = () => domError('The relying party ID is not a registrable domain suffix of, nor equal to the current domain. Subsequently, an attempt to fetch the .well-known/webauthn resource of the claimed RP ID failed.', 'SecurityError');
  // rpCheck rejects an RP ID that is not the document's host or a suffix
  // of it; Chrome first tries the RP's related origins (a fetch).
  const rpOK = (rpId) => {
    const h = host();
    if (rpId === undefined) return true;
    const id = String(rpId).toLowerCase();
    return id === h || (h.endsWith('.' + id) && id.includes('.'));
  };
  const NOT_ALLOWED = () => domError('The operation either timed out or was not allowed. See: https://www.w3.org/TR/webauthn-2/#sctn-privacy-considerations-client.', 'NotAllowedError');
  // One WebAuthn request at a time.
  let pending = null;
  const pendingError = () => domError('A request is already pending.', 'OperationError');
  const authenticate = (options, signal, mediation) => new Promise((resolve, reject) => {
    const { timeout, rpId, request } = options;
    if (signal && signal.aborted) { reject(signal.reason); return; }
    if (isIP(host())) { reject(INVALID_DOMAIN()); return; }
    if (pending) { reject(pendingError()); return; }
    if ((!N.passkey || !request) && !rpOK(rpId)) { later(() => reject(BAD_RP()), 300); return; }
    if (N.passkey && !request) {
      reject(domError('This authenticator only supports saved passkeys.', 'NotSupportedError'));
      return;
    }
    if (N.passkey && (mediation === 'conditional' || mediation === 'silent')) {
      reject(domError('This authenticator requires a prompt.', 'NotSupportedError'));
      return;
    }
    const ms = timeout === undefined ? 600000 : Math.max(10000, Math.min(600000, timeout));
    const input = N.passkey && JSON.stringify(request);
    const req = {};
    pending = req;
    const done = (fn) => {
      if (pending !== req) return;
      pending = null;
      if (req.timer !== undefined) apply(clearTimeout_, G, [req.timer]);
      if (signal) signal.removeEventListener('abort', abort);
      fn();
    };
    const abort = () => done(() => { N.cancelPasskey?.(); reject(signal.reason); });
    if (signal) signal.addEventListener('abort', abort, { once: true });
    if (N.passkey) {
      N.passkey(input, ms).then(data => makeCredential(JSON.parse(data)))
        .then(value => done(() => resolve(value)), error => done(() => reject(error)));
    } else if (mediation !== 'conditional') {
      req.timer = later(() => done(() => reject(NOT_ALLOWED())), ms);
    }
  });

  // ---------------------------------------------------------------- Credential
  const CREDS = new WeakMap();
  class Credential { constructor(k) { if (k !== KEY) illegal(); } }
  getters(Credential, CREDS, ['id', 'type']);
  statics(Credential, { isConditionalMediationAvailable() { return Promise.resolve(false); } });
  iface(Credential, 'Credential');

  // PasswordCredential and FederatedCredential are made from data or from
  // a form; the browser saves none of them.
  const urlOf = (v, prefix) => {
    try { return new URL(String(v), G.document.baseURI).href; } catch (e) { throw new TypeError(`${prefix}'${v}' is not a valid URL.`); }
  };
  const credentialData = (o, iface, dictName) => {
    const prefix = ctorMsg(iface, '');
    const id = String(requiredMember(o, 'id', 'CredentialData', prefix));
    return { id, prefix };
  };
  const formData = (form) => {
    const out = {};
    for (const el of form.elements) {
      const ac = String(el.getAttribute('autocomplete') || '').toLowerCase().split(/\s+/);
      const v = el.value;
      if (ac.includes('username') && out.id === undefined) out.id = v;
      else if ((ac.includes('current-password') || ac.includes('new-password')) && out.password === undefined) out.password = v;
      else if (ac.includes('name') && out.name === undefined) out.name = v;
      else if (ac.includes('photo') && out.iconURL === undefined) out.iconURL = v;
    }
    return out;
  };
  class PasswordCredential extends Credential {
    constructor(data) {
      need(arguments, 1, ctorMsg('PasswordCredential', ''));
      let o;
      if (HTMLFormElement && data instanceof HTMLFormElement) {
        o = formData(data);
        if (!o.id) throw new TypeError(ctorMsg('PasswordCredential', "'id' must not be empty."));
        if (!o.password) throw new TypeError(ctorMsg('PasswordCredential', "'password' must not be empty."));
      } else {
        o = dict(data, '(PasswordCredentialData or HTMLFormElement)', ctorMsg('PasswordCredential', ''));
        requiredMember(o, 'id', 'CredentialData', ctorMsg('PasswordCredential', ''));
        requiredMember(o, 'password', 'PasswordCredentialData', ctorMsg('PasswordCredential', ''));
        if (String(o.id) === '') throw new TypeError(ctorMsg('PasswordCredential', "'id' must not be empty."));
        if (String(o.password) === '') throw new TypeError(ctorMsg('PasswordCredential', "'password' must not be empty."));
      }
      super(KEY);
      const iconURL = o.iconURL === undefined || o.iconURL === '' ? '' : urlOf(o.iconURL, ctorMsg('PasswordCredential', ''));
      const s = { id: String(o.id), type: 'password', password: String(o.password), name: o.name === undefined ? '' : String(o.name), iconURL };
      CREDS.set(this, s);
      PASSWORDS.set(this, s);
    }
  }
  const PASSWORDS = new WeakMap();
  getters(PasswordCredential, PASSWORDS, ['password', 'name', 'iconURL']);
  iface(PasswordCredential, 'PasswordCredential');
  const FEDERATED = new WeakMap();
  class FederatedCredential extends Credential {
    constructor(data) {
      const prefix = ctorMsg('FederatedCredential', '');
      need(arguments, 1, prefix);
      const o = dict(data, 'FederatedCredentialInit', prefix);
      requiredMember(o, 'id', 'CredentialData', prefix);
      const provider = requiredMember(o, 'provider', 'FederatedCredentialInit', prefix);
      if (String(o.id) === '') throw new TypeError(prefix + "'id' must not be empty.");
      let origin;
      try { origin = new URL(String(provider)).origin; } catch (e) { throw new TypeError(prefix + "'provider' must be a valid URL."); }
      super(KEY);
      const s = {
        id: String(o.id), type: 'federated', provider: origin, protocol: o.protocol === undefined ? '' : String(o.protocol),
        name: o.name === undefined ? '' : String(o.name), iconURL: o.iconURL === undefined || o.iconURL === '' ? '' : urlOf(o.iconURL, prefix),
      };
      CREDS.set(this, s);
      FEDERATED.set(this, s);
    }
  }
  getters(FederatedCredential, FEDERATED, ['provider', 'protocol', 'name', 'iconURL']);
  iface(FederatedCredential, 'FederatedCredential');

  // ---------------------------------------------------------------- WebAuthn
  const assertions = new WeakMap(), publicKeys = new WeakMap();
  class AuthenticatorResponse { constructor() { illegal(); } }
  getters(AuthenticatorResponse, assertions, ['clientDataJSON']);
  iface(AuthenticatorResponse, 'AuthenticatorResponse');
  class AuthenticatorAttestationResponse extends AuthenticatorResponse { constructor() { illegal(); super(); } }
  getters(AuthenticatorAttestationResponse, new WeakMap(), ['attestationObject']);
  members(AuthenticatorAttestationResponse.prototype, {
    getAuthenticatorData() { invalid(); }, getPublicKey() { invalid(); }, getPublicKeyAlgorithm() { invalid(); }, getTransports() { invalid(); },
  });
  iface(AuthenticatorAttestationResponse, 'AuthenticatorAttestationResponse');
  class AuthenticatorAssertionResponse extends AuthenticatorResponse { constructor() { illegal(); super(); } }
  getters(AuthenticatorAssertionResponse, assertions, ['authenticatorData', 'signature', 'userHandle']);
  iface(AuthenticatorAssertionResponse, 'AuthenticatorAssertionResponse');

  const base64url = buf => new Uint8Array(buf).toBase64({ alphabet: 'base64url', omitPadding: true });
  const decoded = text => Uint8Array.fromBase64(text).buffer;
  // Keep the response and its ArrayBuffers stable across reads.
  function makeCredential(data) {
    const response = Object.create(AuthenticatorAssertionResponse.prototype);
    assertions.set(response, {
      clientDataJSON: decoded(data.ClientDataJSON), authenticatorData: decoded(data.AuthenticatorData),
      signature: decoded(data.Signature), userHandle: data.UserHandle ? decoded(data.UserHandle) : null,
    });
    const rawId = decoded(data.ID), key = Object.create(PublicKeyCredential.prototype);
    CREDS.set(key, { id: base64url(rawId), type: 'public-key' });
    publicKeys.set(key, { rawId, response, authenticatorAttachment: data.Attachment || null });
    return key;
  }

  const CAPABILITIES = {
    conditionalCreate: true, conditionalGet: true, 'extension:appid': true, 'extension:appidExclude': true, 'extension:cmtgKey': false,
    'extension:credBlob': true, 'extension:credProps': true, 'extension:credentialProtectionPolicy': true, 'extension:crossDeviceFallbackUrl': false,
    'extension:enforceCredentialProtectionPolicy': true, 'extension:getCredBlob': true, 'extension:hmacCreateSecret': true, 'extension:largeBlob': true,
    'extension:minPinLength': true, 'extension:payment': false, 'extension:prf': true, hybridTransport: false, immediateGet: true,
    passkeyPlatformAuthenticator: false, relatedOrigins: true, signalAllAcceptedCredentials: true, signalCurrentUserDetails: true,
    signalUnknownCredential: true, userVerifyingPlatformAuthenticator: false,
  };
  // The JSON forms of the options: base64url strings become ArrayBuffers
  // and the result is the IDL dictionary (members sorted, defaults set).
  const sorted = (o) => Object.fromEntries(Object.keys(o).sort().map((k) => [k, o[k]]));
  const b64Member = (o, key, dictName, prefix, required) => {
    const v = required ? requiredMember(o, key, dictName, prefix) : o[key];
    if (v === undefined) return undefined;
    const b = fromBase64url(v);
    if (b === null) throw domError(`${prefix}Invalid base64url string for ${key}.`, 'EncodingError');
    return b;
  };
  const descriptorsJSON = (list, dictName, key, prefix) => (list === undefined ? [] : Array.from(list, (d) => {
    const x = dict(d, 'PublicKeyCredentialDescriptorJSON', prefix);
    const out = { id: b64Member(x, 'id', 'PublicKeyCredentialDescriptorJSON', prefix, true), type: String(requiredMember(x, 'type', 'PublicKeyCredentialDescriptorJSON', prefix)) };
    if (x.transports !== undefined) out.transports = Array.from(x.transports, String);
    return sorted(out);
  }));
  const selection = (a) => {
    if (a === undefined) return undefined;
    const o = { requireResidentKey: !!a.requireResidentKey, userVerification: a.userVerification === undefined ? 'preferred' : String(a.userVerification) };
    if (a.authenticatorAttachment !== undefined) o.authenticatorAttachment = String(a.authenticatorAttachment);
    if (a.residentKey !== undefined) o.residentKey = String(a.residentKey);
    return sorted(o);
  };
  const parseCreation = (json) => {
    const prefix = execMsg('parseCreationOptionsFromJSON', 'PublicKeyCredential', '');
    const D = 'PublicKeyCredentialCreationOptionsJSON';
    const o = dict(json, D, prefix);
    for (const k of ['challenge', 'pubKeyCredParams', 'rp', 'user']) requiredMember(o, k, D, prefix);
    const user = dict(o.user, 'PublicKeyCredentialUserEntityJSON', prefix);
    for (const k of ['displayName', 'id', 'name']) requiredMember(user, k, 'PublicKeyCredentialUserEntityJSON', prefix);
    const rp = dict(o.rp, 'PublicKeyCredentialRpEntity', prefix);
    requiredMember(rp, 'name', 'PublicKeyCredentialEntity', prefix);
    const out = {
      attestation: o.attestation === undefined ? 'none' : String(o.attestation),
      challenge: b64Member(o, 'challenge', D, prefix, true),
      excludeCredentials: descriptorsJSON(o.excludeCredentials, D, 'excludeCredentials', prefix),
      hints: o.hints === undefined ? [] : Array.from(o.hints, String),
      pubKeyCredParams: Array.from(o.pubKeyCredParams, (p) => sorted({ alg: Number(requiredMember(p, 'alg', 'PublicKeyCredentialParameters', prefix)), type: String(requiredMember(p, 'type', 'PublicKeyCredentialParameters', prefix)) })),
      rp: sorted(Object.assign({ name: String(rp.name) }, rp.id === undefined ? {} : { id: String(rp.id) })),
      user: { displayName: String(user.displayName), id: b64Member(user, 'id', 'PublicKeyCredentialUserEntityJSON', prefix, true), name: String(user.name) },
    };
    if (o.attestationFormats !== undefined) out.attestationFormats = Array.from(o.attestationFormats, String);
    if (o.authenticatorSelection !== undefined) out.authenticatorSelection = selection(o.authenticatorSelection);
    if (o.extensions !== undefined) out.extensions = Object.assign({}, o.extensions);
    if (o.timeout !== undefined) out.timeout = Number(o.timeout) >>> 0;
    return sorted(out);
  };
  const parseRequest = (json) => {
    const prefix = execMsg('parseRequestOptionsFromJSON', 'PublicKeyCredential', '');
    const D = 'PublicKeyCredentialRequestOptionsJSON';
    const o = dict(json, D, prefix);
    const out = {
      allowCredentials: descriptorsJSON(o.allowCredentials, D, 'allowCredentials', prefix),
      challenge: b64Member(o, 'challenge', D, prefix, true),
      hints: o.hints === undefined ? [] : Array.from(o.hints, String),
      userVerification: o.userVerification === undefined ? 'preferred' : String(o.userVerification),
    };
    if (o.extensions !== undefined) out.extensions = Object.assign({}, o.extensions);
    if (o.rpId !== undefined) out.rpId = String(o.rpId);
    if (o.timeout !== undefined) out.timeout = Number(o.timeout) >>> 0;
    return sorted(out);
  };
  // signal checks a signal API call: the RP ID and base64url ids; Chrome
  // then tells the authenticators, and there are none.
  const signal = (method, o, idKeys, listKey) => promise(() => {
    const prefix = execMsg(method, 'PublicKeyCredential', '');
    const D = { signalUnknownCredential: 'UnknownCredentialOptions', signalAllAcceptedCredentials: 'AllAcceptedCredentialsOptions', signalCurrentUserDetails: 'CurrentUserDetailsOptions' }[method];
    const x = dict(o, D, prefix);
    const rpId = String(requiredMember(x, 'rpId', D, prefix));
    for (const k of idKeys) {
      const v = requiredMember(x, k, D, prefix);
      if (fromBase64url(v) === null) throw new TypeError(`${prefix}Invalid base64url string for ${k}.`);
    }
    if (listKey) for (const v of Array.from(requiredMember(x, listKey, D, prefix))) if (fromBase64url(v) === null) throw new TypeError(`${prefix}Invalid base64url string for ${listKey}.`);
    if (method === 'signalCurrentUserDetails') { requiredMember(x, 'name', D, prefix); requiredMember(x, 'displayName', D, prefix); }
    if (isIP(host())) throw INVALID_DOMAIN();
    if (pending) throw pendingError();
    if (!rpOK(rpId)) return new Promise((resolve, reject) => later(() => reject(BAD_RP()), 300));
    return undefined;
  });
  class PublicKeyCredential extends Credential { constructor() { illegal(); super(KEY); } }
  getters(PublicKeyCredential, publicKeys, ['rawId', 'response', 'authenticatorAttachment']);
  const keyState = self => publicKeys.get(self) || invalid();
  members(PublicKeyCredential.prototype, {
    getClientExtensionResults() { keyState(this); return {}; },
    toJSON() {
      const k = keyState(this), r = assertions.get(k.response);
      const response = { clientDataJSON: base64url(r.clientDataJSON), authenticatorData: base64url(r.authenticatorData),
        signature: base64url(r.signature) };
      if (r.userHandle) response.userHandle = base64url(r.userHandle);
      return { ...CREDS.get(this), rawId: base64url(k.rawId), response, authenticatorAttachment: k.authenticatorAttachment,
        clientExtensionResults: {} };
    },
  });
  statics(PublicKeyCredential, {
    getClientCapabilities() {
      const caps = { ...CAPABILITIES };
      if (N.passkey) {
        for (const key of Object.keys(caps)) caps[key] = false;
        caps.passkeyPlatformAuthenticator = caps.userVerifyingPlatformAuthenticator = N.passkeysAvailable();
      }
      return Promise.resolve(caps);
    },
    isConditionalMediationAvailable() { return Promise.resolve(!N.passkey); },
    isUserVerifyingPlatformAuthenticatorAvailable() { return Promise.resolve(N.passkeysAvailable?.() ?? false); },
    parseCreationOptionsFromJSON(options) { need(arguments, 1, execMsg('parseCreationOptionsFromJSON', 'PublicKeyCredential', '')); return parseCreation(options); },
    parseRequestOptionsFromJSON(options) { need(arguments, 1, execMsg('parseRequestOptionsFromJSON', 'PublicKeyCredential', '')); return parseRequest(options); },
    signalAllAcceptedCredentials(options) {
      if (!arguments.length) return Promise.reject(new TypeError(execMsg('signalAllAcceptedCredentials', 'PublicKeyCredential', args(1, 0))));
      return signal('signalAllAcceptedCredentials', options, ['userId'], 'allAcceptedCredentialIds');
    },
    signalCurrentUserDetails(options) {
      if (!arguments.length) return Promise.reject(new TypeError(execMsg('signalCurrentUserDetails', 'PublicKeyCredential', args(1, 0))));
      return signal('signalCurrentUserDetails', options, ['userId']);
    },
    signalUnknownCredential(options) {
      if (!arguments.length) return Promise.reject(new TypeError(execMsg('signalUnknownCredential', 'PublicKeyCredential', args(1, 0))));
      return signal('signalUnknownCredential', options, ['credentialId']);
    },
  });
  iface(PublicKeyCredential, 'PublicKeyCredential');

  // ---------------------------------------------------------------- FedCM
  const IDERR = new WeakMap();
  class IdentityCredentialError extends DOMException {
    constructor(message = undefined, options = undefined) {
      const o = dict(options, 'IdentityCredentialErrorInit', ctorMsg('IdentityCredentialError', ''));
      super(message === undefined ? '' : String(message), 'IdentityCredentialError');
      const error = o.error === undefined ? '' : String(o.error);
      // code is the deprecated name of error
      IDERR.set(this, { error, code: error, url: o.url === undefined ? '' : String(o.url) });
    }
  }
  getters(IdentityCredentialError, IDERR, ['code', 'error', 'url']);
  iface(IdentityCredentialError, 'IdentityCredentialError');
  const IDCREDS = new WeakMap();
  class IdentityCredential extends Credential { constructor() { illegal(); super(KEY); } }
  getters(IdentityCredential, IDCREDS, ['token', 'isAutoSelected', 'configURL']);
  // the identity provider cannot be reached
  statics(IdentityCredential, {
    disconnect(options) {
      return promise(() => {
        const prefix = execMsg('disconnect', 'IdentityCredential', '');
        need(arguments, 1, prefix);
        const o = dict(options, 'IdentityCredentialDisconnectOptions', prefix);
        for (const k of ['accountHint', 'configURL', 'clientId']) requiredMember(o, k, 'IdentityCredentialDisconnectOptions', prefix);
        return new Promise((resolve, reject) => later(() => reject(domError('Error disconnecting account.', 'NetworkError')), 300));
      });
    },
  });
  iface(IdentityCredential, 'IdentityCredential');
  class IdentityProvider { constructor() { illegal(); } }
  statics(IdentityProvider, {
    close() { return Promise.resolve(); },
    getUserInfo(config) {
      return promise(() => {
        const prefix = execMsg('getUserInfo', 'IdentityProvider', '');
        need(arguments, 1, prefix);
        const o = dict(config, 'IdentityProviderConfig', prefix);
        let origin;
        try { origin = new URL(String(requiredMember(o, 'configURL', 'IdentityProviderConfig', prefix)), G.document.baseURI).origin; } catch (e) { throw domError(prefix + 'Invalid configURL.', 'InvalidStateError'); }
        if (origin !== G.location.origin) throw domError('UserInfo request must be initiated from a frame that is the same origin with the provider.', 'InvalidStateError');
        return new Promise((resolve, reject) => later(() => reject(domError('Error retrieving user info.', 'NetworkError')), 300));
      });
    },
    resolve(token) {
      return promise(() => {
        need(arguments, 1, execMsg('resolve', 'IdentityProvider', ''));
        throw domError('Not called from a FedCM continuation popup.', 'NotAllowedError');
      });
    },
  });
  iface(IdentityProvider, 'IdentityProvider');

  // ---------------------------------------------------------------- CredentialsContainer
  const PK_CREATE = 'PublicKeyCredentialCreationOptions';
  const credentialIDs = (list, prefix) => Array.from(list === undefined ? [] : list, item => {
    const type = 'PublicKeyCredentialDescriptor';
    const d = dict(item, type, prefix);
    const id = bufferMember(d, 'id', type, prefix, true);
    if (String(requiredMember(d, 'type', type, prefix)) !== 'public-key')
      throw domError('Unsupported credential type.', 'NotSupportedError');
    return bytesOf(id).toBase64();
  });
  const verification = value => value === 'required' || value === 'discouraged' ? value : 'preferred';
  // creationOptions checks a public key creation as Chrome's bindings do
  // (required members in IDL order).
  const creationOptions = (pk, prefix) => {
    const p = prefix + readPrefix('CredentialCreationOptions', 'publicKey');
    const o = dict(pk, PK_CREATE, p);
    for (const k of ['challenge', 'pubKeyCredParams', 'rp', 'user']) requiredMember(o, k, PK_CREATE, p);
    bufferMember(o, 'challenge', PK_CREATE, p, true);
    const user = dict(o.user, 'PublicKeyCredentialUserEntity', p + readPrefix(PK_CREATE, 'user'));
    for (const k of ['displayName', 'id', 'name']) requiredMember(user, k, 'PublicKeyCredentialUserEntity', p + readPrefix(PK_CREATE, 'user'));
    bufferMember(user, 'id', 'PublicKeyCredentialUserEntity', p + readPrefix(PK_CREATE, 'user'), true);
    const rp = dict(o.rp, 'PublicKeyCredentialRpEntity', p + readPrefix(PK_CREATE, 'rp'));
    requiredMember(rp, 'name', 'PublicKeyCredentialEntity', p + readPrefix(PK_CREATE, 'rp'));
    for (const c of Array.from(o.pubKeyCredParams)) {
      requiredMember(c, 'alg', 'PublicKeyCredentialParameters', p + readPrefix(PK_CREATE, 'pubKeyCredParams'));
      requiredMember(c, 'type', 'PublicKeyCredentialParameters', p + readPrefix(PK_CREATE, 'pubKeyCredParams'));
    }
    const len = bytesOf(user.id).byteLength;
    if (len < 1 || len > 64) throw new TypeError(prefix + "User handle exceeds 64 bytes.");
    return { timeout: o.timeout === undefined ? undefined : Number(o.timeout) >>> 0, rpId: rp.id };
  };
  const requestOptions = (pk, prefix) => {
    const p = prefix + readPrefix('CredentialRequestOptions', 'publicKey');
    const o = dict(pk, 'PublicKeyCredentialRequestOptions', p);
    const challenge = bufferMember(o, 'challenge', 'PublicKeyCredentialRequestOptions', p, true);
    const rpId = o.rpId === undefined ? host() : String(o.rpId);
    return { timeout: o.timeout === undefined ? undefined : Number(o.timeout) >>> 0, rpId, request: N.passkey && {
      RPID: rpId, Challenge: bytesOf(challenge).toBase64(), IDs: credentialIDs(o.allowCredentials, p),
      Verification: verification(o.userVerification),
    } };
  };
  const signalOf = (o, prefix, dictName) => {
    if (o.signal === undefined) return null;
    if (!(o.signal instanceof AbortSignal)) throw new TypeError(prefix + readPrefix(dictName, 'signal') + "Failed to convert value to 'AbortSignal'.");
    return o.signal;
  };
  const MEDIATION = ['silent', 'optional', 'conditional', 'required'];
  const ONE_TYPE = () => domError("Only exactly one of 'password', 'federated', and 'publicKey' credential types are currently supported.", 'NotSupportedError');
  const own = new WeakSet();
  const container = (o) => (own.has(o) ? o : invalid());
  class CredentialsContainer { constructor(k) { if (k !== KEY) illegal(); own.add(this); } }
  members(CredentialsContainer.prototype, {
    create(options = undefined) {
      return promise(() => {
        container(this);
        const prefix = execMsg('create', 'CredentialsContainer', '');
        const o = dict(options, 'CredentialCreationOptions', prefix);
        if (o.mediation !== undefined && !MEDIATION.includes(String(o.mediation))) throw new TypeError(`${prefix}${readPrefix('CredentialCreationOptions', 'mediation')}The provided value '${o.mediation}' is not a valid enum value of type CredentialMediationRequirement.`);
        const sig = signalOf(o, prefix, 'CredentialCreationOptions');
        const kinds = ['federated', 'password', 'publicKey'].filter((k) => o[k] !== undefined);
        if (kinds.length !== 1) throw ONE_TYPE();
        if (sig && sig.aborted) throw sig.reason;
        if (kinds[0] === 'password') return new PasswordCredential(o.password);
        if (kinds[0] === 'federated') return new FederatedCredential(o.federated);
        return authenticate(creationOptions(o.publicKey, prefix), sig);
      });
    },
    get(options = undefined) {
      return promise(() => {
        container(this);
        const prefix = execMsg('get', 'CredentialsContainer', '');
        const o = dict(options, 'CredentialRequestOptions', prefix);
        const mediation = o.mediation === undefined ? 'optional' : String(o.mediation);
        if (!MEDIATION.includes(mediation)) throw new TypeError(`${prefix}${readPrefix('CredentialRequestOptions', 'mediation')}The provided value '${mediation}' is not a valid enum value of type CredentialMediationRequirement.`);
        const sig = signalOf(o, prefix, 'CredentialRequestOptions');
        if (o.publicKey !== undefined) {
          return authenticate(requestOptions(o.publicKey, prefix), sig, mediation);
        }
        if (o.identity !== undefined) {
          if (sig && sig.aborted) throw sig.reason;
          // the provider's configuration cannot be fetched
          return new Promise((resolve, reject) => later(() => reject(domError('Error retrieving a token.', 'NetworkError')), 300));
        }
        if (o.password || o.federated !== undefined) return null; // nothing saved
        throw domError('No credential type was specified in the request.', 'NotSupportedError');
      });
    },
    preventSilentAccess() { return promise(() => { container(this); }); },
    store(credential) {
      return promise(() => {
        container(this);
        need(arguments, 1, execMsg('store', 'CredentialsContainer', ''));
        if (!CREDS.has(credential)) throw new TypeError(execMsg('store', 'CredentialsContainer', "parameter 1 is not of type 'Credential'."));
        if (PASSWORDS.has(credential) || FEDERATED.has(credential)) return undefined;
        throw domError('Cannot store a credential of this type.', 'NotSupportedError');
      });
    },
  });
  iface(CredentialsContainer, 'CredentialsContainer');
  const credentials = new CredentialsContainer(KEY);
  const NP = Navigator.prototype;
  const isNavigator = (o) => (typeof N.implementsInterface === 'function' ? N.implementsInterface(o, 'Navigator') : o === G.navigator);
  Object.defineProperty(NP, 'credentials', {
    get: native(function () { if (!isNavigator(this)) invalid(); return credentials; }),
    set: undefined, enumerable: true, configurable: true,
  });
})
