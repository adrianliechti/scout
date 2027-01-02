package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/adrianliechti/go-cli"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/settings"
)

var (
	darkFlag        = cli.BoolFlag{Name: "dark", Usage: "prefer the dark color scheme on pages that support it"}
	mediaFlag       = cli.BoolFlag{Name: "media", Usage: "load and play audio and video with the same media types as Chrome"}
	systemFontsFlag = cli.BoolFlag{Name: "system-fonts", Usage: "use installed fonts named by the page in addition to the embedded fonts"}
	viewportFlag    = cli.Option[viewportSize]{Name: "viewport", Value: viewportSize{1440, 900}, Usage: "set the viewport to `WxH` pixels"}
)

type viewportSize struct{ width, height int }

func (v viewportSize) String() string {
	return fmt.Sprintf("%dx%d", v.width, v.height)
}

func (v *viewportSize) Set(value string) error {
	ws, hs, ok := strings.Cut(strings.ToLower(value), "x")
	w, err1 := strconv.Atoi(ws)
	h, err2 := strconv.Atoi(hs)
	if !ok || err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return errors.New("expected positive dimensions in WxH format")
	}
	*v = viewportSize{w, h}
	return nil
}

func logFlag(level string) cli.StringFlag {
	return cli.StringFlag{Name: "log", Value: level, Usage: "log level on stderr (debug, info, warn, error)"}
}

// browserOptions builds the browser defaults shared by page commands and
// servers. Options a command doesn't expose keep their zero values.
func browserOptions(ctx context.Context, cmd *cli.Command) (browser.Options, error) {
	var opts browser.Options
	var level slog.Level
	if err := level.UnmarshalText([]byte(cmd.String("log"))); err != nil {
		return opts, fmt.Errorf("bad --log: %w", err)
	}
	opts.Logger = slog.New(slog.NewTextHandler(cmd.ErrWriter, &slog.HandlerOptions{Level: level}))
	opts.UserAgent = cmd.String("user-agent")
	opts.TimeZone = cmd.String("timezone")
	if err := browser.CheckTimeZone(opts.TimeZone); err != nil {
		return opts, fmt.Errorf("bad --timezone: %w", err)
	}
	size, _ := viewportFlag.Lookup(cmd)
	opts.ViewportWidth, opts.ViewportHeight = size.width, size.height
	blocker, err := loadBlocker(ctx, cmd.String("config"))
	if err != nil {
		return opts, fmt.Errorf("--config: %w", err)
	}
	opts.ContentBlocker = blocker
	opts.PrefersDark = cmd.Bool("dark")
	opts.SystemFonts = cmd.Bool("system-fonts")
	opts.NavigationTimeout = cmd.Duration("nav-timeout")
	opts.ScriptTimeout = cmd.Duration("script-timeout")
	return opts.WithMedia(cmd.Bool("media")), nil
}

func loadBlocker(ctx context.Context, path string) (*browser.ContentBlocker, error) {
	if path == "" {
		return nil, nil
	}
	s, err := settings.Read(path)
	if err != nil {
		return nil, err
	}
	lists, err := s.Privacy.Lists(ctx, settings.IfExpired)
	if err != nil || len(lists.Text) == 0 && !s.Privacy.CookieConsent {
		return nil, err
	}
	b := new(browser.ContentBlocker)
	b.SetLists(lists.Text...)
	b.SetCookieConsent(s.Privacy.CookieConsent)
	return b, nil
}
