// Package scraper — TLS-fingerprinted HTTP client.
//
// idealista.com is fronted by DataDome which inspects the TLS ClientHello
// fingerprint (JA3) on top of cookies. Using net/http would be detected
// immediately, so we use bogdanfinn/tls-client which mimics a real Chrome 131
// fingerprint at the TLS layer.
//
// Note on types: bogdanfinn/tls-client uses a forked net/http called
// `bogdanfinn/fhttp`. Inside this file we use fhttp for everything that
// touches the underlying client, and convert at the boundary so the rest of
// the application can keep using the standard net/http types (which is what
// HAR cookies and Wails JSON marshalling expect).
package scraper

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
)

// IdealistaHomeURL is the URL hit by TestConnection.
const IdealistaHomeURL = "https://www.idealista.com/"

// chromeHeaders mimics a real Chrome 131 navigation request. Order matters
// for some anti-bot stacks (DataDome checks header ordering); the underlying
// tls-client preserves insertion order.
var chromeHeaders = [][2]string{
	{"User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"},
	{"Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8"},
	{"Accept-Language", "es-ES,es;q=0.9,en;q=0.8"},
	{"Accept-Encoding", "gzip, deflate, br, zstd"},
	{"Cache-Control", "max-age=0"},
	{"Sec-Ch-Ua", `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`},
	{"Sec-Ch-Ua-Mobile", "?0"},
	{"Sec-Ch-Ua-Platform", `"Windows"`},
	{"Sec-Fetch-Dest", "document"},
	{"Sec-Fetch-Mode", "navigate"},
	{"Sec-Fetch-Site", "none"},
	{"Sec-Fetch-User", "?1"},
	{"Upgrade-Insecure-Requests", "1"},
}

// imageHeaders is the smaller header set used when fetching images.
var imageHeaders = [][2]string{
	{"User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"},
	{"Accept", "image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8"},
	{"Accept-Language", "es-ES,es;q=0.9,en;q=0.8"},
	{"Accept-Encoding", "gzip, deflate, br"},
	{"Sec-Ch-Ua", `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`},
	{"Sec-Ch-Ua-Mobile", "?0"},
	{"Sec-Ch-Ua-Platform", `"Windows"`},
	{"Sec-Fetch-Dest", "image"},
	{"Sec-Fetch-Mode", "no-cors"},
	{"Sec-Fetch-Site", "same-site"},
	{"Referer", "https://www.idealista.com/"},
}

// Client wraps a TLS-fingerprinted HTTP client with idealista cookies and
// browser-like headers.
type Client struct {
	http tls_client.HttpClient
}

// NewClient builds a Client and seeds its cookie jar with the provided
// cookies (typically from ParseHAR). The cookies arrive as net/http.Cookie
// because that's the public API surface — we convert to fhttp.Cookie inside.
func NewClient(cookies []*http.Cookie) (*Client, error) {
	jar := tls_client.NewCookieJar()

	options := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(30),
		tls_client.WithClientProfile(profiles.Chrome_131),
		tls_client.WithCookieJar(jar),
	}

	httpClient, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), options...)
	if err != nil {
		return nil, fmt.Errorf("build tls client: %w", err)
	}

	if len(cookies) > 0 {
		idealistaURL, _ := url.Parse(IdealistaHomeURL)
		jar.SetCookies(idealistaURL, toFHTTPCookies(cookies))
	}

	return &Client{http: httpClient}, nil
}

// GetHTML performs a navigation-style GET and returns the response body as a
// string. It returns an error if the status code is not 2xx (so callers don't
// have to remember to check).
func (c *Client) GetHTML(targetURL string) (string, error) {
	req, err := fhttp.NewRequest("GET", targetURL, nil)
	if err != nil {
		return "", fmt.Errorf("new request: %w", err)
	}
	for _, h := range chromeHeaders {
		req.Header.Set(h[0], h[1])
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &HTTPError{
			URL:        targetURL,
			StatusCode: resp.StatusCode,
			BodyHint:   firstNBytes(body, 256),
		}
	}
	return string(body), nil
}

// GetImage fetches a binary asset (typically a JPEG) using the same TLS-
// fingerprinted client with image-style headers.
func (c *Client) GetImage(targetURL string) ([]byte, error) {
	req, err := fhttp.NewRequest("GET", targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("new image request: %w", err)
	}
	for _, h := range imageHeaders {
		req.Header.Set(h[0], h[1])
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do image request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &HTTPError{
			URL:        targetURL,
			StatusCode: resp.StatusCode,
		}
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read image body: %w", err)
	}
	if len(body) == 0 {
		return nil, errors.New("empty image body")
	}
	return body, nil
}

// TestConnection performs a smoke-test request to the idealista home page and
// reports whether the cookies are valid.
func (c *Client) TestConnection() (ok bool, reason string) {
	body, err := c.GetHTML(IdealistaHomeURL)
	if err != nil {
		var he *HTTPError
		if errors.As(err, &he) {
			if he.StatusCode == 403 {
				return false, "403 Forbidden — DataDome blocked the request (cookies expired or HAR missing 'datadome')"
			}
			return false, fmt.Sprintf("HTTP %d", he.StatusCode)
		}
		return false, "network error: " + err.Error()
	}

	if strings.Contains(body, "captcha-delivery") || strings.Contains(body, "geo.captcha-delivery.com") {
		return false, "DataDome captcha challenge served (cookies invalid)"
	}
	if !strings.Contains(strings.ToLower(body), "idealista") {
		return false, "homepage did not contain expected markers"
	}
	return true, "OK"
}

// HTTPError is returned for non-2xx responses.
type HTTPError struct {
	URL        string
	StatusCode int
	BodyHint   string // first ~256 bytes for diagnostics
}

func (e *HTTPError) Error() string {
	if e.BodyHint != "" {
		return fmt.Sprintf("HTTP %d on %s — %s", e.StatusCode, e.URL, e.BodyHint)
	}
	return fmt.Sprintf("HTTP %d on %s", e.StatusCode, e.URL)
}

func firstNBytes(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[:n])
}

// toFHTTPCookies converts a slice of net/http.Cookie pointers into the
// equivalent fhttp.Cookie pointers required by tls-client's cookie jar.
func toFHTTPCookies(in []*http.Cookie) []*fhttp.Cookie {
	out := make([]*fhttp.Cookie, len(in))
	for i, c := range in {
		out[i] = &fhttp.Cookie{
			Name:     c.Name,
			Value:    c.Value,
			Path:     c.Path,
			Domain:   c.Domain,
			Expires:  c.Expires,
			HttpOnly: c.HttpOnly,
			Secure:   c.Secure,
		}
	}
	return out
}
