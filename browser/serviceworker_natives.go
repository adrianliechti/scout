package browser

import (
	"net/url"
	"strings"

	"github.com/adrianliechti/scout/js"
)

// installServiceWorkerNatives adds the helpers serviceworker.js uses: for
// documents, navigator.serviceWorker and the registration and worker
// objects (their state lives in the browser's registry); in a service
// worker's realm, its global scope's members.
func (c *Context) installServiceWorkerNatives(n *js.Object) {
	vm := c.realm
	b := c.page.b
	set := func(name string, f js.Func) { _ = n.Set(name, newFn(vm, name, f)) }
	b.sw.mu.Lock()
	b.swInit()
	b.sw.mu.Unlock()

	// inactive rejects the call of a document that is no longer its
	// window's (closed, detached or navigated away): its loop may not run
	// again to settle a promise.
	inactive := func() (js.Value, bool) {
		if c.worker != nil || c.fullyActive() {
			return js.Value{}, false
		}
		p, _, reject := vm.NewPromise()
		reject(c.domExceptionValue("InvalidStateError", "The document is in an invalid state."))
		return p.Value(), true
	}
	// promise runs job off the loop and settles the returned promise with
	// its result (a registration id, a bool, ...) on the loop.
	promise := func(job func() (any, error)) js.Value {
		if v, ok := inactive(); ok {
			return v
		}
		p, resolve, reject := vm.NewPromise()
		go func() {
			v, err := job()
			c.page.post(func() {
				if c.disposed {
					return
				}
				if err != nil {
					reject(c.swErrorValue(err))
					return
				}
				resolve(loadValue(vm, v))
			})
		}()
		return p.Value()
	}
	// jobPromise runs a register or update job off the loop: the promise
	// settles when the job resolves it, before the new worker installs (its
	// updatefound and state changes follow on the loop), or with its error.
	jobPromise := func(job func(resolved func(*swRegistration)) error) js.Value {
		if v, ok := inactive(); ok {
			return v
		}
		p, resolve, reject := vm.NewPromise()
		go func() {
			err := job(func(reg *swRegistration) {
				snap := b.swSnapshot(reg) // in order with the change messages
				c.page.post(func() {
					if !c.disposed {
						resolve(loadValue(vm, snap))
					}
				})
			})
			if err != nil {
				c.page.post(func() {
					if !c.disposed {
						reject(c.swErrorValue(err))
					}
				})
			}
		}()
		return p.Value()
	}
	idOf := func(v *swVersion) any {
		if v == nil {
			return nil
		}
		return float64(v.id)
	}

	// Navigation preload, for documents and service workers:
	// swPreload(regId, op, value) changes it ("" or the error's name) and
	// swPreloadState(regId) reads it.
	set("swPreload", func(call *js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		r := b.swRegByID(toInt(call.Arg(0)))
		if r == nil || r.active == nil {
			return js.Str("InvalidStateError"), nil
		}
		switch call.String(1) {
		case "enable":
			r.preload = true
		case "disable":
			r.preload = false
		case "header":
			r.preloadHeader = call.String(2)
		}
		return js.Str(""), nil
	})
	set("swPreloadState", func(call *js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		r := b.swRegByID(toInt(call.Arg(0)))
		if r == nil {
			return js.Null, nil
		}
		return loadValue(vm, nobj([]string{"enabled", "headerValue"}, r.preload, r.preloadHeader)), nil
	})

	if c.worker != nil && c.worker.service != nil {
		c.installServiceWorkerScopeNatives(n, set, promise)
		return
	}
	// A document of a tab, in a secure context, can be a client.
	listed := false
	b.mu.Lock()
	listed = b.pages[c.page.ID] == c.page
	b.mu.Unlock()
	o := c.origin()
	available := c.worker == nil && listed && (strings.HasPrefix(o, "https://") || strings.HasPrefix(o, "http://")) && c.isSecureContext()
	set("swAvailable", func(*js.Call) (js.Value, error) { return js.Bool(available), nil })
	if !available {
		return
	}
	b.sw.mu.Lock()
	b.sw.clients[c] = true
	b.sw.mu.Unlock()
	c.onDispose = append(c.onDispose, func() { b.swClientGone(c) })

	set("swRegister", func(call *js.Call) (js.Value, error) {
		script, scope, err := c.swRegisterURLs(call.String(0), call.Arg(1))
		if err == nil && !c.fullyActive() { // a closed or detached window's container
			err = &swError{"InvalidStateError", "Failed to register a ServiceWorker: The document is in an invalid state."}
		}
		if err != nil {
			p, _, reject := vm.NewPromise()
			reject(c.swErrorValue(err))
			return p.Value(), nil
		}
		module, uvc := call.String(2) == "module", call.String(3)
		key := c.storageKey()
		return jobPromise(func(resolved func(*swRegistration)) error {
			_, err := b.swRegisterJob(c, key, script, scope, module, uvc, false, resolved)
			return err
		}), nil
	})
	// later: the answer comes after the registry's messages already on the
	// loop, as Chrome's comes back over IPC
	later := func(v any) js.Value {
		if v, ok := inactive(); ok {
			return v
		}
		p, resolve, _ := vm.NewPromise()
		c.page.post(func() {
			if !c.disposed {
				resolve(loadValue(vm, v))
			}
		})
		return p.Value()
	}
	set("swGetRegistration", func(call *js.Call) (js.Value, error) {
		u, err := c.url.Parse(call.String(0))
		if err != nil || urlOrigin(u) != c.origin() {
			return later(nil), nil
		}
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		if r := b.swMatch(c.storageKey(), u.String()); r != nil {
			return later(b.swSnapshot(r)), nil
		}
		return later(nil), nil
	})
	set("swGetRegistrations", func(*js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		snaps := []any{}
		for _, r := range b.sw.regs {
			if r.key == c.storageKey() && !r.unregistered {
				snaps = append(snaps, b.swSnapshot(r))
			}
		}
		return later(snaps), nil
	})
	set("swReg", func(call *js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		r := b.swRegByID(toInt(call.Arg(0)))
		if r == nil {
			return js.Null, nil
		}
		return loadValue(vm, b.swSnapshot(r)), nil
	})
	set("swVersion", func(call *js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		v := b.sw.versions[toInt(call.Arg(0))]
		if v == nil {
			return js.Null, nil
		}
		return loadValue(vm, nobj([]string{"scriptURL", "state", "reg", "stamp"}, v.scriptURL, v.state, float64(v.reg.id), float64(b.sw.stamp))), nil
	})
	set("swController", func(*js.Call) (js.Value, error) {
		// what the loop has heard: it changes with controllerchange
		return loadValue(vm, idOf(c.swControllerSeen)), nil
	})
	set("swReadyReg", func(*js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		if r := b.swMatch(c.storageKey(), c.url.String()); r != nil && r.active != nil {
			return js.Number(float64(r.id)), nil
		}
		return js.Null, nil
	})
	set("swUpdate", func(call *js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		r := b.swRegByID(toInt(call.Arg(0)))
		var script, scope *url.URL
		var module bool
		if r != nil {
			if n := r.newest(); n != nil {
				script, _ = url.Parse(n.scriptURL)
				module = n.module
			}
			scope, _ = url.Parse(r.scope)
		}
		uvc := ""
		if r != nil {
			uvc = r.updateViaCache
		}
		b.sw.mu.Unlock()
		key := c.storageKey()
		return jobPromise(func(resolved func(*swRegistration)) error {
			if r == nil {
				return &swError{"InvalidStateError", "Failed to update a ServiceWorker: The registration is not found."}
			}
			if script == nil || r.unregistered {
				return &swError{"InvalidStateError", "Failed to update a ServiceWorker for scope ('" + r.scope + "'): The registration is not found."}
			}
			_, err := b.swRegisterJob(c, key, script, scope, module, uvc, true, resolved)
			return err
		}), nil
	})
	set("swUnregister", func(call *js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		r := b.swRegByID(toInt(call.Arg(0)))
		b.sw.mu.Unlock()
		return promise(func() (any, error) {
			if r == nil || r.unregistered {
				return false, nil
			}
			b.swUnregister(r)
			return true, nil
		}), nil
	})
	// swPostToWorker(verId, data): a message for the version's realm.
	set("swDetached", func(*js.Call) (js.Value, error) { return js.Bool(!c.fullyActive()), nil })
	set("swPostToWorker", func(call *js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		v := b.sw.versions[toInt(call.Arg(0))]
		b.sw.mu.Unlock()
		if v == nil || v.host == nil || v.state == "redundant" {
			return js.Undefined, nil
		}
		data := storeValue(call.Arg(1))
		info := c.swClientInfo()
		origin := c.origin()
		v.host.post(func() {
			if v.ctx == nil || v.ctx.disposed {
				return
			}
			if fn, ok := assertFunction(jsGet(v.ctx.native, "swDispatch")); ok {
				_, _ = v.ctx.Call(fn, js.Undefined, js.Str("message"), js.Number(0), loadValue(v.ctx.realm, nobj([]string{"data", "origin", "client"}, data, origin, info)))
			}
		})
		return js.Undefined, nil
	})
}

