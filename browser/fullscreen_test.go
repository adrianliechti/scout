package browser

import (
	"fmt"
	"testing"
)

func TestFullscreenPlayer(t *testing.T) {
	p := inputPage(t, `<style>
		body{margin:0;height:3000px}
		#player{position:relative; max-width:320px!important;height:180px;margin-top:200px}
		video{display:block;width:100%;height:100%}
		button{position:absolute;left:0;top:0;width:100px;height:50px}
		#player:fullscreen button{top:auto;bottom:0}
	</style><div id=player><video></video>
	<button id=expand onclick="document.fullscreenElement?document.exitFullscreen():player.requestFullscreen()">Size</button></div>
	<script>onkeydown=e=>e.preventDefault()</script>`, "fullscreenchange")
	eval(t, p, `scrollTo(0,150);0`)
	click(t, p, 30, 75)
	waitFor(t, p, `L.join()`, "fullscreenchange@player")
	check := func(expr, want string) {
		t.Helper()
		if got := eval(t, p, expr); got != want {
			t.Errorf("%s: got %s, want %s", expr, got, want)
		}
	}
	check(`[document.fullscreen, document.fullscreenElement===player,document.webkitFullscreenElement===player,
		document.webkitIsFullScreen,player.matches(':fullscreen'),player.matches(':-webkit-full-screen'),
		matchMedia('(display-mode: fullscreen)').matches,navigator.userActivation.isActive].join()`, "true,true,true,true,true,true,true,false")
	rect := `(()=>{let r=player.getBoundingClientRect();return [r.x,r.y,r.width,r.height].join()})()`
	check(rect, "0,0,1280,720")
	check(`document.elementFromPoint(30,695).id`, "expand")
	click(t, p, 30, 695)
	check(`document.fullscreenElement===null`, "true")
	check(rect, "0,50,320,180")
	check(`scrollY`, "150")
	click(t, p, 30, 75)
	check(rect, "0,0,1280,720")
	press(t, p, "Escape")
	check(rect, "0,50,320,180")
	check(`document.fullscreen`, "false")
}

func TestFullscreenPermissionAndRemoval(t *testing.T) {
	p := inputPage(t, `<button id=b style="display:block;width:140px;height:80px" onclick="v.webkitEnterFullscreen()">Size</button>
	<video id=v></video>`, "fullscreenchange fullscreenerror")
	eval(t, p, `v.requestFullscreen().catch(e=>window.failure=e.name);0`)
	waitFor(t, p, `window.failure`, "TypeError")
	waitFor(t, p, `L.join()`, "fullscreenerror@v")
	click(t, p, 35, 35)
	waitFor(t, p, `v.webkitDisplayingFullscreen`, "true")
	eval(t, p, `v.remove();0`)
	waitFor(t, p, `document.fullscreenElement===null`, "true")
	waitFor(t, p, `L.at(-1)`, "fullscreenchange@#document")
}

func TestFullscreenEmbeddedPlayer(t *testing.T) {
	for _, allow := range []bool{true, false} {
		t.Run(fmt.Sprint(allow), func(t *testing.T) {
			policy := "allowfullscreen"
			if !allow {
				policy = `allow="fullscreen 'none'"`
			}
			p := inputPage(t, `<iframe id=f `+policy+` style="display:block;width:320px;height:180px;border:0" srcdoc="<body style='margin:0'><button id=b style='width:100px;height:70px' onclick='this.requestFullscreen().catch(e=>document.title=e.name)'>Size</button>"></iframe>`, "fullscreenchange")
			waitFor(t, p, `f.contentDocument?.getElementById('b')?.id`, "b")
			click(t, p, 30, 30)
			if !allow {
				waitFor(t, p, `f.contentDocument.title`, "TypeError")
				waitFor(t, p, `document.fullscreen`, "false")
				return
			}
			waitFor(t, p, `f.contentDocument.fullscreenElement?.id`, "b")
			waitFor(t, p, `document.fullscreenElement?.id`, "f")
			waitFor(t, p, `[f.offsetWidth,f.offsetHeight,f.contentWindow.innerWidth,f.contentWindow.innerHeight].join()`, "1280,720,1280,720")
			eval(t, p, `f.contentDocument.exitFullscreen();0`)
			waitFor(t, p, `[document.fullscreen,f.contentDocument.fullscreen,f.offsetWidth,f.offsetHeight].join()`, "false,false,320,180")
		})
	}
}

func TestFullscreenPermissionsPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, headers, attributes string
		want                      bool
	}{
		{"denied by default", "", "", false},
		{"legacy attribute", "", "allowfullscreen", true},
		{"allow src", "", "allow=fullscreen", true},
		{"self only", "", "allow=\"fullscreen 'self'\"", false},
		{"parent forbids", "Permissions-Policy: fullscreen=()", "allowfullscreen", false},
		{"parent allows", "Permissions-Policy: fullscreen=(self \"https://player.test\")", "allow=fullscreen", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := &policySite{pages: map[string]string{
				"host.test/":   tc.headers + "\n\n<body style='margin:0'><iframe id=f " + tc.attributes + " src='https://player.test/'></iframe>",
				"player.test/": "\n\n<button style='width:180px;height:80px' onclick='this.requestFullscreen().then(()=>parent.postMessage(1,\"*\"),()=>parent.postMessage(0,\"*\"))'>Size</button>",
			}}
			p, _ := policyPage(t, site, Options{}, "https://host.test/")
			eval(t, p, `onmessage=e=>window.result=e.data;0`)
			click(t, p, 30, 30)
			want := "0"
			if tc.want {
				want = "1"
			}
			waitFor(t, p, `window.result`, want)
			if got := eval(t, p, `document.fullscreenElement===f`); got != fmt.Sprint(tc.want) {
				t.Errorf("fullscreen frame: %s", got)
			}
		})
	}
}
