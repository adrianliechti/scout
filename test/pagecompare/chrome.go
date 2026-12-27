package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/wire"
)

// findChrome returns the Chrome to compare with: -chrome, $CHROME_BIN, or
// the first Chrome, Chromium, chrome-headless-shell or Edge found.
func findChrome(flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	if env := os.Getenv("CHROME_BIN"); env != "" {
		return env, nil
	}
	var cands []string
	switch runtime.GOOS {
	case "darwin":
		for _, app := range []string{
			"Google Chrome.app/Contents/MacOS/Google Chrome",
			"Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing",
			"Chromium.app/Contents/MacOS/Chromium",
			"Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		} {
			cands = append(cands, "/Applications/"+app)
			if home, err := os.UserHomeDir(); err == nil {
				cands = append(cands, filepath.Join(home, "Applications", app))
			}
		}
	case "windows":
		for _, dir := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if dir != "" {
				cands = append(cands, filepath.Join(dir, `Google\Chrome\Application\chrome.exe`),
					filepath.Join(dir, `Microsoft\Edge\Application\msedge.exe`))
			}
		}
	default:
		cands = append(cands, "/opt/pw-browsers/chromium")
		for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome-headless-shell", "microsoft-edge"} {
			if p, err := exec.LookPath(name); err == nil {
				cands = append(cands, p)
			}
		}
	}
	// chrome-headless-shell installed by @puppeteer/browsers
	if home, err := os.UserHomeDir(); err == nil {
		m, _ := filepath.Glob(filepath.Join(home, ".cache/puppeteer/chrome-headless-shell/*/*/chrome-headless-shell"))
		cands = append(cands, m...)
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", errors.New("no Chrome found: pass -chrome or set CHROME_BIN")
}

// chrome is one headless Chrome with one page, driven over CDP.
type chrome struct {
	cmd  *exec.Cmd
	conn *websocket.Conn

	mu      sync.Mutex
	nextID  int
	pending map[int]chan cdpMsg
	events  chan cdpMsg
	paused  func(jsontext.Value)
	errors  []pageError // uncaught exceptions of the current page
}

// pageError is an uncaught exception: its message and the top of its stack.
type pageError struct{ msg, stack string }

