package detectserver

import (
	"encoding/json"
	"net/http"
)

const acceptCHValue = "Sec-CH-UA-Platform-Version, Sec-CH-UA-Arch, Sec-CH-UA-Bitness, Sec-CH-UA-Full-Version-List, Sec-CH-UA-Model"

// HeaderSnapshot captures the HTTP headers observed by the server for a request.
type HeaderSnapshot struct {
	UserAgent              string `json:"userAgent"`
	AcceptLanguage         string `json:"acceptLanguage"`
	SecCHUA                string `json:"secChUa"`
	SecCHUAPlatform        string `json:"secChUaPlatform"`
	SecCHUAPlatformVersion string `json:"secChUaPlatformVersion"`
	SecCHUAArch            string `json:"secChUaArch"`
	SecCHUABitness         string `json:"secChUaBitness"`
	SecCHUAModel           string `json:"secChUaModel"`
	SecCHUAMobile          string `json:"secChUaMobile"`
	SecCHUAFullVersionList string `json:"secChUaFullVersionList"`
}

func snapshotHeaders(r *http.Request) HeaderSnapshot {
	return HeaderSnapshot{
		UserAgent:              r.Header.Get("User-Agent"),
		AcceptLanguage:         r.Header.Get("Accept-Language"),
		SecCHUA:                r.Header.Get("Sec-CH-UA"),
		SecCHUAPlatform:        r.Header.Get("Sec-CH-UA-Platform"),
		SecCHUAPlatformVersion: r.Header.Get("Sec-CH-UA-Platform-Version"),
		SecCHUAArch:            r.Header.Get("Sec-CH-UA-Arch"),
		SecCHUABitness:         r.Header.Get("Sec-CH-UA-Bitness"),
		SecCHUAModel:           r.Header.Get("Sec-CH-UA-Model"),
		SecCHUAMobile:          r.Header.Get("Sec-CH-UA-Mobile"),
		SecCHUAFullVersionList: r.Header.Get("Sec-CH-UA-Full-Version-List"),
	}
}

// NewHandler returns an http.Handler serving the dashboard, header API, and 6 mock detection sites.
func NewHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/", handleIndex)
	mux.HandleFunc("/api/headers", handleHeadersAPI)

	mux.HandleFunc("/sites/automation", handleAutomationSite)
	mux.HandleFunc("/sites/identity", handleIdentitySite)
	mux.HandleFunc("/sites/identity/worker.js", handleIdentityWorker)
	mux.HandleFunc("/sites/identity/shared-worker.js", handleIdentitySharedWorker)
	mux.HandleFunc("/sites/identity/sw.js", handleIdentityServiceWorker)
	mux.HandleFunc("/sites/hardware", handleHardwareSite)
	mux.HandleFunc("/sites/graphics", handleGraphicsSite)
	mux.HandleFunc("/sites/graphics/worker.js", handleGraphicsWorker)
	mux.HandleFunc("/sites/audio-media", handleAudioMediaSite)
	mux.HandleFunc("/sites/network-geo", handleNetworkGeoSite)
	mux.HandleFunc("/sites/network-geo/worker.js", handleNetworkGeoWorker)
	mux.HandleFunc("/sites/foreground-tabs", handleForegroundTabsSite)

	registerMCPRoutes(mux)

	return mux
}

func writeHTML(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Accept-CH", acceptCHValue)
	w.Header().Set("Vary", "Sec-CH-UA, Sec-CH-UA-Platform, Sec-CH-UA-Mobile")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(body))
}

func writeJS(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(body))
}

func handleHeadersAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(snapshotHeaders(r))
}
