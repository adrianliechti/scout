// Command serve serves Scout's web page from a directory (task build puts it
// in build), with the proxy its pages fetch through (see package proxy).
//
//	go run ./serve -dir build -addr 127.0.0.1:8080
package main

import (
	"flag"
	"log"
	"net"
	"net/http"
	"strings"

	"github.com/adrianliechti/scout/app/web/proxy"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on")
	dir := flag.String("dir", "build", "directory of the page")
	flag.Parse()

	host, port, err := net.SplitHostPort(*addr)
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", noCache(http.FileServer(http.Dir(*dir))))
	mux.Handle("/proxy", proxy.Handler(nil))
	var handler http.Handler = mux
	if loopback(host) {
		// A site whose name resolves to the loopback address (DNS
		// rebinding) would be the page's site to the browser.
		handler = loopbackOnly(mux)
		if host == "" || host == "127.0.0.1" {
			host = "localhost"
		}
	} else {
		log.Printf("serve: the proxy on %s fetches any URL for anyone who can reach it", *addr)
	}
	log.Printf("Scout on http://%s/", net.JoinHostPort(host, port))
	log.Fatal(http.ListenAndServe(*addr, handler))
}

// noCache has the browser check for a new build on each load.
func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

// loopbackOnly takes only requests for a loopback host name.
func loopbackOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if !loopback(host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func loopback(host string) bool {
	host = strings.Trim(host, "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