type cdpMsg struct {
	ID     int            `json:"id"`
	Method string         `json:"method"`
	Params jsontext.Value `json:"params"`
	Result jsontext.Value `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

var devtoolsRE = regexp.MustCompile(`DevTools listening on (ws://\S+)`)

// fontsConf has Chrome on Linux take the fonts for the families it does not
// have that scout takes.
func fontsConf() string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0"?><!DOCTYPE fontconfig SYSTEM "fonts.dtd"><fontconfig>`)
	for font, names := range map[string][]string{
		"Liberation Sans": {"system-ui", "ui-sans-serif", "-apple-system", "BlinkMacSystemFont", "sans", "sans-serif", "Helvetica Neue", "Helvetica", "Arial",
			"Segoe UI", "Roboto", "Verdana", "Tahoma", "Inter", "Lucida Grande", "Trebuchet MS", "Noto Sans", "Open Sans", "Ubuntu", "SF Pro Text", "SF Pro Display"},
		"Liberation Mono": {"monospace", "ui-monospace", "Menlo", "Monaco", "SF Mono", "Consolas", "Courier New", "Courier"},
	} {
		for _, n := range names {
			sb.WriteString(`<match target="pattern"><test name="family"><string>` + n + `</string></test><edit name="family" mode="assign" binding="same"><string>` + font + `</string></edit></match>`)
		}
	}
	sb.WriteString(`<include ignore_missing="yes">/etc/fonts/fonts.conf</include></fontconfig>`)
	return sb.String()
}

func startChrome(ctx context.Context, bin string, o options) (*chrome, error) {
	profile, err := os.MkdirTemp("", "pagecompare-chrome-")
	if err != nil {
		return nil, err
	}
	// Headless Chrome has no pointing device: (hover: none), (pointer:
	// none). scout presents a desktop Chrome, with a mouse; so does this
	// one (Blink's HoverType 2 is hover, PointerType 4 is fine).
	cmd := exec.Command(bin, "--headless=new", "--remote-debugging-port=0",
		"--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check",
		"--disable-background-networking", "--use-mock-keychain", "--password-store=basic",
		"--hide-scrollbars", "--disable-gpu", "--mute-audio", "--disable-extensions",
		"--blink-settings=primaryHoverType=2,availableHoverTypes=2,primaryPointerType=4,availablePointerTypes=4",
		fmt.Sprintf("--window-size=%d,%d", o.w, o.h))
	if o.recording != "" {
		// Requests outside our target (e.g. out-of-process frames) cannot be replayed.
		cmd.Args = append(cmd.Args, "--proxy-server=http://127.0.0.1:0")
	}
	cmd.Args = append(cmd.Args, "about:blank")
	if runtime.GOOS == "linux" {
		conf := filepath.Join(profile, "fonts.conf")
		if err := os.WriteFile(conf, []byte(fontsConf()), 0o644); err != nil {
			return nil, err
		}
		cmd.Env = append(os.Environ(), "FONTCONFIG_FILE="+conf)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &chrome{cmd: cmd, pending: map[int]chan cdpMsg{}, events: make(chan cdpMsg, 256)}
	wsURL := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if m := devtoolsRE.FindStringSubmatch(sc.Text()); m != nil {
				select {
				case wsURL <- m[1]:
				default:
				}
			}
		}
		os.RemoveAll(profile)
	}()
	var browserWS string
	select {
	case browserWS = <-wsURL:
	case <-time.After(30 * time.Second):
		c.close()
		return nil, fmt.Errorf("%s did not start its DevTools server", bin)
	}
	// The page target of the about:blank tab.
	host := strings.TrimPrefix(browserWS, "ws://")
	host = host[:strings.IndexByte(host, '/')]
	client := http.Client{Timeout: o.timeout}
	resp, err := client.Get("http://" + host + "/json/list")
	if err != nil {
		c.close()
		return nil, err
	}
	var targets []struct{ Type, WebSocketDebuggerURL string }
	err = json.UnmarshalRead(resp.Body, &targets, wire.Decode)
	resp.Body.Close()
	if err != nil {
		c.close()
		return nil, err
	}
	pageWS := ""
	for _, t := range targets {
		if t.Type == "page" {
			pageWS = t.WebSocketDebuggerURL
			break
		}
	}
	if pageWS == "" {
		c.close()
		return nil, errors.New("chrome has no page target")
	}
	c.conn, _, err = websocket.Dial(ctx, pageWS, nil)
	if err != nil {
		c.close()
		return nil, err
	}
	c.conn.SetReadLimit(1 << 30) // full-page screenshots
	go c.read()
	if runtime.GOOS == "darwin" && o.systemFonts {
		// chrome-headless-shell defaults to Arial and Times New Roman,
		// even on macOS. Use desktop Chrome's generic families here.
		families := map[string]string{"standard": "Times", "serif": "Times", "sansSerif": "Helvetica", "fixed": "Courier", "cursive": "Apple Chancery", "fantasy": "Papyrus"}
		if err := c.call(ctx, "Page.setFontFamilies", map[string]any{"fontFamilies": families}, nil); err != nil {
			c.close()
			return nil, err
		}
	}
	return c, nil
}

func (c *chrome) read() {
	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			c.mu.Lock()
			for id, ch := range c.pending {
				close(ch)
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		var m cdpMsg
		if json.Unmarshal(data, &m, wire.Decode) != nil {
			continue
		}
		if m.Method == "Fetch.requestPaused" {
			c.mu.Lock()
			paused := c.paused
			c.mu.Unlock()
			if paused != nil {
				go paused(m.Params)
			}
			continue
		}
		if m.Method == "Runtime.exceptionThrown" {
			var p struct {
				ExceptionDetails struct {
					Text      string `json:"text"`
					Exception *struct {
						Description string `json:"description"`
					} `json:"exception"`
				} `json:"exceptionDetails"`
			}
			json.Unmarshal(m.Params, &p, wire.Decode)
			d := p.ExceptionDetails.Text
			if e := p.ExceptionDetails.Exception; e != nil && e.Description != "" {
				d = e.Description
			}
			msg, stack, _ := strings.Cut(d, "\n")
			c.mu.Lock()
			c.errors = append(c.errors, pageError{msg, stack})
			c.mu.Unlock()
			continue
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		select {
		case c.events <- m:
		default: // nobody waits for this one
		}
	}
}

// call sends a CDP command and decodes its result into out (if not nil).
func (c *chrome) call(ctx context.Context, method string, params any, out any) error {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan cdpMsg, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if params == nil {
		params = struct{}{}
	}
	msg, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params}, wire.Encode)
	if err := c.conn.Write(ctx, websocket.MessageText, msg); err != nil {
		return err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return errors.New("chrome closed the connection")
		}
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(m.Result, out, wire.Decode)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *chrome) close() {
	if c.conn != nil {
		c.conn.Close(websocket.StatusNormalClosure, "")
	}
	if c.cmd.Process != nil {
		c.cmd.Process.Kill()
		c.cmd.Wait()
	}
}

