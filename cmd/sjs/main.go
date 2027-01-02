// Command sjs runs JavaScript files with the scout/js engine, or starts a
// simple REPL when no file is given.
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/go-cli"

	"github.com/adrianliechti/scout/js"
)

func main() {
	if err := command().Run(context.Background(), os.Args); err != nil {
		cli.Fatal(err)
	}
}

func command() cli.Command {
	return cli.Command{
		Name:         "sjs",
		Usage:        "Run JavaScript with Scout's engine",
		Description:  "Omit FILE to start an interactive shell. Files ending in .mjs run as ES modules.",
		ArgsUsage:    "[FILE]",
		Suggest:      true,
		ValidateArgs: cli.MaximumArgs(1),
		Flags: []cli.Flag{
			cli.BoolFlag{Name: "module", Aliases: []string{"m"}, Usage: "run the file as an ES module"},
			cli.BoolFlag{Name: "disassemble", Aliases: []string{"d"}, Usage: "print bytecode disassembly"},
		},
		Action: run,
	}
}

func run(_ context.Context, cmd *cli.Command) error {
	r := js.New()
	js.InstallConsole(r)
	r.SetModuleLoader(func(spec, referrer string) (string, string, error) {
		p := spec
		if !filepath.IsAbs(spec) {
			p = filepath.Join(filepath.Dir(referrer), spec)
		}
		b, err := os.ReadFile(p)
		return p, string(b), err
	})
	if cmd.Bool("disassemble") {
		js.SetDisassemble(true)
		defer js.SetDisassemble(false)
	}
	if !cmd.Args().Present() {
		return repl(cmd, r)
	}
	name := cmd.Args().First()
	b, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	if cmd.Bool("module") || strings.HasSuffix(name, ".mjs") {
		_, err = r.RunModule(name, string(b))
	} else {
		_, err = r.RunScript(name, string(b))
	}
	if err != nil {
		return err
	}
	return r.RunJobs()
}

func repl(cmd *cli.Command, r *js.Runtime) error {
	sc := bufio.NewScanner(cmd.Reader)
	fmt.Fprint(cmd.Writer, "> ")
	for sc.Scan() {
		v, err := r.Eval("<repl>", sc.Text())
		if err == nil {
			err = r.RunJobs()
		}
		if err != nil {
			fmt.Fprintln(cmd.Writer, err)
		} else {
			fmt.Fprintln(cmd.Writer, js.Inspect(r, v))
		}
		fmt.Fprint(cmd.Writer, "> ")
	}
	return sc.Err()
}
