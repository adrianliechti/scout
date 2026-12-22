package main

import (
	"context"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/settings"
)

const configHelp = "load content blocking preferences from a Scout settings.json file"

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
	b.SetFilters(lists.Text, lists.Styles)
	b.SetCookieConsent(s.Privacy.CookieConsent)
	return b, nil
}

func serverBlocker(path string) *browser.ContentBlocker {
	b, err := loadBlocker(context.Background(), path)
	if err != nil {
		fatalf("-config: %v", err)
	}
	return b
}