// load navigates and waits for the load event (or the timeout, after which
// the page is taken as it is).
func (c *chrome) load(ctx context.Context, o options, url string) error {
	if err := c.call(ctx, "Page.enable", nil, nil); err != nil {
		return err
	}
	if err := c.call(ctx, "Runtime.enable", nil, nil); err != nil {
		return err
	}
	c.mu.Lock()
	c.errors = nil
	c.mu.Unlock()
	// The screen of scout's desktop profile for this viewport (headless
	// Chrome's is 800x600, which device-width media queries see).
	prof := browser.DeriveProfile(browser.DefaultUserAgent, nil, o.w, o.h)
	if err := c.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": o.w, "height": o.h, "deviceScaleFactor": 1, "mobile": false,
		"screenWidth": prof.ScreenWidth, "screenHeight": prof.ScreenHeight}, nil); err != nil {
		return err
	}
	// scout's preferences: light (or -dark), no reduced motion.
	scheme := "light"
	if o.dark {
		scheme = "dark"
	}
	if err := c.call(ctx, "Emulation.setEmulatedMedia", map[string]any{"features": []map[string]string{
		{"name": "prefers-color-scheme", "value": scheme},
		{"name": "prefers-reduced-motion", "value": "no-preference"},
	}}, nil); err != nil {
		return err
	}
	if o.noJS {
		if err := c.call(ctx, "Emulation.setScriptExecutionDisabled", map[string]any{"value": true}, nil); err != nil {
			return err
		}
	}
	for len(c.events) > 0 {
		<-c.events
	}
	var nav struct{ ErrorText string }
	if err := c.call(ctx, "Page.navigate", map[string]any{"url": url}, &nav); err != nil {
		return err
	}
	if nav.ErrorText != "" {
		return fmt.Errorf("chrome: %s", nav.ErrorText)
	}
	deadline := time.After(o.timeout)
	for {
		select {
		case ev := <-c.events:
			if ev.Method == "Page.loadEventFired" {
				return sleep(ctx, o.wait)
			}
		case <-deadline:
			if o.recording != "" {
				return fmt.Errorf("no load event after %s", o.timeout)
			}
			fmt.Fprintf(os.Stderr, "pagecompare: chrome: no load event after %s, comparing anyway\n", o.timeout)
			return sleep(ctx, o.wait)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// pageErrors returns the uncaught exceptions since load.
func (c *chrome) pageErrors() []pageError {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]pageError(nil), c.errors...)
}

// eval evaluates an expression that returns a string.
func (c *chrome) eval(ctx context.Context, expr string) (string, error) {
	var res struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := c.call(ctx, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true}, &res); err != nil {
		return "", err
	}
	if e := res.ExceptionDetails; e != nil {
		if e.Exception != nil {
			return "", errors.New(e.Exception.Description)
		}
		return "", errors.New(e.Text)
	}
	s, _ := res.Result.Value.(string)
	return s, nil
}

// screenshot captures the viewport, or the page up to o.maxHeight.
func (c *chrome) screenshot(ctx context.Context, o options) ([]byte, error) {
	params := map[string]any{"format": "png"}
	if o.full {
		var m struct {
			CSSContentSize struct{ Width, Height float64 } `json:"cssContentSize"`
		}
		if err := c.call(ctx, "Page.getLayoutMetrics", nil, &m); err != nil {
			return nil, err
		}
		h := min(m.CSSContentSize.Height, o.maxHeight)
		params["captureBeyondViewport"] = true
		params["clip"] = map[string]any{"x": 0, "y": 0, "width": o.w, "height": h, "scale": 1}
	}
	var res struct{ Data string }
	if err := c.call(ctx, "Page.captureScreenshot", params, &res); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(res.Data)
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
