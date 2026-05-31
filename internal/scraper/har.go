// Package scraper implements Function 1 of IdealistaToolkit: extract a
// property listing from idealista.com.
//
// This file handles the HAR archive (HTTP Archive 1.2) — a JSON file the
// user exports from their browser DevTools. We read it, walk every entry on
// idealista.com, dedupe cookies, drop expired ones, and return them as
// http.Cookie values ready to be injected into the TLS-fingerprinted client.
package scraper

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// IdealistaDomain is the host substring used to filter HAR entries.
const IdealistaDomain = "idealista.com"

// CriticalCookies are the names we expect to find in a healthy HAR. Their
// absence is a strong signal that the export is incomplete (most importantly,
// "datadome" is what gates anti-bot challenges).
var CriticalCookies = []string{"datadome"}

// HARFile is the minimal subset of the HAR 1.2 schema we need.
type HARFile struct {
	Log struct {
		Entries []HAREntry `json:"entries"`
	} `json:"log"`
}

// HAREntry is one request/response pair in the archive.
type HAREntry struct {
	Request  HARRequest  `json:"request"`
	Response HARResponse `json:"response"`
}

// HARRequest is the request side. We only need the URL and cookies.
type HARRequest struct {
	URL     string      `json:"url"`
	Cookies []HARCookie `json:"cookies"`
}

// HARResponse is the response side. We read Set-Cookie via response.cookies.
type HARResponse struct {
	Status  int         `json:"status"`
	Cookies []HARCookie `json:"cookies"`
}

// HARCookie is the cookie shape used in both request and response sections of
// a HAR entry.
type HARCookie struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain,omitempty"`
	Path     string `json:"path,omitempty"`
	Expires  string `json:"expires,omitempty"`  // RFC3339 in HAR 1.2.
	HTTPOnly bool   `json:"httpOnly,omitempty"`
	Secure   bool   `json:"secure,omitempty"`
}

// ParseHAR reads the file at path and returns the cookies it found that are
// scoped to idealista.com and have not expired. The returned slice is suitable
// for direct injection into a *cookiejar.Jar or net/http.Client.
//
// The function returns an error if:
//   - the file cannot be read,
//   - the JSON is malformed,
//   - or no idealista.com entries are present in the archive.
func ParseHAR(path string) ([]*http.Cookie, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read har: %w", err)
	}
	var har HARFile
	if err := json.Unmarshal(data, &har); err != nil {
		return nil, fmt.Errorf("parse har json: %w", err)
	}

	now := time.Now()
	seen := make(map[string]struct{})
	var cookies []*http.Cookie
	idealistaEntries := 0

	add := func(hc HARCookie) {
		if hc.Name == "" {
			return
		}
		// Some HAR exports leave domain blank. Default to .idealista.com so
		// the cookie is sent on subsequent requests.
		domain := hc.Domain
		if domain == "" {
			domain = ".idealista.com"
		}
		key := strings.ToLower(hc.Name) + "|" + strings.ToLower(domain)
		if _, ok := seen[key]; ok {
			return
		}

		// Drop expired cookies. Empty Expires => session cookie => keep.
		if hc.Expires != "" {
			if exp, err := time.Parse(time.RFC3339, hc.Expires); err == nil {
				if exp.Before(now) {
					return
				}
			}
		}

		seen[key] = struct{}{}
		cookies = append(cookies, &http.Cookie{
			Name:     hc.Name,
			Value:    hc.Value,
			Domain:   domain,
			Path:     defaultIfEmpty(hc.Path, "/"),
			HttpOnly: hc.HTTPOnly,
			Secure:   hc.Secure,
		})
	}

	for _, e := range har.Log.Entries {
		if !strings.Contains(e.Request.URL, IdealistaDomain) {
			continue
		}
		idealistaEntries++
		for _, c := range e.Request.Cookies {
			add(c)
		}
		for _, c := range e.Response.Cookies {
			add(c)
		}
	}

	if idealistaEntries == 0 {
		return nil, fmt.Errorf("no idealista.com entries found in HAR (%s)", path)
	}
	if len(cookies) == 0 {
		return nil, errors.New("idealista entries found but no cookies extracted")
	}
	return cookies, nil
}

// HasCookie reports whether the given list contains a cookie with that name
// (case-insensitive). Used to confirm that critical cookies (e.g. "datadome")
// are present.
func HasCookie(cookies []*http.Cookie, name string) bool {
	low := strings.ToLower(name)
	for _, c := range cookies {
		if strings.ToLower(c.Name) == low {
			return true
		}
	}
	return false
}

// MissingCritical returns the list of CriticalCookies that are absent from
// the supplied slice. An empty result means the HAR looks complete.
func MissingCritical(cookies []*http.Cookie) []string {
	var missing []string
	for _, name := range CriticalCookies {
		if !HasCookie(cookies, name) {
			missing = append(missing, name)
		}
	}
	return missing
}

func defaultIfEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
