package main

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/passwords"
)

func TestPasskeyConfirmation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	// No authenticators are contacted. Fail if a selection or a cancellation
	// is mistaken for consent to read the underlying credential.
	script := `#!/bin/sh
case "$1 $2" in
"vault list") echo '{"vaults":[{"name":"Personal","share_id":"s"}]}' ;;
"item list") echo '{"items":[{"id":"i","share_id":"s","content":{"content":{"Login":{"passkeys":[{"rp_id":"id.dihei.ai","credential_id":[1],"user_name":"Ada"}]}}}}]}' ;;
*) echo "unexpected" > "` + filepath.Join(dir, "unexpected") + `"; exit 1 ;;
esac`
	if err := os.WriteFile(filepath.Join(dir, "pass-cli"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	m := passwords.NewManager(t.Context())
	m.Use(passwords.Settings{Provider: "proton", Passkeys: true})
	for _, test := range []struct {
		verification string
		wantVerify   bool
	}{
		{"required", true},
		{"preferred", false},
		{"discouraged", false},
	} {
		t.Run(test.verification, func(t *testing.T) {
			r := browser.PasskeyRequest{Origin: "https://id.dihei.ai", RPID: "id.dihei.ai", Verification: test.verification}
			prompts := 0
			_, err := requestPasskey(t.Context(), m, r, func(ctx context.Context, p passkeyPrompt) (passwords.PasskeyChoice, error) {
				prompts++
				if p.Origin != r.Origin || p.RPID != r.RPID || p.Verify != test.wantVerify || len(p.Choices) != 1 || p.Choices[0].Username != "Ada" {
					t.Fatal("wrong prompt")
				}
				return passwords.PasskeyChoice{}, context.Canceled
			})
			if !errors.Is(err, context.Canceled) || prompts != 1 {
				t.Fatalf("cancel: %v, %d prompts", err, prompts)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "unexpected")); !os.IsNotExist(err) {
		t.Fatal("unexpected item fetch")
	}
}

func TestMacPasskeySettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SCOUT_PROFILE", dir)
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "pass-cli"), []byte("#!/bin/sh\necho '{\"vaults\":[],\"items\":[]}'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	a, shutdown := application("scout://settings", nil)
	defer shutdown()
	server := httptest.NewServer(a)
	defer server.Close()
	b := browser.New(browser.Options{})
	defer b.Close()
	w := openWindowPage(t, b, server.URL)
	const item = settingsDoc + `?.getElementById('passkeys')`
	w.wait("Proton passkeys hidden by default", `!!`+item+`?.closest('[hidden]')`, "true")
	w.eval(settingsDoc + `.getElementById('passwords').click();` + settingsDoc + `.querySelector('#provider [value=proton]').click(); 0`)
	w.wait("passkeys enabled for Proton", item+`?.checked && !`+item+`.closest('[hidden]')`, "true")
	w.eval(item + `.click(); 0`)
	w.wait("disable Proton passkeys", item+`?.checked`, "false")
	for until := time.Now().Add(5 * time.Second); a.prefs.current.Load().Revision < 2; {
		if time.Now().After(until) {
			t.Fatal("passkey setting was not saved")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.prefs.current.Load().Passwords.Provider != "proton" || a.prefs.passwords.PasskeysEnabled() {
		t.Fatal("could not disable passkeys independently of Proton logins")
	}
}
