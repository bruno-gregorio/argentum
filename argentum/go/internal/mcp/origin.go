package mcp

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// rejectOtherWebsites blocks requests that a web page outside this machine makes through the
// user's browser. The server listens on loopback without authentication, and a page can reach it
// either directly (its Origin gives it away) or by rebinding its own DNS name to 127.0.0.1 (the
// Host does). Native clients send no Origin.
func rejectOtherWebsites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden Host", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !isLoopbackHost(u.Host) {
				http.Error(w, "forbidden Origin", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// rejectPages blocks requests from any web page, including ones served from this machine. Browsers
// add these headers themselves and pages cannot remove them; native clients do not send them.
func rejectPages(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			http.Error(w, "web pages cannot control Argentum", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
