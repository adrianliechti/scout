package main

import (
	"slices"
	"strings"
	"testing"
)

func TestAcceptLanguages(t *testing.T) {
	for system, want := range map[string]string{
		"":                             "",
		"en-US":                        "en-US,en",
		"de-CH":                        "de-CH,de,en-US,en",
		"de-CH de-DE en-GB":            "de-CH,de-DE,de,en-GB,en",
		"en-CH fr-CH en-US":            "en-CH,en,fr-CH,fr,en-US",
		"zh-Hans-CN ja-JP":             "zh-CN,zh,ja-JP,ja,en-US,en",
		"zh-Hant":                      "zh-TW,zh,en-US,en",
		"pt_BR sr-Latn-RS":             "pt-BR,pt,sr-RS,sr,en-US,en",
		"es-419":                       "es-419,es,en-US,en",
		"C (none) en-US,en;q=0.9 it-I": "it,en-US,en",
	} {
		if got := strings.Join(acceptLanguages(strings.Fields(system)), ","); got != want {
			t.Errorf("%q: %q, want %q", system, got, want)
		}
	}
	if got := acceptLanguages(nil); got != nil {
		t.Errorf("none: %q", got)
	}
	if got := acceptLanguages([]string{"en-US", "en-US"}); !slices.Equal(got, []string{"en-US", "en"}) {
		t.Errorf("twice the same: %q", got)
	}
}
