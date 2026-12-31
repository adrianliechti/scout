package settings

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSettingsJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"privacy":{"cookie_banners":true}}`)
	want := Default()
	if want.Privacy.WebRTC || want.Privacy.MediaCapture {
		t.Fatal("media access should be off by default")
	}
	want.Privacy.CookieBanners = true
	if got, err := Read(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("partial configuration: %+v, %v", got, err)
	}
	write(`{"privacy":{"cookie_rules":false,"cookie_banners":true}}`)
	if got, err := Read(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy configuration: %+v, %v", got, err)
	}
	write(`{"privacy":{"cookie_rules":true}}`)
	if got, err := Read(path); err != nil || !reflect.DeepEqual(got, Default()) {
		t.Fatalf("retired list changed other defaults: %+v, %v", got, err)
	}
	write(`{"general":{"homepage":"  example.org/news feed ", "new_tabs":"homepage"}}`)
	want = Default()
	want.General.Homepage = "https://example.org/news%20feed"
	want.General.NewTabs = "homepage"
	if got, err := Read(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized homepage: %+v, %v", got, err)
	}
	want.General.Homepage, want.General.Search = "http://localhost:8080/", "google"
	want.Privacy = Privacy{Ads: true, Trackers: true, WebRTC: true, MediaCapture: true}
	if want.Privacy.ListsOnly() != (Privacy{Ads: true, Trackers: true}) {
		t.Fatal("media settings changed filter subscriptions")
	}
	want.Passwords = Passwords{Provider: "proton", Vaults: []string{"-a_b=="}, Addresses: true}
	if err := want.Write(path); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte("cookie_rules")) {
		t.Fatalf("retired setting in saved profile: %s, %v", data, err)
	}
	if got, err := Read(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: %+v, %v", got, err)
	}
	write(`{"passwords":{"provider":"proton","vaults":[]}}`)
	want = Default()
	want.Passwords.Provider = "proton"
	if got, err := Read(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("all vaults: %+v, %v", got, err)
	}
	for _, data := range []string{
		`{"passwords":{"provider":"other"}}`,
		`{"passwords":{"provider":"proton","vaults":[""]}}`,
		`{"general":{"homepage":"file:///tmp/info.html"}}`,
		`{"general":{"homepage":"javascript:alert(1)"}}`,
		`{"general":{"homepage":"https://user:secret@example.com"}}`,
		`{"general":{"homepage":"http://"}}`,
		`{"general":{"homepage":"https://example.org:99999"}}`,
		`{"general":{"homepage":"javascript:"}}`,
		`{"general":{"homepage":"not a website"}}`,
		`{"general":{"new_windows":"homepage"}}`,
		`{"general":{"new_tabs":"blank"}}`,
		`{"general":{"search":"other"}}`,
		`{"privacy":{"unknown":true}}`,
		`{"privacy":{"cookie_rules":true,"unknown":true}}`,
		`{"privacy":{"cookie_rules":"yes"}}`,
		`{"privacy":{"ads":"yes"}}`,
		`{"privacy":{"webrtc":"false"}}`,
		`{"privacy":{"media_capture":1}}`,
		`{"privacy":{"ads":false,"ads":true}}`,
		`{oops`,
	} {
		write(data)
		if _, err := Read(path); err == nil {
			t.Errorf("accepted invalid settings: %s", data)
		}
	}
}
