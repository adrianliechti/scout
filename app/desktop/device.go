package main

import (
	"os"
	"runtime"
	"strings"
	"unicode"

	"github.com/adrianliechti/scout"
	"github.com/adrianliechti/scout/browser"
)

// Pages see the computer Scout runs on, as they do in any browser that a
// person uses: its system, processor cores, memory, time zone and the
// languages its user prefers. (The window tells its place and screen, see
// page.js.)

// The user agent names Scout, and does not pose as another browser: Google
// refuses to sign in one that claims to be Chrome. The AppleWebKit and Safari
// tokens are those that all browsers but Firefox have for compatibility. Google
// reads no comments, and without either token, or a number in it, serves pages
// for browsers of long ago. WebKit has said 605.1.15 since 2018, whatever
// its version; with 537.36, Jitsi would take the engine for Chrome's.
// Teams checks for a versioned Chrome token, which is in a comment so that the
// desktop retains its Scout profile.
func userAgent() string {
	if ua := strings.TrimSpace(os.Getenv("SCOUT_USER_AGENT")); ua != "" && strings.IndexFunc(ua, unicode.IsControl) < 0 {
		return ua
	}
	platform := "Macintosh"
	if runtime.GOOS == "windows" {
		platform = "Windows NT 10.0"
	}
	return "Mozilla/5.0 (" + platform + ") AppleWebKit/605.1.15 Scout/1.0.0 Safari/605.1.15 (like Chrome/" + scout.ChromeVersion + ")"
}

func thisDevice() *browser.Device {
	d := &browser.Device{Cores: runtime.NumCPU(), Memory: systemMemory(), PlatformVersion: platformVersion(), Architecture: "x86"}
	if strings.HasPrefix(runtime.GOARCH, "arm") {
		d.Architecture = "arm"
	}
	return d
}

// acceptLanguages is the list of languages that pages and servers get for
// the languages the user prefers (BCP 47 tags, the most preferred first),
// as Chrome makes it: a language without its region follows the regional
// ones ("de-CH,de"), and English comes last, for sites that have nothing
// else. With none, the browser's default applies.
func acceptLanguages(system []string) []string {
	var list []string
	seen := map[string]bool{}
	add := func(tag string) {
		if tag != "" && !seen[tag] {
			seen[tag] = true
			list = append(list, tag)
		}
	}
	base := func(tag string) string {
		b, _, _ := strings.Cut(tag, "-")
		return b
	}
	var tags []string
	for _, tag := range system {
		if tag = languageTag(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	for i, tag := range tags {
		add(tag)
		if i+1 == len(tags) || base(tags[i+1]) != base(tag) {
			add(base(tag))
		}
	}
	if len(list) > 0 && !seen["en"] {
		add("en-US")
		add("en")
	}
	return list
}

// languageTag is a system's language tag as browsers write it: without the
// script macOS adds to a language that needs none ("zh-Hans-CN" is zh-CN),
// "" for what is no language tag.
func languageTag(tag string) string {
	parts := strings.FieldsFunc(tag, func(r rune) bool { return r == '-' || r == '_' })
	if len(parts) == 0 || len(parts[0]) < 2 || len(parts[0]) > 3 {
		return ""
	}
	out := strings.ToLower(parts[0])
	script, region := "", ""
	for _, p := range parts[1:] {
		for _, r := range p {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
				return ""
			}
		}
		switch {
		case len(p) == 4 && script == "" && region == "":
			script = p
		case (len(p) == 2 || len(p) == 3) && region == "":
			region = strings.ToUpper(p)
		}
	}
	if out == "zh" && region == "" { // (sites know Chinese by region)
		region = map[string]string{"hans": "CN", "hant": "TW"}[strings.ToLower(script)]
	}
	if region != "" {
		out += "-" + region
	}
	return out
}
