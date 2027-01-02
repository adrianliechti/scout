package main

import (
	"strings"
	"testing"
)

func scoutOutput(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	var stdout, stderr strings.Builder
	app := command()
	app.Reader, app.Writer, app.ErrWriter = strings.NewReader(stdin), &stdout, &stderr
	if err := app.RunArgs(t.Context(), args); err != nil || stderr.Len() != 0 {
		t.Fatalf("scout %q: %v, stderr: %s", args, err, stderr.String())
	}
	return stdout.String()
}

func TestCommandHelp(t *testing.T) {
	root := scoutOutput(t, "")
	if root != scoutOutput(t, "", "--help") {
		t.Error("running scout without a command should show help")
	}
	for _, label := range []string{"Page Commands:", "Servers:", "markdown, md", "driver, webdriver", "completion"} {
		if !strings.Contains(root, label) {
			t.Errorf("missing %q in help", label)
		}
	}
	for alias, name := range map[string]string{"md": "markdown", "webdriver": "driver"} {
		if scoutOutput(t, "", "help", alias) != scoutOutput(t, "", name, "-h") {
			t.Errorf("%s and %s show different help", name, alias)
		}
	}
}

func TestCommandValidation(t *testing.T) {
	app := command()
	for _, args := range [][]string{
		{"text"}, {"md", "first", "second"}, {"eval", "-"}, {"eval", "-", "1", "2"},
		{"cdp", "extra"}, {"webdriver", "extra"}, {"mcp", "extra"}, {"proxy", "extra"},
		{"eval", "-", "1", "--no-js"}, {"text", "--images", "-"}, {"state", "-", "--selector", "main"},
		{"screenshot", "-", "--meta=false"}, {"md", "-", "--full"}, {"html", "-", "--max", "2"},
		{"proxy", "--viewport", "200x100"}, {"driver", "--allow-domain", "example.org"},
		{"cdp", "--viewport=320x0"}, {"mcp", "--viewport", "bogus"}, {"text", "-", "--viewport="},
		{"text", "--timeout", "later", "-"}, {"screenshot", "-", "--scale", "big"},
	} {
		if _, err := app.Parse(args); err == nil {
			t.Errorf("accepted scout %q", args)
		}
	}
}
