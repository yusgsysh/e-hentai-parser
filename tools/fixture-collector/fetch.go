package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultTimeout  = 30 * time.Second
	defaultMaxBytes = 10 << 20 // 10 MiB
	userAgent       = "e-hentai-parser-fixture-collector/1.0 (+https://github.com/yusgsysh/e-hentai-parser)"
)

type collectorOptions struct {
	Site         SiteInfo
	CookieHeader string
	Identifiers  []string
	Delay        time.Duration
	Timeout      time.Duration
	MaxBytes     int64
	Clock        func() time.Time
	RoundTripper http.RoundTripper
}

type collector struct {
	site     SiteInfo
	client   *http.Client
	cookie   string
	secrets  []string
	delay    time.Duration
	limiter  *rateLimiter
	maxBytes int64
	clock    func() time.Time
}

type rateLimiter struct {
	mu    sync.Mutex
	last  time.Time
	delay time.Duration
}

func (l *rateLimiter) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.delay <= 0 {
		return nil
	}
	if !l.last.IsZero() {
		wait := l.last.Add(l.delay).Sub(time.Now())
		if wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
	}
	l.last = time.Now()
	return nil
}

func isLoopbackHost(host string) bool {
	hostname := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		hostname = h
	}
	if strings.EqualFold(hostname, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(hostname, "[]"))
	return ip != nil && ip.IsLoopback()
}

func newCollector(opts collectorOptions) (*collector, error) {
	if opts.Site.BaseURL == nil || opts.Site.BaseURL.Host == "" {
		return nil, errors.New("site base URL is required")
	}
	switch strings.ToLower(opts.Site.BaseURL.Scheme) {
	case "https":
	case "http":
		if !isLoopbackHost(opts.Site.BaseURL.Host) {
			return nil, fmt.Errorf("site base URL must use https (http is only allowed for loopback tests): %s", opts.Site.BaseURL)
		}
	default:
		return nil, fmt.Errorf("site base URL must use https: %s", opts.Site.BaseURL)
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.Timeout < 0 {
		return nil, errors.New("timeout must be positive")
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = defaultMaxBytes
	}
	if opts.MaxBytes < 0 {
		return nil, errors.New("max response size must be positive")
	}
	if opts.Delay < 0 {
		return nil, errors.New("request delay cannot be negative")
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	cookie := opts.CookieHeader
	if cookie != "" {
		validated, err := validateCookie(cookie)
		if err != nil {
			return nil, err
		}
		cookie = validated
	}
	cookieSecrets, err := cookieSecretValues(cookie)
	if err != nil {
		return nil, err
	}
	var secrets []string
	seen := map[string]bool{}
	for _, s := range append(append([]string(nil), cookieSecrets...), opts.Identifiers...) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		secrets = append(secrets, s)
	}
	if _, err := newSecretMatcher(secrets); err != nil {
		return nil, err
	}
	c := &collector{
		site:     opts.Site,
		cookie:   cookie,
		secrets:  secrets,
		delay:    opts.Delay,
		limiter:  &rateLimiter{delay: opts.Delay},
		maxBytes: opts.MaxBytes,
		clock:    opts.Clock,
	}
	c.client = &http.Client{
		Timeout:       opts.Timeout,
		Transport:     opts.RoundTripper,
		CheckRedirect: c.checkRedirect,
	}
	return c, nil
}

func (c *collector) sameOrigin(u *url.URL) bool {
	if u == nil || c.site.BaseURL == nil {
		return false
	}
	return strings.EqualFold(u.Scheme, c.site.BaseURL.Scheme) &&
		strings.EqualFold(u.Host, c.site.BaseURL.Host) &&
		u.User == nil
}

func (c *collector) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects (limit 5)")
	}
	if !c.sameOrigin(req.URL) {
		return fmt.Errorf("redirect to disallowed origin %q", req.URL.Host)
	}
	return nil
}

func (c *collector) resolveURL(ref string) (*url.URL, error) {
	r, err := url.Parse(ref)
	if err != nil {
		return nil, err
	}
	return c.site.BaseURL.ResolveReference(r), nil
}

type httpResult struct {
	body        []byte
	status      int
	contentType string
	finalURL    *url.URL
	fetchedAt   time.Time
}