// installServiceWorkerScopeNatives adds the helpers of a service worker's
// realm (ServiceWorkerGlobalScope).
func (c *Context) installServiceWorkerScopeNatives(n *js.Object, set func(string, js.Func), promise func(func() (any, error)) js.Value) {
	vm := c.realm
	b := c.page.b
	v := c.worker.service
	set("swSelf", func(*js.Call) (js.Value, error) {
		return loadValue(vm, nobj([]string{"reg", "version", "scope", "scriptURL"}, float64(v.reg.id), float64(v.id), v.reg.scope, v.scriptURL)), nil
	})
	set("swRegInfo", func(*js.Call) (js.Value, error) {
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		r := v.reg
		ver := func(x *swVersion) any {
			if x == nil {
				return nil
			}
			return nobj([]string{"id", "scriptURL", "state"}, float64(x.id), x.scriptURL, x.state)
		}
		return loadValue(vm, nobj([]string{"installing", "waiting", "active", "updateViaCache"}, ver(r.installing), ver(r.waiting), ver(r.active), r.updateViaCache)), nil
	})
	set("swDone", func(call *js.Call) (js.Value, error) {
		ev := swEvent{ok: call.Bool(1)}
		if r := call.Arg(2); !r.IsUndefined() {
			ev.resp = storeValue(r)
		}
		b.swEventDone(toInt(call.Arg(0)), ev)
		return js.Undefined, nil
	})
	set("swSkipWaiting", func(*js.Call) (js.Value, error) {
		return promise(func() (any, error) {
			b.sw.mu.Lock()
			v.skipWaiting = true
			b.sw.mu.Unlock()
			go b.swTryActivate(v.reg)
			return storedUndefined, nil
		}), nil
	})
	set("swClients", func(call *js.Call) (js.Value, error) {
		includeUncontrolled := call.Bool(0)
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		var out []any
		for _, cl := range b.swClientsOf(v.reg.key, nil) {
			if !strings.HasPrefix(cl.url.String(), v.reg.scope) && !includeUncontrolled {
				continue
			}
			if !includeUncontrolled && cl.swController != v {
				continue
			}
			out = append(out, cl.swClientInfo())
		}
		return loadValue(vm, append([]any{}, out...)), nil
	})
	set("swClient", func(call *js.Call) (js.Value, error) {
		id := call.String(0)
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		for _, cl := range b.swClientsOf(v.reg.key, nil) {
			if cl.swID == id {
				return loadValue(vm, cl.swClientInfo()), nil
			}
		}
		return js.Undefined, nil
	})
	set("swClaim", func(*js.Call) (js.Value, error) {
		return promise(func() (any, error) {
			b.sw.mu.Lock()
			defer b.sw.mu.Unlock()
			if v.reg.active != v {
				return nil, &swError{"InvalidStateError", "Failed to execute 'claim' on 'Clients': Only the active worker can claim clients."}
			}
			for _, cl := range b.swClientsOf(v.reg.key, nil) {
				if cl.swController == v || !strings.HasPrefix(cl.url.String(), v.reg.scope) {
					continue
				}
				if r := b.swMatch(v.reg.key, cl.url.String()); r != v.reg {
					continue
				}
				cl.swController = v
				cl.swControllerChange(v)
			}
			return storedUndefined, nil
		}), nil
	})
	// swClientPost(clientId, data): a message for a client document.
	set("swClientPost", func(call *js.Call) (js.Value, error) {
		id := call.String(0)
		data := storeValue(call.Arg(1))
		b.sw.mu.Lock()
		defer b.sw.mu.Unlock()
		for _, cl := range b.swClientsOf(v.reg.key, nil) {
			if cl.swID == id {
				cl.swPost("message", data, float64(v.id), c.origin())
			}
		}
		return js.Undefined, nil
	})
}

