package main

/*
#cgo LDFLAGS: -framework LocalAuthentication
#include <stdlib.h>
#include <stdint.h>
void ScoutRequestPasskey(uintptr_t token, uintptr_t window, const char *json);
void ScoutCancelPasskey(uintptr_t token);
*/
import "C"

import (
	"context"
	"encoding/json/v2"
	"errors"
	"runtime/cgo"
	"unsafe"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/passwords"
)

var _ browser.PasskeyProvider = (*view)(nil)

func (v *view) PasskeysAvailable() bool {
	return v.app.prefs != nil && v.app.prefs.passwords.PasskeysEnabled()
}

func (v *view) Passkey(ctx context.Context, r browser.PasskeyRequest) (browser.PasskeyCredential, error) {
	owner := v.owner.Load()
	if owner == nil || v.app.prefs == nil {
		return browser.PasskeyCredential{}, context.Canceled
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(owner.ctx, cancel)()
	result, err := requestPasskey(ctx, v.app.prefs.passwords, r, func(ctx context.Context, p passkeyPrompt) (passwords.PasskeyChoice, error) {
		w, _ := v.app.nativeWindow(owner.id).(*shell.Window)
		if w == nil || owner.ctx.Err() != nil {
			return passwords.PasskeyChoice{}, context.Canceled
		}
		return nativePasskey(ctx, w.Handle(), p)
	})
	if owner.ctx.Err() != nil || v.owner.Load() != owner {
		return browser.PasskeyCredential{}, context.Canceled
	}
	return result, err
}

// Only site and account labels go to the window. No part of the prompt
// is in the document, accessible to its script or painted by the page.
type passkeyPrompt struct {
	Origin, RPID string
	Verify       bool
	Choices      []passwords.Passkey
	Message      string // no matching passkey, or the manager could not use it
}

func requestPasskey(ctx context.Context, manager *passwords.Manager, r browser.PasskeyRequest,
	prompt func(context.Context, passkeyPrompt) (passwords.PasskeyChoice, error)) (browser.PasskeyCredential, error) {
	p := passkeyPrompt{Origin: r.Origin, RPID: r.RPID, Verify: r.Verification == "required"}
	result, err := manager.UsePasskey(ctx, r, func(ctx context.Context, keys []passwords.Passkey) (passwords.PasskeyChoice, error) {
		p.Choices = keys
		return prompt(ctx, p)
	})
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) || !r.UserActivated && len(p.Choices) == 0 {
		return result, err
	}
	p.Choices = nil
	switch {
	case !manager.PasskeysEnabled():
		p.Message = "To use a saved passkey, choose Proton Pass and enable passkeys in Settings → Passwords."
	case errors.Is(err, passwords.ErrNoPasskey):
		p.Message = "No matching passkey was found. Check the vaults selected in Settings → Passwords. If Proton Pass is locked, run “pass-cli session unlock” in Terminal."
	case errors.Is(err, passwords.ErrLocked):
		p.Message = err.Error()
	default:
		p.Message = "Scout couldn’t use this passkey. Check that it’s still available in Proton Pass and that pass-cli is up to date."
	}
	_, _ = prompt(ctx, p)
	return result, err
}

func nativePasskey(ctx context.Context, window uintptr, p passkeyPrompt) (passwords.PasskeyChoice, error) {
	var none passwords.PasskeyChoice
	if window == 0 || ctx.Err() != nil {
		return none, context.Canceled
	}
	data, err := json.Marshal(p)
	if err != nil {
		return none, err
	}
	str := C.CString(string(data))
	defer C.free(unsafe.Pointer(str))
	done := make(chan passwords.PasskeyChoice, 1)
	token := C.uintptr_t(cgo.NewHandle(done))
	C.ScoutRequestPasskey(token, C.uintptr_t(window), str)
	select {
	case choice := <-done:
		if choice.Index < 0 {
			return none, context.Canceled
		}
		return choice, nil
	case <-ctx.Done():
		C.ScoutCancelPasskey(token)
		return none, ctx.Err()
	}
}

//export ScoutPasskeyDone
func ScoutPasskeyDone(token C.uintptr_t, index, verified C.int) {
	h := cgo.Handle(token)
	defer h.Delete()
	h.Value().(chan passwords.PasskeyChoice) <- passwords.PasskeyChoice{Index: int(index), Verified: verified != 0}
}