func (c *collector) request(ctx context.Context, target *url.URL, validateFinal func(*url.URL) error) (*httpResult, error) {
	if !c.sameOrigin(target) {
		return nil, newPageError("url", "request target is outside the configured site")
	}
	if err := c.limiter.wait(ctx); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, newPageError("network", "request cancelled while waiting for the rate limiter")
		}
		return nil, newPageError("network", "rate limiter wait failed: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, newPageError("url", "build request: %v", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	req.Header.Set("Accept-Language", "en-US,en;q=0.8")
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		kind := "network"
		if strings.Contains(err.Error(), "redirect") || strings.Contains(err.Error(), "disallowed origin") {
			kind = "redirect"
		}
		return nil, newPageError(kind, "request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		kind := "http"
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			kind = "auth"
		case http.StatusTooManyRequests, http.StatusServiceUnavailable:
			kind = "rate_limited"
		}
		return nil, newPageError(kind, "unexpected HTTP status %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	contentType := resp.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || (mediaType != "text/html" && mediaType != "application/xhtml+xml") {
		return nil, newPageError("content_type", "unexpected Content-Type %q (want text/html)", contentType)
	}
	finalURL := resp.Request.URL
	if finalURL == nil {
		finalURL = target
	}
	if !c.sameOrigin(finalURL) {
		return nil, newPageError("url", "final URL is outside the configured site")
	}
	if validateFinal != nil {
		if err := validateFinal(finalURL); err != nil {
			return nil, newPageError("url", "final URL rejected: %v", err)
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBytes+1))
	if err != nil {
		return nil, newPageError("network", "read response body: %v", err)
	}
	if int64(len(body)) > c.maxBytes {
		clear(body)
		return nil, newPageError("size", "response exceeds maximum size of %d bytes", c.maxBytes)
	}
	return &httpResult{
		body:        body,
		status:      resp.StatusCode,
		contentType: contentType,
		finalURL:    finalURL,
		fetchedAt:   c.clock().UTC(),
	}, nil
}

type fetchedPage struct {
	sanitized   []byte
	summary     SanitizeSummary
	status      int
	contentType string
	finalURL    *url.URL
	sourceURL   *url.URL
	fetchedAt   time.Time
}

// fetchPage downloads one page, validates its HTTP metadata, status page
// features and page-type markers, sanitizes it in memory and validates the
// sanitized result. Raw HTML is never written anywhere. The returned bytes are
// safe to store.
func (c *collector) fetchPage(ctx context.Context, typ PageType, rawURL string) (*fetchedPage, error) {
	target, err := ValidatePageURL(c.site, typ, rawURL)
	if err != nil {
		return nil, newPageError("url", "%v", err)
	}
	res, err := c.request(ctx, target, func(final *url.URL) error {
		_, err := ValidatePageURL(c.site, typ, final.String())
		return err
	})
	if err != nil {
		return nil, err
	}
	raw := res.body
	defer clear(raw)

	if err := validatePageContent(typ, raw); err != nil {
		return nil, err
	}
	sanitized, summary, err := sanitizeHTML(raw, c.secrets)
	if err != nil {
		return nil, newPageError("sanitize", "page refused: %v", err)
	}
	if err := validatePageContent(typ, sanitized); err != nil {
		return nil, newPageError("sanitize", "page refused: sanitization invalidated the expected page features: %v", err)
	}
	return &fetchedPage{
		sanitized:   sanitized,
		summary:     summary,
		status:      res.status,
		contentType: res.contentType,
		finalURL:    res.finalURL,
		sourceURL:   target,
		fetchedAt:   res.fetchedAt,
	}, nil
}

type authStatus struct {
	Authenticated bool
	Reason        string
	FinalURL      string
}

// checkAuth requests /mytags and checks that the response is the authenticated
// My Tags page (not a sad panda, login, ban or wrong page). It keeps the
// response only in memory and never writes it.
func (c *collector) checkAuth(ctx context.Context) (authStatus, error) {
	target, err := c.resolveURL("/mytags")
	if err != nil {
		return authStatus{}, err
	}
	res, err := c.request(ctx, target, func(final *url.URL) error {
		if !c.sameOrigin(final) {
			return errors.New("final URL is outside the configured site")
		}
		return nil
	})
	if err != nil {
		if pe, ok := err.(*pageError); ok && (pe.Kind == "auth" || pe.Kind == "banned" || pe.Kind == "rate_limited" || pe.Kind == "challenge") {
			return authStatus{Authenticated: false, Reason: pe.Reason}, nil
		}
		return authStatus{}, err
	}
	defer clear(res.body)

	finalPath := res.finalURL.Path
	if finalPath != "/mytags" && finalPath != "/mytags/" {
		return authStatus{Authenticated: false, Reason: fmt.Sprintf("redirected to %s instead of /mytags", finalPath), FinalURL: res.finalURL.String()}, nil
	}
	if err := validatePageContent(pageMyTags, res.body); err != nil {
		if pe, ok := err.(*pageError); ok {
			switch pe.Kind {
			case "auth", "banned", "challenge", "error_page", "marker":
				return authStatus{Authenticated: false, Reason: pe.Reason, FinalURL: res.finalURL.String()}, nil
			}
		}
		return authStatus{}, err
	}
	return authStatus{Authenticated: true, FinalURL: res.finalURL.String()}, nil
}
