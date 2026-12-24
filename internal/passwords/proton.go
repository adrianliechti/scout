package passwords

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/scout/browser"
)

// proton is Proton Pass, by its command-line tool pass-cli. The tool keeps
// the session: the user signs in and unlocks it in a terminal. Nothing
// secret is in the arguments, which other programs of the user can see, and
// neither is what it prints ever logged.
type proton struct {
	// run runs pass-cli and has read take its output.
	run func(ctx context.Context, args []string, read func(io.Reader) error) error
}

// protonParallel bounds how many vaults are read at once.
const protonParallel = 4

func (p *proton) Vaults(ctx context.Context) ([]Vault, error) {
	var out struct {
		Vaults []struct {
			Name    string `json:"name"`
			ShareID string `json:"share_id"`
		} `json:"vaults"`
	}
	err := p.run(ctx, []string{"vault", "list", "--output", "json"}, func(r io.Reader) error {
		return json.UnmarshalRead(r, &out)
	})
	if err != nil {
		return nil, err
	}
	vaults := make([]Vault, 0, len(out.Vaults))
	for _, v := range out.Vaults {
		if protonID.MatchString(v.ShareID) {
			vaults = append(vaults, Vault{ID: v.ShareID, Name: v.Name})
		}
	}
	return vaults, nil
}

// protonID is what the IDs look like: base64url. They go into arguments,
// after --share-id= and in references, where one may start with a dash.
var protonID = regexp.MustCompile(`^[A-Za-z0-9_=-]+$`)

// secretSet is a string of which only whether there is one is kept.
type secretSet bool

func (s *secretSet) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	v, err := d.ReadValue()
	if err != nil {
		return err
	}
	*s = v.Kind() == '"' && len(v) > len(`""`)
	return nil
}

// protonItem is what the index takes of an item. The rest of the output,
// with the notes and the passkeys, is skipped as it is read.
type protonItem struct {
	ID      string `json:"id"`
	ShareID string `json:"share_id"`
	Content struct {
		Title   string        `json:"title"`
		Content protonContent `json:"content"`
	} `json:"content"`
}

type protonContent struct {
	Login *protonLogin `json:"Login"` // nil: of another kind
}

type protonLogin struct {
	Email        string    `json:"email"`
	Username     string    `json:"username"`
	Password     secretSet `json:"password"`
	TOTP         secretSet `json:"totp_uri"`
	URLs         []string  `json:"urls"`
	AutofillURLs []struct {
		URL  string `json:"url"`
		Mode string `json:"mode"`
	} `json:"autofill_urls"`
}

func (c *protonContent) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	if d.PeekKind() != '{' { // a kind without content is only its name
		return d.SkipValue()
	}
	type plain protonContent
	return json.UnmarshalDecode(d, (*plain)(c))
}

var protonModes = map[string]Mode{"Default": SameSite, "Exact": SameHost, "ExactPath": SamePath, "StartWith": PathStart,
	"Pattern": Glob, "RegularExpression": Regexp, "Never": Never}

func (p *proton) Logins(ctx context.Context, only []string) ([]Login, error) {
	vaults, err := p.Vaults(ctx)
	if err != nil {
		return nil, err
	}
	if len(only) > 0 {
		vaults = slices.DeleteFunc(vaults, func(v Vault) bool { return !slices.Contains(only, v.ID) })
		if len(vaults) == 0 {
			return nil, errors.New("The vaults chosen in Settings are no longer in Proton Pass.")
		}
	}
	logins, errs := make([][]Login, len(vaults)), make([]error, len(vaults))
	slots := make(chan struct{}, protonParallel)
	var wg sync.WaitGroup
	for i, v := range vaults {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			logins[i], errs[i] = p.vault(ctx, v)
		})
	}
	wg.Wait()
	var failed []string
	for i, err := range errs {
		switch {
		case err == nil:
		case errors.Is(err, ErrLocked) || len(vaults) == 1:
			return nil, err
		default:
			failed = append(failed, vaults[i].Name)
		}
	}
	all := slices.Concat(logins...)
	switch {
	case len(failed) == 0:
		return all, nil
	case len(failed) == len(vaults):
		return nil, errs[0]
	}
	return all, fmt.Errorf("Proton Pass could not read: %s.", strings.Join(failed, ", "))
}

