// Package scout is a headless browser for AI agents, written in pure Go
// (no cgo). The packages are:
//
//	scout/browser    the browser: pages, DOM, JavaScript, networking
//	scout/browser/ax the accessibility tree of a page
//	scout/cdp        Chrome DevTools Protocol server (Puppeteer, Playwright, chromedp)
//	scout/webdriver  WebDriver server, classic and BiDi (Selenium, WebdriverIO)
//	scout/agent      AI-facing API: page state with [id]s, actions with outcomes
//	scout/mcp        Model Context Protocol tools on top of agent
//	scout/markdown   page content as Markdown
//
// and the command cmd/scout: "scout md URL" and friends fetch a page as
// Markdown, text, HTML or agent state from the shell; "scout cdp",
// "scout driver" and "scout mcp" serve the browser over CDP, WebDriver and
// MCP.
package scout

// User agents. The browser's whole device profile (navigator, screen,
// client hints, request headers) is derived from the user agent in use, see
// browser.Profile. Like real browsers, both carry the frozen macOS version
// 10_15_7; Chrome's minor versions are frozen too ("159.0.0.0"), the real
// ones are only available through client hints.
const (
	// UserAgent is the default: Chrome, which matches what scout implements
	// (CDP, Chromium error messages, navigator.userAgentData, client hints).
	UserAgent = ChromeUserAgent

	ChromeVersion   = "159.0.0.0"
	ChromeUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + ChromeVersion + " Safari/537.36"
	SafariUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.3 Safari/605.1.15"
)
