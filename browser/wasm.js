(function (N) {
  'use strict';
  // The WebAssembly namespace (wasm.go runs the modules on scout/wasm). The
  // natives take and give JavaScript values, which they convert to and from
  // WebAssembly's; modules, memories, tables, globals and tags they know by
  // handles, and exported functions are theirs.
  if (typeof N.wasmCompile !== 'function') return;
  const G = globalThis;
  const native = (fn) => fn; // builtin code: its functions read as native
  const isObject = (v) => v !== null && (typeof v === 'object' || typeof v === 'function');
  const define = (obj, name, value) =>
    Object.defineProperty(obj, name, { value, writable: true, configurable: true, enumerable: false });
  const tag = (C, name) => Object.defineProperty(C.prototype, Symbol.toStringTag, { value: name, configurable: true });
  const brand = (map, api, what) => (o) => {
    const s = isObject(o) ? map.get(o) : undefined;
    if (s === undefined) throw new TypeError(`${api}: Receiver is not a ${what}`);
    return s;
  };
  // members: enumerable methods and accessors, as WebIDL has them
  const members = (proto, obj) => {
    for (const [k, d] of Object.entries(Object.getOwnPropertyDescriptors(obj))) {
      if (d.get || d.set) Object.defineProperty(proto, k, { get: d.get && native(d.get), set: d.set && native(d.set), enumerable: true, configurable: true });
      else Object.defineProperty(proto, k, { value: native(d.value), writable: true, enumerable: true, configurable: true });
    }
  };
  const ctor = (C, length) => {
    Object.defineProperty(C, 'length', { value: length });
    Object.defineProperty(C, 'prototype', { writable: false, enumerable: false, configurable: false });
    return native(C);
  };
  const needNew = (nt, name) => { if (nt === undefined) throw new TypeError(`WebAssembly.${name} must be invoked with 'new'`); };

  // ---------------------------------------------------------------- errors
  const makeError = (name) => {
    const E = { [name]: function (message) {
      return Reflect.construct(Error, arguments, new.target === undefined ? E : new.target);
    } }[name];
    Object.setPrototypeOf(E, Error);
    const proto = Object.create(Error.prototype);
    define(proto, 'constructor', E);
    define(proto, 'name', name);
    define(proto, 'message', '');
    Object.defineProperty(E, 'prototype', { value: proto, writable: false, enumerable: false, configurable: false });
    Object.defineProperty(E, 'length', { value: 1 });
    return native(E);
  };
  const CompileError = makeError('CompileError');
  const LinkError = makeError('LinkError');
  const RuntimeError = makeError('RuntimeError');
  const SuspendError = makeError('SuspendError');
  const errors = { CompileError, LinkError, RuntimeError, SuspendError, TypeError, RangeError };
  // the RuntimeErrors of traps, which WebAssembly code cannot catch when
  // they come back to it through JavaScript
  const UNCATCHABLE = new WeakSet();
  N.wasmError = (kind, message) => {
    const e = new (errors[kind] || TypeError)(message);
    if (kind === 'RuntimeError') UNCATCHABLE.add(e);
    return e;
  };

  // ---------------------------------------------------------------- values
  const I32 = 0x7f, I64 = 0x7e, F32 = 0x7d, F64 = 0x7c, V128 = 0x7b, FUNCREF = 0x70, EXTERNREF = 0x6f;
  const typeCode = {
    i32: I32, i64: I64, f32: F32, f64: F64, v128: V128, anyfunc: FUNCREF, funcref: FUNCREF, externref: EXTERNREF,
    anyref: 0x6e, eqref: 0x6d, i31ref: 0x6c, structref: 0x6b, arrayref: 0x6a,
  };
  const isRef = (t) => t > 0xff || t < V128;
  // the options argument of what compiles: whether the module's imports of
  // wasm:js-string are the builtin functions, and the name of the module
  // that has the string constants (wasm_strings.go)
  const compileOptions = (o) => {
    if (!isObject(o)) return [false, undefined];
    const { builtins, importedStringConstants: constants } = o;
    return [isObject(builtins) && Array.from(builtins, String).includes('js-string'), typeof constants === 'string' ? constants : undefined];
  };
  // the values of a multi-value import's result
  N.wasmIterate = (ret, n) => {
    if (!isObject(ret) || typeof ret[Symbol.iterator] !== 'function') throw new TypeError('multi-return value must be iterable');
    const vals = Array.from(ret);
    if (vals.length !== n) throw new TypeError('multi-return length mismatch');
    return vals;
  };
  // the promise a Suspending import's result suspends a promising call on
  N.wasmPromise = (v) => Promise.resolve(v);

  // ---------------------------------------------------------------- Module
  const MOD = new WeakMap(); // Module -> handle
  const bytesOf = (src, api, what = 'Argument 0 must be a buffer source') => {
    if (isObject(src)) {
      const t = Object.prototype.toString.call(src);
      if (t === '[object ArrayBuffer]' || t === '[object SharedArrayBuffer]') return new Uint8Array(src).slice();
      if (ArrayBuffer.isView(src)) return new Uint8Array(src.buffer, src.byteOffset, src.byteLength).slice();
    }
    throw new TypeError(`${api}: ${what}`);
  };
  const moduleOf = (m, api, arg = 'Argument 0') => {
    const h = isObject(m) ? MOD.get(m) : undefined;
    if (h === undefined) throw new TypeError(`${api}: ${arg} must be a WebAssembly.Module`);
    return h;
  };
  const moduleFrom = (h) => { const m = Object.create(Module.prototype); MOD.set(m, h); return m; };
  const Module = ctor(function Module(bytes, options) {
    needNew(new.target, 'Module');
    const b = bytesOf(bytes, 'WebAssembly.Module()');
    MOD.set(this, N.wasmCompile(b, 'WebAssembly.Module()', ...compileOptions(options)));
  }, 1);
  members(Module, {
    imports(moduleObject) {
      const h = moduleOf(moduleObject, 'WebAssembly.Module.imports()');
      return N.wasmModuleImports(h).map(([module, name, kind]) => ({ module, name, kind }));
    },
    exports(moduleObject) {
      const h = moduleOf(moduleObject, 'WebAssembly.Module.exports()');
      return N.wasmModuleExports(h).map(([name, kind]) => ({ name, kind }));
    },
    customSections(moduleObject, sectionName) {
      const h = moduleOf(moduleObject, 'WebAssembly.Module.customSections()');
      if (sectionName === undefined) throw new TypeError('WebAssembly.Module.customSections(): Argument 1 is required');
      return N.wasmCustomSections(h, String(sectionName));
    },
  });
  Object.defineProperty(Module.customSections, 'length', { value: 2 });
  tag(Module, 'WebAssembly.Module');
  if (N.cloneSym) define(Module.prototype, N.cloneSym, function () { return moduleFrom(moduleOf(this, 'structuredClone')); });
  if (N.realmCloneSym && N.realmDecoders) {
    define(Module.prototype, N.realmCloneSym, function () { return { type: 'WebAssembly.Module', data: moduleOf(this, 'postMessage') }; });
    N.realmDecoders['WebAssembly.Module'] = (h) => moduleFrom(h);
  }

  // ---------------------------------------------------------------- Instance
  const INST = new WeakMap(); // Instance -> exports object
  const instantiate = (h, importObject, api) => {
    const imports = N.wasmModuleImports(h);
    if (importObject !== undefined && !isObject(importObject)) throw new TypeError(`${api}: Argument 1 must be an object`);
    if (imports.length && importObject === undefined) throw new TypeError(`${api}: Imports argument must be present and must be an object`);
    const args = imports.map(([module, name, kind, valtype, mutable, i]) => {
      const o = importObject[module];
      if (!isObject(o)) throw new TypeError(`${api}: Import #${i} "${module}": module is not an object or function`);
      const v = o[name];
      const link = (msg) => new LinkError(`${api}: Import #${i} "${module}" "${name}": ${msg}`);
      switch (kind) {
        case 'function':
          if (isObject(v) && SUS.has(v)) return { suspending: SUS.get(v) };
          if (typeof v !== 'function') throw link('function import requires a callable');
          return v;
        case 'memory':
          if (!MEM.has(v)) throw link('memory import must be a WebAssembly.Memory object');
          return MEM.get(v);
        case 'table':
          if (!TABLE.has(v)) throw link('table import requires a WebAssembly.Table');
          return TABLE.get(v).h;
        case 'global': {
          if (GLOBAL.has(v)) return GLOBAL.get(v).h;
          const t = valtype;
          if (!isRef(t) && typeof v !== 'number' && typeof v !== 'bigint') throw link('global import must be a number, valid Wasm reference, or WebAssembly.Global object');
          if (t === I64 && typeof v !== 'bigint') throw link('global import must be a BigInt value');
          if (!isRef(t) && t !== I64 && typeof v === 'bigint') throw link('global import must be a number');
          if (mutable) throw link('imported mutable global must be a WebAssembly.Global object');
          if (t === FUNCREF && v !== null && !N.wasmIsFunction(v)) throw link('imported funcref global must be null or a WebAssembly function');
          try {
            return N.wasmGlobalNew(t, false, v);
          } catch (e) {
            throw isRef(t) ? link(e.message.replace(/^.*?: /, '')) : e;
          }
        }
        default:
          if (!isObject(v) || !TAG.has(v)) throw link('tag import requires a WebAssembly.Tag');
          return TAG.get(v).h;
      }
    });
    const handles = N.wasmInstantiate(h, args, api);
    const exports = Object.create(null);
    N.wasmModuleExports(h).forEach(([name, kind], i) => {
      const eh = handles[i];
      let v;
      switch (kind) {
        case 'function': v = eh; break;
        case 'memory': v = memoryFor(eh); break;
        case 'table': v = tableFor(eh); break;
        case 'global': v = globalFor(eh); break;
        default: v = tagFor(eh);
      }
      Object.defineProperty(exports, name, { value: v, writable: false, enumerable: true, configurable: false });
    });
    return Object.freeze(exports);
  };
  const instanceFrom = (exports) => { const inst = Object.create(Instance.prototype); INST.set(inst, exports); return inst; };
  const Instance = ctor(function Instance(module, importObject) {
    needNew(new.target, 'Instance');
    const h = moduleOf(module, 'WebAssembly.Instance()');
    INST.set(this, instantiate(h, importObject, 'WebAssembly.Instance()'));
  }, 1);
  const instOf = brand(INST, 'WebAssembly.Instance.exports', 'WebAssembly.Instance');
  members(Instance.prototype, { get exports() { return instOf(this); } });
  tag(Instance, 'WebAssembly.Instance');

  // ---------------------------------------------------------------- Memory
  const MEM = new WeakMap(); // Memory -> handle
  const memories = new Map();
  const newMemory = (h) => {
    const m = Object.create(Memory.prototype);
    MEM.set(m, h);
    if (!memories.has(h)) memories.set(h, m);
    return m;
  };
  const memoryFor = (h) => memories.get(h) || newMemory(h);
  // EnforceRange for an unsigned long descriptor property
  const descriptorInt = (api, d, key, max, required) => {
    const v = d[key];
    if (v === undefined) {
      if (required) throw new TypeError(`${api}: Property '${key}' is required`);
      return undefined;
    }
    const n = Number(v);
    if (!Number.isFinite(n)) throw new TypeError(`${api}: Property '${key}' must be convertible to a valid number`);
    const i = Math.trunc(n);
    if (i < 0) throw new TypeError(`${api}: Property '${key}' must be non-negative`);
    if (i > max) throw new RangeError(`${api}: Property '${key}': value ${i} is above the upper bound ${max}`);
    return i;
  };
  const Memory = ctor(function Memory(descriptor) {
    needNew(new.target, 'Memory');
    const api = 'WebAssembly.Memory()';
    if (!isObject(descriptor)) throw new TypeError(`${api}: Argument 0 must be a memory descriptor`);
    const initial = descriptor.initial !== undefined ? descriptorInt(api, descriptor, 'initial', 65536, true) : descriptorInt(api, descriptor, 'minimum', 65536, true);
    const maximum = descriptorInt(api, descriptor, 'maximum', 65536, false);
    if (maximum !== undefined && maximum < initial) throw new RangeError(`${api}: Property 'maximum': value ${maximum} is below the lower bound ${initial}`);
    const shared = !!descriptor.shared;
    if (shared && maximum === undefined) throw new TypeError(`${api}: If shared is true, maximum property should be defined.`);
    const h = N.wasmMemNew(initial, maximum === undefined ? -1 : maximum, shared);
    MEM.set(this, h);
    memories.set(h, this);
  }, 1);
  const memOf = (api) => brand(MEM, api, 'WebAssembly.Memory');
  members(Memory.prototype, {
    grow(delta) {
      const h = memOf('WebAssembly.Memory.grow()')(this);
      const n = Number(delta);
      if (!Number.isFinite(n) || n < 0 || n > 0xffffffff) throw new TypeError('WebAssembly.Memory.grow(): Argument 0 must be convertible to a valid number');
      const prev = N.wasmMemGrow(h, Math.trunc(n));
      if (prev < 0) throw new RangeError('WebAssembly.Memory.grow(): Maximum memory size exceeded');
      return prev;
    },
    get buffer() { return N.wasmMemBuffer(memOf('WebAssembly.Memory.buffer')(this)); },
    toFixedLengthBuffer() { return N.wasmMemBuffer(memOf('WebAssembly.Memory.toFixedLengthBuffer()')(this)); },
    toResizableBuffer() {
      memOf('WebAssembly.Memory.toResizableBuffer()')(this);
      throw new TypeError('WebAssembly.Memory.toResizableBuffer(): resizable buffers are not supported for this memory');
    },
  });
  tag(Memory, 'WebAssembly.Memory');
  // A shared memory can be cloned where its buffer can, which goes along.
  const sharedHandle = (m) => {
    const h = memOf('postMessage')(m);
    if (!N.wasmMemShared(h)) throw new DOMException('#<Memory> could not be cloned.', 'DataCloneError');
    return h;
  };
  if (N.cloneSym) {
    define(Memory.prototype, N.cloneSym, function (clone) {
      const h = sharedHandle(this);
      clone(N.wasmMemBuffer(h));
      return newMemory(h);
    });
  }
  if (N.realmCloneSym && N.realmDecoders) {
    define(Memory.prototype, N.realmCloneSym, function () {
      const h = sharedHandle(this);
      return { type: 'WebAssembly.Memory', data: [h, N.wasmMemBuffer(h)] };
    });
    N.realmDecoders['WebAssembly.Memory'] = ([h]) => newMemory(h);
  }

  // ---------------------------------------------------------------- Table
  const TABLE = new WeakMap(); // Table -> { h, elem }
  const tables = new Map();
  const tableFor = (h) => {
    let t = tables.get(h);
    if (!t) { t = Object.create(Table.prototype); TABLE.set(t, { h, elem: N.wasmTableType(h) }); tables.set(h, t); }
    return t;
  };
  const defaultValue = (t) => (t === EXTERNREF ? undefined : isRef(t) ? null : t === I64 ? 0n : 0);
  const Table = ctor(function Table(descriptor, value) {
    needNew(new.target, 'Table');
    const api = 'WebAssembly.Table()';
    if (!isObject(descriptor)) throw new TypeError(`${api}: Argument 0 must be a table descriptor`);
    const elem = typeCode[String(descriptor.element)];
    if (elem === undefined || !isRef(elem)) throw new TypeError(`${api}: Descriptor property 'element' must be a WebAssembly reference type`);
    const initial = descriptor.initial !== undefined ? descriptorInt(api, descriptor, 'initial', 10000000, true) : descriptorInt(api, descriptor, 'minimum', 10000000, true);
    const maximum = descriptorInt(api, descriptor, 'maximum', 0xffffffff, false);
    if (maximum !== undefined && maximum < initial) throw new RangeError(`${api}: Property 'maximum': value ${maximum} is below the lower bound ${initial}`);
    const init = value === undefined ? defaultValue(elem) : value;
    const h = N.wasmTableNew(elem, initial, maximum === undefined ? -1 : maximum, init);
    TABLE.set(this, { h, elem });
    tables.set(h, this);
  }, 1);
  const tableOf = (api) => brand(TABLE, api, 'WebAssembly.Table');
  const index = (api, v) => {
    const n = Number(v);
    if (!Number.isFinite(n) || n < 0 || n > 0xffffffff) throw new TypeError(`${api}: Argument 0 must be convertible to a valid number`);
    return Math.trunc(n);
  };
  members(Table.prototype, {
    get length() { return N.wasmTableSize(tableOf('WebAssembly.Table.length')(this).h); },
    grow(delta, value) {
      const api = 'WebAssembly.Table.grow()';
      const t = tableOf(api)(this);
      const n = index(api, delta);
      const prev = N.wasmTableGrow(t.h, n, arguments.length < 2 ? defaultValue(t.elem) : value);
      if (prev < 0) throw new RangeError(`${api}: failed to grow table by ${n}`);
      return prev;
    },
    set(idx, value) {
      const api = 'WebAssembly.Table.set()';
      const t = tableOf(api)(this);
      const i = index(api, idx);
      const size = N.wasmTableSize(t.h);
      if (i >= size) throw new RangeError(`${api}: invalid address ${i} in ${N.wasmTypeName(t.elem)} table of size ${size}`);
      N.wasmTableSet(t.h, i, arguments.length < 2 ? defaultValue(t.elem) : value);
    },
    get(idx) {
      const api = 'WebAssembly.Table.get()';
      const t = tableOf(api)(this);
      const i = index(api, idx);
      const size = N.wasmTableSize(t.h);
      if (i >= size) throw new RangeError(`${api}: invalid address ${i} in ${N.wasmTypeName(t.elem)} table of size ${size}`);
      return N.wasmTableGet(t.h, i);
    },
  });
  tag(Table, 'WebAssembly.Table');

  // ---------------------------------------------------------------- Global
  const GLOBAL = new WeakMap(); // Global -> { h, type, mutable }
  const globals = new Map();
  const globalFor = (h) => {
    let g = globals.get(h);
    if (!g) {
      const [type, mutable] = N.wasmGlobalType(h);
      g = Object.create(Global.prototype);
      GLOBAL.set(g, { h, type, mutable });
      globals.set(h, g);
    }
    return g;
  };
  const Global = ctor(function Global(descriptor, v) {
    needNew(new.target, 'Global');
    const api = 'WebAssembly.Global()';
    if (!isObject(descriptor)) throw new TypeError(`${api}: Argument 0 must be a global descriptor`);
    const mutable = !!descriptor.mutable;
    const type = typeCode[String(descriptor.value)];
    if (type === undefined || type === V128) throw new TypeError(`${api}: Descriptor property 'value' must be a WebAssembly type`);
    const h = N.wasmGlobalNew(type, mutable, (isRef(type) ? arguments.length < 2 : v === undefined) ? defaultValue(type) : v);
    GLOBAL.set(this, { h, type, mutable });
    globals.set(h, this);
  }, 1);
  const globalOf = (api) => brand(GLOBAL, api, 'WebAssembly.Global');
  members(Global.prototype, {
    valueOf() { return N.wasmGlobalGet(globalOf('WebAssembly.Global.valueOf()')(this).h); },
    get value() { return N.wasmGlobalGet(globalOf('get WebAssembly.Global.value')(this).h); },
    set value(v) {
      const g = globalOf('set WebAssembly.Global.value')(this);
      if (!g.mutable) throw new TypeError("set WebAssembly.Global.value: Can't set the value of an immutable global.");
      N.wasmGlobalSet(g.h, v);
    },
  });
  tag(Global, 'WebAssembly.Global');

  // ---------------------------------------------------------------- Tag, Exception
  // A WebAssembly.Exception thrown into code is its tag's exception there;
  // one that code throws comes out as a WebAssembly.Exception (wasm.go).
  const TAG = new WeakMap(); // Tag -> { params, h }
  const tags = new Map(); // handle -> Tag
  const tagFor = (h) => {
    let t = tags.get(h);
    if (!t) {
      t = Object.create(Tag.prototype);
      TAG.set(t, { params: N.wasmTagParams(h), h });
      tags.set(h, t);
    }
    return t;
  };
  const Tag = ctor(function Tag(type) {
    needNew(new.target, 'Tag');
    if (!isObject(type)) throw new TypeError('WebAssembly.Tag(): Argument 0 must be a tag type');
    const ps = type.parameters;
    if (!isObject(ps)) throw new TypeError("WebAssembly.Tag(): Argument 0 must be a tag type with 'parameters'");
    const params = Array.from(ps, (p) => {
      const t = typeCode[String(p)];
      if (t === undefined) throw new TypeError('WebAssembly.Tag(): Argument 0 parameter type at index #0 must be a value type');
      return t;
    });
    const h = N.wasmTagNew(params);
    TAG.set(this, { params, h });
    tags.set(h, this);
  }, 1);
  tag(Tag, 'WebAssembly.Tag');
  const EXC = new WeakMap(); // Exception -> { tag, values, stack }
  const tagOf = (t, api) => {
    if (!isObject(t) || !TAG.has(t)) throw new TypeError(`${api}: Argument 0 must be a WebAssembly tag`);
    return TAG.get(t);
  };
  const Exception = ctor(function Exception(exceptionTag, payload, options) {
    needNew(new.target, 'Exception');
    const api = 'WebAssembly.Exception()';
    const t = tagOf(exceptionTag, api);
    if (!isObject(payload)) throw new TypeError(`${api}: Argument 1 must be an iterable object`);
    const vals = Array.from(payload);
    if (vals.length !== t.params.length) throw new TypeError(`${api}: Number of exception values does not match signature length`);
    const values = vals.map((v, i) => N.wasmValue(t.params[i], v));
    const traceStack = isObject(options) && !!options.traceStack;
    EXC.set(this, { tag: exceptionTag, values, stack: traceStack ? new Error().stack : undefined });
  }, 2);
  const excOf = (api) => brand(EXC, api, 'WebAssembly.Exception');
  members(Exception.prototype, {
    getArg(exceptionTag, idx) {
      const e = excOf('WebAssembly.Exception.getArg()')(this);
      tagOf(exceptionTag, 'WebAssembly.Exception.getArg()');
      if (exceptionTag !== e.tag) throw new TypeError('WebAssembly.Exception.getArg(): First argument does not match the exception tag');
      const i = Number(idx) >>> 0;
      if (i >= e.values.length) throw new RangeError('WebAssembly.Exception.getArg(): Index out of range');
      return e.values[i];
    },
    is(exceptionTag) {
      const e = excOf('WebAssembly.Exception.is()')(this);
      tagOf(exceptionTag, 'WebAssembly.Exception.is()');
      return exceptionTag === e.tag;
    },
    get stack() { return excOf('WebAssembly.Exception.stack')(this).stack; },
  });
  Object.defineProperty(Exception.prototype.getArg, 'length', { value: 2 });
  tag(Exception, 'WebAssembly.Exception');
  const JSTag = tagFor(N.wasmJSTag());
  // what wasm.go needs of a thrown value: 'trap' for a trap's error, the
  // tag's handle and the raw values of a WebAssembly.Exception, or null
  N.wasmExceptionInfo = (v) => {
    if (!isObject(v)) return null;
    if (UNCATCHABLE.has(v)) return 'trap';
    const e = EXC.get(v);
    if (e === undefined) return null;
    const t = TAG.get(e.tag);
    return [t.h, e.values];
  };
  // the WebAssembly.Exception of an exception that code threw
  N.wasmExceptionNew = (h, raw) => {
    const tag = tagFor(h);
    const t = TAG.get(tag);
    const e = Object.create(Exception.prototype);
    EXC.set(e, { tag, values: Array.from(raw), stack: undefined });
    return e;
  };

  // ---------------------------------------------------------------- JS Promise Integration
  // A Suspending import that returns a promise suspends the promising call
  // that reached it (wasm.go); promising() returns a promise of an
  // export's result.
  const SUS = new WeakMap(); // Suspending -> function
  const Suspending = ctor(function Suspending(target) {
    needNew(new.target, 'Suspending');
    if (typeof target !== 'function') throw new TypeError('WebAssembly.Suspending(): Argument 0 must be a function');
    SUS.set(this, target);
  }, 1);
  tag(Suspending, 'WebAssembly.Suspending');
  const promising = native({ promising(wasmFunc) {
    if (!N.wasmIsFunction(wasmFunc)) throw new TypeError('WebAssembly.promising(): Argument 0 must be a WebAssembly exported function');
    const f = function () { return N.wasmCallPromising(wasmFunc, arguments); };
    Object.defineProperty(f, 'length', { value: wasmFunc.length });
    return f;
  } }.promising);

  // ---------------------------------------------------------------- namespace functions
  const later = (fn) => new Promise((resolve) => resolve()).then(fn);
  const isModule = (v) => isObject(v) && MOD.has(v);
  const lengthOne = (f) => Object.defineProperty(f, 'length', { value: 1 });
  const validate = native({ validate(bytes, options) {
    return N.wasmValidate(bytesOf(bytes, 'WebAssembly.validate()'), ...compileOptions(options));
  } }.validate);
  const compile = native({ compile(bytes, options) {
    let b, opts;
    try {
      b = bytesOf(bytes, 'WebAssembly.compile()');
      opts = compileOptions(options);
    } catch (e) { return Promise.reject(e); }
    return N.wasmCompileAsync(b, 'WebAssembly.compile()', ...opts).then(moduleFrom);
  } }.compile);
  const instantiateFn = native({ instantiate(source, importObject, options) {
    const api = 'WebAssembly.instantiate()';
    if (importObject !== undefined && !isObject(importObject)) return Promise.reject(new TypeError(`${api}: Argument 1 must be an object`));
    if (isModule(source)) return later(() => instanceFrom(instantiate(MOD.get(source), importObject, api)));
    let b, opts;
    try {
      b = bytesOf(source, api, 'Argument 0 must be a buffer source or a WebAssembly.Module object');
      opts = compileOptions(options);
    } catch (e) { return Promise.reject(e); }
    return N.wasmCompileAsync(b, api, ...opts).then((h) => ({ module: moduleFrom(h), instance: instanceFrom(instantiate(h, importObject, api)) }));
  } }.instantiate);
  const streamBytes = (source, api) => Promise.resolve(source).then((r) => {
    if (!isObject(r) || Object.prototype.toString.call(r) !== '[object Response]') throw new TypeError(`${api}: Argument 0 must be provided and must be a Response`);
    const ct = String(r.headers.get('Content-Type') || '').split(';')[0].trim().toLowerCase();
    if (ct !== 'application/wasm') throw new TypeError(`${api}: Incorrect response MIME type. Expected 'application/wasm'.`);
    if (!r.ok) throw new TypeError(`${api}: HTTP status code is not ok`);
    if (r.bodyUsed) throw new TypeError(`${api}: Response body has already been used`);
    return r.arrayBuffer();
  });
  const compileStreaming = native({ compileStreaming(source, options) {
    const api = 'WebAssembly.compileStreaming()';
    return streamBytes(source, api).then((ab) => N.wasmCompileAsync(new Uint8Array(ab), api, ...compileOptions(options))).then(moduleFrom);
  } }.compileStreaming);
  const instantiateStreaming = native({ instantiateStreaming(source, importObject, options) {
    const api = 'WebAssembly.instantiateStreaming()';
    if (importObject !== undefined && !isObject(importObject)) return Promise.reject(new TypeError(`${api}: Argument 1 must be an object`));
    return streamBytes(source, api).then((ab) => N.wasmCompileAsync(new Uint8Array(ab), api, ...compileOptions(options)))
      .then((h) => ({ module: moduleFrom(h), instance: instanceFrom(instantiate(h, importObject, api)) }));
  } }.instantiateStreaming);

  for (const f of [validate, compile, instantiateFn, compileStreaming, instantiateStreaming]) lengthOne(f);

  // the namespace, in Chrome's order
  const WebAssembly = {};
  const fns = { compile, validate, instantiate: instantiateFn };
  for (const k of ['compile', 'validate', 'instantiate']) Object.defineProperty(WebAssembly, k, { value: fns[k], writable: true, enumerable: true, configurable: true });
  for (const [k, v] of [['Module', Module], ['Instance', Instance], ['Table', Table], ['Memory', Memory], ['Global', Global], ['Tag', Tag]]) define(WebAssembly, k, v);
  Object.defineProperty(WebAssembly, 'JSTag', { value: JSTag, writable: false, enumerable: false, configurable: false });
  for (const [k, v] of [['Exception', Exception], ['CompileError', CompileError], ['LinkError', LinkError], ['RuntimeError', RuntimeError]]) define(WebAssembly, k, v);
  Object.defineProperty(WebAssembly, 'compileStreaming', { value: compileStreaming, writable: true, enumerable: true, configurable: true });
  Object.defineProperty(WebAssembly, 'instantiateStreaming', { value: instantiateStreaming, writable: true, enumerable: true, configurable: true });
  define(WebAssembly, 'Suspending', Suspending);
  Object.defineProperty(WebAssembly, 'promising', { value: promising, writable: true, enumerable: true, configurable: true });
  define(WebAssembly, 'SuspendError', SuspendError);
  Object.defineProperty(WebAssembly, Symbol.toStringTag, { value: 'WebAssembly', configurable: true });
  define(G, 'WebAssembly', WebAssembly);
})
