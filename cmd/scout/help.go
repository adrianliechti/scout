package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// flagGroup is a part of a command's flags, listed under its title.
type flagGroup struct {
	title string
	fs    *flag.FlagSet
}

// flags returns the command's options with their defaults, its flags and
// what runs it.
func (c *command) flags() (*options, []flagGroup, runFunc) {
	o := defaultOptions()
	own, page, all := new(flag.FlagSet), new(flag.FlagSet), new(flag.FlagSet)
	if c.serves {
		o.log = slog.LevelWarn
	}
	start := c.setup(own, o)
	if !c.serves {
		o.pageFlags(page)
	}
	o.browserFlags(all)
	return o, []flagGroup{{"flags", own}, {"loading the page", page}, {"the browser", all}}, start
}

const pageHelp = `PAGE is a URL (https:// is added if missing), a local HTML file, or - for HTML
on stdin.`

// overview lists the commands.
func overview(w io.Writer) {
	fmt.Fprint(w, "scout is a headless browser.\n\nusage: scout COMMAND [flags] [arguments]\n")
	for _, serves := range []bool{false, true} {
		fmt.Fprintf(w, "\n%s:\n", map[bool]string{false: "read a page", true: "serve the browser"}[serves])
		for _, c := range commands {
			if c.serves == serves {
				fmt.Fprintf(w, "  %-27s %s\n", c.name+" "+c.args, c.about)
			}
		}
	}
	fmt.Fprint(w, "\n"+pageHelp+`

examples:
  scout markdown example.com
  scout state -wait '#results' 'https://duckduckgo.com/html/?q=scout'
  scout eval example.com 'document.links.length'
  scout screenshot -full go.dev go.png
  curl -s https://example.com | scout text -
  scout cdp 9222

"scout help COMMAND" lists a command's flags.
`)
}

// help prints the command's usage and flags.
func (c *command) help(w io.Writer) {
	fmt.Fprintf(w, "%s\n\nusage: scout %s [flags] %s\n", c.about, c.name, c.args)
	if c.alias != "" {
		fmt.Fprintf(w, "       scout %s [flags] %s\n", c.alias, c.args)
	}
	if !c.serves {
		fmt.Fprintf(w, "\n%s\n", pageHelp)
	}
	if c.more != "" {
		fmt.Fprintf(w, "\n%s\n", c.more)
	}
	_, groups, _ := c.flags()
	for _, g := range groups {
		title := "\n" + g.title + ":\n"
		g.fs.VisitAll(func(f *flag.Flag) {
			value, about := flag.UnquoteUsage(f)
			switch f.DefValue {
			case "", "0", "false", "0s":
			default:
				about += " (default " + strings.ToLower(f.DefValue) + ")"
			}
			fmt.Fprintf(w, "%s  %-22s %s\n", title, strings.TrimSpace("-"+f.Name+" "+value), about)
			title = ""
		})
	}
}
