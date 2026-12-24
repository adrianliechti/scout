package passwords

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// standIn puts a script in place of pass-cli, which prints what the tool
// does, going by its source (2.8.2). It logs its arguments.
func standIn(t *testing.T, script string) (p *proton, args func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script = "#!/bin/sh\necho \"$*\" >> '" + log + "'\n" + script
	if err := os.WriteFile(filepath.Join(dir, "pass-cli"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return &proton{run: runPassCLI}, func() string {
		data, _ := os.ReadFile(log)
		os.Remove(log)
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		slices.Sort(lines)
		return strings.Join(lines, "\n")
	}
}

const vaultList = `echo '{"vaults":[{"name":"Personal","vault_id":"v1","share_id":"-s1=="},{"name":"Work","vault_id":"v2","share_id":"s2"},{"name":"Odd","vault_id":"v3","share_id":"a/b"}]}'`

const itemLists = `case "$*" in
"vault list --output json") ` + vaultList + ` ;;
*--share-id=-s1==*) cat <<'JSON'
{"items":[
 {"id":"i1","share_id":"-s1==","vault_id":"v1","content":{"title":"Example","note":"a note","item_uuid":"u","content":{"Login":{
   "email":"ada@example.com","username":"","password":"hunter2","urls":["https://old.example.com","https://example.com"],"totp_uri":"otpauth://x","passkeys":[{"private":"key"}],
   "autofill_urls":[{"url":"https://example.com","mode":"Exact"},{"url":"https://example.com/no","mode":"Never"},{"url":"x","mode":"Later"}]}},"extra_fields":[]},
  "platform_specific":null,"state":"Active","flags":[],"create_time":"2026-01-01T00:00:00","pinned":false},
 {"id":"i2","share_id":"-s1==","vault_id":"v1","content":{"title":"Bare","content":{"Login":{"email":"","username":"ada","password":"","urls":[],"totp_uri":"","passkeys":[],"autofill_urls":[]}}}},
 {"id":"../i3","share_id":"-s1==","content":{"title":"Odd","content":{"Login":{}}}},
 {"id":"i4","share_id":"-s1==","content":{"title":"A note","content":"Note"}}
],"folders":[]}
JSON
;;
*--share-id=s2*) SECOND ;;
esac
`

func TestProtonLogins(t *testing.T) {
	p, args := standIn(t, strings.Replace(itemLists, "SECOND", `echo '{"items":[],"folders":[]}'`, 1))
	got, err := p.Logins(t.Context(), nil)
	want := []Login{
		{browser.Login{ID: "-s1==/i1", Title: "Example", Username: "ada@example.com", Email: "ada@example.com", Vault: "Personal", Password: true, Code: true},
			[]Rule{{"https://example.com", SameHost}, {"https://example.com/no", Never}, {"https://old.example.com", SameSite}}},
		{browser.Login{ID: "-s1==/i2", Title: "Bare", Username: "ada", Vault: "Personal"}, nil},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
	const list = " --filter-type login --filter-state active --show-secrets --output json"
	if got, want := args(), "item list --share-id=-s1=="+list+"\nitem list --share-id=s2"+list+"\nvault list --output json"; got != want {
		t.Errorf("ran\n%s\nwant\n%s", got, want)
	}
	if got, err := p.Logins(t.Context(), []string{"s2"}); err != nil || len(got) != 0 || strings.Contains(args(), "s1") {
		t.Errorf("one vault: %+v, %v", got, err)
	}
	if _, err := p.Logins(t.Context(), []string{"gone"}); err == nil {
		t.Error("read vaults that are not there")
	}

	// a vault that may not be read does not take the others with it
	p, _ = standIn(t, strings.Replace(itemLists, "SECOND", `echo "Error: hidden" >&2; exit 1`, 1))
	got, err = p.Logins(t.Context(), nil)
	if len(got) != 2 || err == nil || err.Error() != "Proton Pass could not read: Work." {
		t.Errorf("one unreadable: %d logins, %v", len(got), err)
	}
	p, _ = standIn(t, strings.Replace(itemLists, "SECOND", `echo "Session is locked. Please unlock" >&2; exit 1`, 1))
	if got, err = p.Logins(t.Context(), nil); got != nil || !errors.Is(err, ErrLocked) {
		t.Errorf("locked meanwhile: %d logins, %v", len(got), err)
	}
}

func TestProtonSecret(t *testing.T) {
	p, args := standIn(t, `case "$3" in */totp) echo 123456 ;; */empty/*) echo ;; *) printf ' p"w\\ \n' ;; esac`)
	if v, err := p.Secret(t.Context(), "-s1==/i1", browser.LoginPassword); v != ` p"w\ ` || err != nil {
		t.Errorf("password: %q, %v", v, err)
	}
	if v, err := p.Secret(t.Context(), "s/i", browser.LoginCode); v != "123456" || err != nil {
		t.Errorf("code: %q, %v", v, err)
	}
	if got, want := args(), "item view pass://-s1==/i1/password\nitem view pass://s/i/totp"; got != want {
		t.Errorf("ran\n%s\nwant\n%s", got, want)
	}
	if _, err := p.Secret(t.Context(), "s/empty", browser.LoginPassword); err == nil {
		t.Error("no password is one")
	}
	for _, id := range []string{"", "s", "s/", "s/i/note", "s/i?totp=uri", "s/i j"} {
		if _, err := p.Secret(t.Context(), id, browser.LoginPassword); err == nil {
			t.Errorf("fetched %q", id)
		}
	}
}

func TestProtonErrors(t *testing.T) {
	for _, tt := range []struct {
		script, want string
		locked       bool
	}{
		{`echo "Session is locked. Please unlock your session and try again." >&2; echo "Error: Error listing vaults" >&2; exit 1`, "pass-cli session unlock", true},
		{`echo "Error: This operation requires an authenticated client" >&2; exit 1`, "pass-cli login", true},
		{`echo "Your session has been invalidated and you have been logged out automatically." >&2; exit 1`, "pass-cli login", true},
		{`echo "error: unexpected argument '--show-secrets' found" >&2; exit 2`, "newer pass-cli", false},
		{`printf 'Error: Error listing vaults\n\nCaused by:\n    dns\n' >&2; exit 1`, "Proton Pass: Error listing vaults", false},
		{`exit 3`, "could not do that", false},
		{`echo 'secret garbage'`, "could not read what pass-cli printed", false},
	} {
		p, _ := standIn(t, tt.script)
		_, err := p.Vaults(t.Context())
		if err == nil || !strings.Contains(err.Error(), tt.want) || errors.Is(err, ErrLocked) != tt.locked || strings.Contains(err.Error(), "garbage") {
			t.Errorf("%s: got %v, want %q", tt.script, err, tt.want)
		}
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	if path := passCLI(); path != "" {
		t.Skipf("there is a pass-cli at %s", path)
	}
	if _, err := (&proton{run: runPassCLI}).Vaults(t.Context()); err == nil || !strings.Contains(err.Error(), "can’t find pass-cli") {
		t.Errorf("not installed: %v", err)
	}
}

func TestProtonGivesUp(t *testing.T) {
	p, _ := standIn(t, "exec sleep 20")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := p.Vaults(ctx); err == nil || !strings.Contains(err.Error(), "in time") || time.Since(start) > 5*time.Second {
		t.Errorf("after %v: %v", time.Since(start), err)
	}
}

// The places its installers use, for an app without the shell's PATH.
func TestFindPassCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("other places")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	bin := filepath.Join(home, ".local", "bin")
	os.MkdirAll(bin, 0o755)
	want := filepath.Join(bin, "pass-cli")
	os.WriteFile(want, nil, 0o644)
	if got := passCLI(); got == want {
		t.Error("found a file that cannot run")
	}
	os.Chmod(want, 0o755)
	if got := passCLI(); got != want {
		t.Errorf("found %q", got)
	}
}
