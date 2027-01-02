package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestREPL(t *testing.T) {
	app := command()
	var out strings.Builder
	app.Reader = strings.NewReader("const n = 7\nn * 6\n")
	app.Writer = &out
	if err := app.Run(t.Context(), []string{"sjs"}); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "> undefined\n> 42\n> " {
		t.Errorf("REPL output %q", got)
	}
}

func TestScriptAndModule(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		"script.js": `if (6 * 7 !== 42) throw Error("script")`,
		"value.mjs": `export const n = 7`,
		"main.js":   `import { n } from "./value.mjs"; if (n !== 7) throw Error("module")`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := command()
	main := filepath.Join(dir, "main.js")
	for _, args := range [][]string{
		{filepath.Join(dir, "script.js")}, {filepath.Join(dir, "value.mjs")},
		{"-m", main}, {main, "--module"},
	} {
		if err := app.RunArgs(t.Context(), args); err != nil {
			t.Errorf("sjs %q: %v", args, err)
		}
	}
	if err := app.RunArgs(t.Context(), []string{main}); err == nil {
		t.Error("module flag leaked into the next invocation")
	}
	if _, err := app.Parse([]string{"one", "two"}); err == nil {
		t.Error("accepted multiple input files")
	}
}
