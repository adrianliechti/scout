package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestServerFlags(t *testing.T) {
	app := command()
	for _, tc := range []struct {
		name, addr  string
		viewport    viewportSize
		nav, script time.Duration
	}{
		{"cdp", "127.0.0.1:9222", viewportSize{1920, 1080}, 30 * time.Second, 10 * time.Second},
		{"webdriver", "127.0.0.1:4444", viewportSize{1920, 1080}, time.Minute, 30 * time.Second},
		{"mcp", "", viewportSize{1440, 900}, 30 * time.Second, 0},
		{"proxy", "127.0.0.1:3128", viewportSize{}, 30 * time.Second, 0},
	} {
		cmd, err := app.Parse([]string{tc.name})
		if err != nil {
			t.Fatal(err)
		}
		opts, err := browserOptions(t.Context(), cmd)
		if err != nil {
			t.Fatal(err)
		}
		if addr := cmd.String("addr"); addr != tc.addr {
			t.Errorf("%s: address %q, want %q", tc.name, addr, tc.addr)
		}
		if size := (viewportSize{opts.ViewportWidth, opts.ViewportHeight}); size != tc.viewport {
			t.Errorf("%s: viewport %v, want %v", tc.name, size, tc.viewport)
		}
		if opts.NavigationTimeout != tc.nav || opts.ScriptTimeout != tc.script {
			t.Errorf("%s: timeouts %v/%v, want %v/%v", tc.name, opts.NavigationTimeout, opts.ScriptTimeout, tc.nav, tc.script)
		}
	}
	for name, flag := range map[string]string{"cdp": "allow-host", "driver": "allow-origin", "mcp": "allow-domain"} {
		cmd, err := app.Parse([]string{name, "--" + flag, " a.test, b.test, ", "--" + flag + "=c.test"})
		if err != nil {
			t.Fatal(err)
		}
		if got := listValues(cmd, flag); !slices.Equal(got, []string{"a.test", "b.test", "c.test"}) {
			t.Errorf("%s --%s: got %q", name, flag, got)
		}
	}
}

// Clients discover the server on stderr. Use an ephemeral port and make a
// request there before canceling the command, as a launcher would.
func TestServerCommands(t *testing.T) {
	t.Setenv("GOGC", "100") // Keep the proxy from changing the test process's GC settings.
	for _, tc := range []struct {
		args         []string
		prefix, path string
	}{
		{[]string{"cdp"}, "DevTools listening on ws://", "/json/version"},
		{[]string{"webdriver", "--url-base", "/wd/hub"}, "scout WebDriver server on http://", "/wd/hub/status"},
		{[]string{"proxy", "--dir", t.TempDir()}, "scout proxy on http://", "/ca.crt"},
	} {
		t.Run(tc.args[0], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			r, w := io.Pipe()
			defer r.Close()
			var stdout strings.Builder
			app := command()
			app.Writer, app.ErrWriter = &stdout, w
			go func() {
				err := app.RunArgs(ctx, append(tc.args, "--addr", "127.0.0.1:0"))
				w.CloseWithError(err)
			}()

			logs := bufio.NewReader(r)
			line, err := logs.ReadString('\n')
			if err != nil || !strings.HasPrefix(line, tc.prefix+"127.0.0.1:") {
				t.Fatalf("startup: %q, %v", line, err)
			}
			addr, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), tc.prefix), "/")
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Errorf("%s: %s", tc.path, res.Status)
			}
			cancel()
			if _, err := io.Copy(io.Discard, logs); err != nil {
				t.Fatal(err)
			}
			if stdout.Len() != 0 {
				t.Errorf("unexpected stdout: %q", stdout.String())
			}
		})
	}
}

func TestMCPStdio(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()
	app := command()
	app.Reader, app.Writer = server, server
	done := make(chan error, 1)
	go func() {
		done <- app.RunArgs(ctx, []string{"mcp", "--no-eval"})
	}()
	c := sdk.NewClient(&sdk.Implementation{Name: "test"}, nil)
	s, err := c.Connect(ctx, &sdk.IOTransport{Reader: client, Writer: client}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) == 0 {
		t.Error("no MCP tools")
	}
	for _, tool := range tools.Tools {
		if tool.Name == "browser_eval" {
			t.Error("--no-eval exposed browser_eval")
		}
	}
	s.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("MCP did not stop on EOF")
	}
}
