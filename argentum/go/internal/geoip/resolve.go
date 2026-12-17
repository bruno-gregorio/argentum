package geoip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/profile"
)

// DefaultIPEndpoints are queried in order to determine the browser's external exit IP.
var DefaultIPEndpoints = []string{
	"https://api.ipify.org?format=text",
	"https://ifconfig.me/ip",
}

// Result contains the resolved GeoIP identity fields ready to apply to MaskConfig.
type Result struct {
	IP             net.IP
	CountryCode    string
	Timezone       string
	Locale         string
	Latitude       float64
	Longitude      float64
	AccuracyMeters float64
}

var countryLocales = map[string]string{
	"AR": "es-AR",
	"AT": "de-AT",
	"AU": "en-AU",
	"BE": "fr-BE",
	"BR": "pt-BR",
	"CA": "en-CA",
	"CH": "de-CH",
	"CL": "es-CL",
	"CN": "zh-CN",
	"CO": "es-CO",
	"CZ": "cs-CZ",
	"DE": "de-DE",
	"DK": "da-DK",
	"ES": "es-ES",
	"FI": "fi-FI",
	"FR": "fr-FR",
	"GB": "en-GB",
	"GR": "el-GR",
	"HK": "zh-HK",
	"HU": "hu-HU",
	"ID": "id-ID",
	"IE": "en-IE",
	"IL": "he-IL",
	"IN": "en-IN",
	"IT": "it-IT",
	"JP": "ja-JP",
	"KR": "ko-KR",
	"MX": "es-MX",
	"NL": "nl-NL",
	"NO": "nb-NO",
	"NZ": "en-NZ",
	"PL": "pl-PL",
	"PT": "pt-PT",
	"RO": "ro-RO",
	"RU": "ru-RU",
	"SE": "sv-SE",
	"SG": "en-SG",
	"TH": "th-TH",
	"TR": "tr-TR",
	"TW": "zh-TW",
	"UA": "uk-UA",
	"US": "en-US",
	"VN": "vi-VN",
	"ZA": "en-ZA",
}

// LocaleForCountry maps an ISO 3166-1 alpha-2 country code to a realistic BCP-47 locale.
func LocaleForCountry(countryCode string) string {
	code := strings.ToUpper(strings.TrimSpace(countryCode))
	if loc, ok := countryLocales[code]; ok {
		return loc
	}
	return "en-US"
}

// DetectExitIP probes endpoints through proxyRawURL (if non-empty) and returns the external IP.
func DetectExitIP(ctx context.Context, proxyRawURL string, endpoints []string) (net.IP, error) {
	if len(endpoints) == 0 {
		endpoints = DefaultIPEndpoints
	}

	transport := &http.Transport{
		ForceAttemptHTTP2: false,
	}
	if strings.TrimSpace(proxyRawURL) != "" {
		raw := strings.TrimSpace(proxyRawURL)
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		proxyURL, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("parse proxy URL %q: %w", proxyRawURL, err)
		}
		switch strings.ToLower(proxyURL.Scheme) {
		case "http", "https":
			transport.Proxy = http.ProxyURL(proxyURL)
		case "socks5", "socks5h":
			transport.Proxy = nil
			transport.DialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
				return DialSOCKS5Context(dctx, proxyURL, network, addr)
			}
		default:
			return nil, fmt.Errorf("unsupported proxy scheme %q (expected http, https, socks5, socks5h)", proxyURL.Scheme)
		}
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   8 * time.Second,
	}
	defer transport.CloseIdleConnections()

	var errs []string
	for _, ep := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", ep, err))
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", ep, err))
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 256))
		_ = resp.Body.Close()
		if readErr != nil {
			errs = append(errs, fmt.Sprintf("%s: read body: %v", ep, readErr))
			continue
		}
		if resp.StatusCode != http.StatusOK {
			errs = append(errs, fmt.Sprintf("%s: status %d", ep, resp.StatusCode))
			continue
		}
		ip := net.ParseIP(strings.TrimSpace(string(body)))
		if ip == nil {
			errs = append(errs, fmt.Sprintf("%s: invalid IP %q", ep, strings.TrimSpace(string(body))))
			continue
		}
		return ip, nil
	}

	return nil, fmt.Errorf("failed to detect exit IP: %s", strings.Join(errs, "; "))
}

// LookupAndResolve detects the exit IP (direct or via proxy) and resolves GeoIP metadata in db.
func LookupAndResolve(ctx context.Context, db *DB, proxyRawURL string, endpoints []string) (Result, error) {
	if db == nil {
		return Result{}, errors.New("geoip database is required")
	}
	ip, err := DetectExitIP(ctx, proxyRawURL, endpoints)
	if err != nil {
		return Result{}, err
	}
	rec, err := db.Lookup(ip)
	if err != nil {
		return Result{}, fmt.Errorf("lookup %s: %w", ip, err)
	}

	accMeters := 50.0
	if rec.Found && rec.AccuracyRadiusKm > 0 {
		accMeters = float64(rec.AccuracyRadiusKm) * 1000.0
	} else if rec.Found {
		accMeters = 25.0
	}
	if accMeters < 25.0 {
		accMeters = 25.0
	}

	return Result{
		IP:             ip,
		CountryCode:    rec.CountryCode,
		Timezone:       rec.Timezone,
		Locale:         LocaleForCountry(rec.CountryCode),
		Latitude:       rec.Latitude,
		Longitude:      rec.Longitude,
		AccuracyMeters: accMeters,
	}, nil
}

// ApplyToConfig writes GeoIP-derived timezone, locale/languages, geolocation, and WebRTC IPs into cfg.
func ApplyToConfig(cfg *config.MaskConfig, res Result) {
	if cfg == nil {
		return
	}
	if res.Timezone != "" {
		cfg.Timezone = res.Timezone
	}
	if res.Locale != "" {
		loc := profile.NormalizeLocale(res.Locale)
		cfg.Locale = loc
		cfg.Navigator.Language = loc
		cfg.Navigator.Languages = profile.LanguagesForLocale(loc)
	}
	if res.Latitude != 0 || res.Longitude != 0 {
		cfg.Geolocation = config.GeolocationConfig{
			Latitude:  res.Latitude,
			Longitude: res.Longitude,
			Accuracy:  res.AccuracyMeters,
		}
	}
	if res.IP != nil {
		if ip4 := res.IP.To4(); ip4 != nil {
			cfg.WebRTC.IPv4 = ip4.String()
		} else {
			cfg.WebRTC.IPv6 = res.IP.String()
		}
	}
}

