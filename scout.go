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
// browser.Profile.
const (
	// UserAgent is the default: scout's own, as the desktop app's.
	UserAgent = "Mozilla/5.0 (Macintosh) " + UserAgentProducts

	// UserAgentProducts is what follows the platform in scout's user agent.
	// The AppleWebKit and Safari tokens are those that all browsers but
	// Firefox have for compatibility. Google reads no comments, and without
	// either token, or a number in it, serves pages for browsers of long
	// ago. WebKit has said 605.1.15 since 2018, whatever its version; with
	// 537.36, Jitsi would take the engine for Chrome's. Teams checks for a
	// versioned Chrome token, which is in a comment so that it selects no
	// features of Chrome's.
	UserAgentProducts = "AppleWebKit/605.1.15 Scout/1.0.0 Safari/605.1.15 (like Chrome/" + ChromeVersion + ")"

	// The user agents of other browsers, to see what sites and scripts do
	// for them. Like the real ones, both carry the frozen macOS version
	// 10_15_7; Chrome's minor versions are frozen too ("159.0.0.0"), the
	// real ones are only available through client hints.
	ChromeVersion   = "159.0.0.0"
	ChromeUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + ChromeVersion + " Safari/537.36"
	SafariUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.3 Safari/605.1.15"
)