func (p *proton) vault(ctx context.Context, v Vault) ([]Login, error) {
	var out struct {
		Items []protonItem `json:"items"`
	}
	// Only with its secrets does the list have the addresses.
	args := []string{"item", "list", "--share-id=" + v.ID, "--filter-type", "login", "--filter-state", "active", "--show-secrets", "--output", "json"}
	err := p.run(ctx, args, func(r io.Reader) error { return json.UnmarshalRead(r, &out) })
	if err != nil {
		return nil, err
	}
	var logins []Login
	for _, it := range out.Items {
		in := it.Content.Content.Login
		if in == nil || !protonID.MatchString(it.ID) || !protonID.MatchString(it.ShareID) {
			continue
		}
		l := Login{Login: browser.Login{ID: it.ShareID + "/" + it.ID, Title: it.Content.Title, Username: in.Username, Email: in.Email,
			Vault: v.Name, Password: bool(in.Password), Code: bool(in.TOTP)}}
		if l.Username == "" {
			l.Username = l.Email
		}
		ruled := map[string]bool{}
		for _, u := range in.AutofillURLs {
			// (a mode this does not know could mean fewer pages)
			if mode, ok := protonModes[u.Mode]; ok {
				l.Rules = append(l.Rules, Rule{u.URL, mode})
			}
			ruled[u.URL] = true
		}
		for _, u := range in.URLs { // of items saved before there were rules
			if !ruled[u] {
				l.Rules = append(l.Rules, Rule{u, SameSite})
			}
		}
		logins = append(logins, l)
	}
	return logins, nil
}

func (p *proton) Secret(ctx context.Context, id string, secret browser.LoginSecret) (string, error) {
	share, item, _ := strings.Cut(id, "/")
	if !protonID.MatchString(share) || !protonID.MatchString(item) {
		return "", errors.New("This login is no longer available.")
	}
	field, name := "password", "password"
	if secret == browser.LoginCode {
		field, name = "totp", "one-time code"
	}
	var out []byte
	err := p.run(ctx, []string{"item", "view", "pass://" + share + "/" + item + "/" + field}, func(r io.Reader) (err error) {
		out, err = io.ReadAll(io.LimitReader(r, 64<<10))
		return err
	})
	defer clear(out)
	if err != nil {
		return "", err
	}
	// println's line end, and no more: a password may end in a space
	v := strings.TrimSuffix(strings.TrimSuffix(string(out), "\n"), "\r")
	if v == "" {
		return "", fmt.Errorf("Proton Pass has no %s for this login.", name)
	}
	return v, nil
}

// runPassCLI runs pass-cli, without a shell.
func runPassCLI(ctx context.Context, args []string, read func(io.Reader) error) error {
	path := passCLI()
	if path == "" {
		return errors.New("Scout can’t find pass-cli, Proton Pass’s command-line tool. Install it, then try again.")
	}
	return runCommand(ctx, path, args, read)
}

func runCommand(ctx context.Context, path string, args []string, read func(io.Reader) error) error {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = 2 * time.Second
	hideConsole(cmd)
	stderr := &tail{max: 16 << 10}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errors.New("Scout could not run pass-cli.")
	}
	if err := cmd.Start(); err != nil {
		return errors.New("Scout could not run pass-cli.")
	}
	readErr := read(stdout)
	_, _ = io.Copy(io.Discard, stdout) // (it must be able to end)
	err = cmd.Wait()
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return errors.New("Proton Pass did not answer in time.")
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return protonError(stderr.String())
	case readErr != nil: // (whose text could quote the output)
		return errors.New("Scout could not read what pass-cli printed. It may need an update.")
	}
	return nil
}

// protonError puts what pass-cli says went wrong in words for the user.
func protonError(stderr string) error {
	has := func(texts ...string) bool {
		return slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(stderr, t) })
	}
	switch {
	case has("Session is locked", "SessionLocked"):
		return &userError{"Proton Pass is locked. Run “pass-cli session unlock” in a terminal, then try again.", ErrLocked}
	case has("requires an authenticated client", "session has been invalidated", "No session to resume"):
		return &userError{"Proton Pass is signed out. Run “pass-cli login” in a terminal, then try again.", ErrLocked}
	case has("unexpected argument '--show-secrets'"):
		return errors.New("Scout needs a newer pass-cli. Run “pass-cli update” in a terminal.")
	}
	for line := range strings.Lines(stderr) {
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), "Error: "); ok {
			if r := []rune(text); len(r) > 160 {
				text = string(r[:160]) + "…"
			}
			return fmt.Errorf("Proton Pass: %s", text)
		}
	}
	return errors.New("Proton Pass could not do that. Try pass-cli in a terminal.")
}

// tail keeps the end of what is written to it.
type tail struct {
	bytes.Buffer
	max int
}

func (t *tail) Write(p []byte) (int, error) {
	n, _ := t.Buffer.Write(p)
	if over := t.Len() - t.max; over > 0 {
		t.Next(over)
	}
	return n, nil
}

// passCLI finds pass-cli. An app started from the Dock has not the PATH of
// the user's shell, so the places its installers use are searched too.
func passCLI() string {
	name := "pass-cli"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
		return path
	}
	home, _ := os.UserHomeDir()
	dirs := []string{os.Getenv("PROTON_PASS_CLI_INSTALL_DIR")}
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			dirs = append(dirs, filepath.Join(local, "Programs", "ProtonPass"))
		}
	} else {
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".local", "bin"))
		}
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin")
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		path := filepath.Join(dir, name)
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && (runtime.GOOS == "windows" || st.Mode()&0o111 != 0) {
			return path
		}
	}
	return ""
}
