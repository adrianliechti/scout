package paint

import "sync"

// brokenIcon is the icon of an <img> whose image can't be shown: a sheet of
// paper with a landscape, torn.
var brokenIcon = sync.OnceValue(func() *SVG {
	return ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16">
<linearGradient id="s" x1="0" y1="0" x2="0" y2="1"><stop stop-color="#bcd2f3"/><stop offset="1" stop-color="#dfe9fa"/></linearGradient>
<path d="M0 0H11.5L16 4.5V9L7.5 16H0Z" fill="#a3a3a3"/>
<path d="M1 1H11V5H15V8.6L6.9 15H1Z" fill="#fff"/>
<path d="M2 2H10V6H14V8.2L5.7 14.2H2Z" fill="url(#s)"/>
<path d="M12 1.6V4H14.4Z" fill="#fff"/>
<path d="M3.4 6.4A1.3 1.3 0 0 1 4.6 4.7A1.7 1.7 0 0 1 7.8 5.1A1 1 0 0 1 7.9 7H4A.8 .8 0 0 1 3.4 6.4Z" fill="#fff"/>
<path d="M2 14.2V13C3.6 10.6 6.8 9.6 10.4 10.8L5.7 14.2Z" fill="#53a83a"/>
<path d="M16 11.2V16H10Z" fill="#a3a3a3"/>
<path d="M15 12.6V15H12Z" fill="#53a83a"/>
</svg>`))
})