// swClientInfo describes the document as a WindowClient.
func (c *Context) swClientInfo() any {
	frameType := "top-level"
	if c.fr != nil && c.fr.frame != nil && c.fr.frame.parent != nil {
		frameType = "nested"
	}
	return nobj([]string{"id", "url", "type", "frameType", "focused", "visibilityState"},
		c.swClientID(), c.url.String(), "window", frameType, true, "visible")
}

// swRegisterURLs checks register()'s script and scope URLs.
func (c *Context) swRegisterURLs(scriptArg string, scopeArg js.Value) (*url.URL, *url.URL, error) {
	script, err := c.baseURL().Parse(scriptArg)
	if err != nil {
		return nil, nil, &swError{"TypeError", "Failed to register a ServiceWorker: An invalid ServiceWorker script URL was provided ('" + scriptArg + "')."}
	}
	script.Fragment = ""
	if script.Scheme != "https" && script.Scheme != "http" {
		return nil, nil, &swError{"TypeError", "Failed to register a ServiceWorker: The URL protocol of the script ('" + script.String() + "') is not supported."}
	}
	if urlOrigin(script) != c.origin() {
		return nil, nil, &swError{"SecurityError", "Failed to register a ServiceWorker: The origin of the provided scriptURL ('" + urlOrigin(script) + "') does not match the current origin ('" + c.origin() + "')."}
	}
	var scope *url.URL
	if isNullish(scopeArg) {
		scope = script.ResolveReference(&url.URL{Path: "./"})
	} else if scope, err = c.baseURL().Parse(toStr(scopeArg)); err != nil {
		return nil, nil, &swError{"TypeError", "Failed to register a ServiceWorker: An invalid ServiceWorker scope URL was provided ('" + toStr(scopeArg) + "')."}
	}
	scope.Fragment = ""
	if scope.Scheme != "https" && scope.Scheme != "http" {
		return nil, nil, &swError{"TypeError", "Failed to register a ServiceWorker: The URL protocol of the scope ('" + scope.String() + "') is not supported."}
	}
	if urlOrigin(scope) != c.origin() {
		return nil, nil, &swError{"SecurityError", "Failed to register a ServiceWorker: The origin of the provided scope ('" + urlOrigin(scope) + "') does not match the current origin ('" + c.origin() + "')."}
	}
	return script, scope, nil
}

// swErrorValue is the rejection value for a service worker error.
func (c *Context) swErrorValue(err error) js.Value {
	e, ok := err.(*swError)
	if !ok {
		return c.realm.NewError(js.KindTypeError, err.Error()).Value()
	}
	if e.name == "TypeError" {
		return c.realm.NewError(js.KindTypeError, e.msg).Value()
	}
	return c.domExceptionValue(e.name, e.msg)
}
