package ehentai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Site identifies the upstream host a Client talks to.
type Site string

const (
	// SiteEHentai is the public E-Hentai site (https://e-hentai.org).
	SiteEHentai Site = "e-hentai"
	// SiteExHentai is the ExHentai site (https://exhentai.org).
	SiteExHentai Site = "exhentai"
)

// SiteBaseURL returns the canonical origin for site. The zero Site defaults to
// SiteEHentai.
func (s Site) BaseURL() (*url.URL, error) {
	_, raw, err := normalizeSite(s)
	if err != nil {
		return nil, err
	}
	return url.Parse(raw)
}

func normalizeSite(s Site) (Site, string, error) {
	key := strings.ToLower(strings.TrimSpace(string(s)))
	switch key {
	case "", "e-hentai", "ehentai", "e-hentai.org", "eh":
		return SiteEHentai, "https://e-hentai.org", nil
	case "exhentai", "ex-hentai", "exhentai.org", "ex":
		return SiteExHentai, "https://exhentai.org", nil
	default:
		return "", "", fmt.Errorf("%w: unknown site %q (want %q or %q)", ErrInvalidConfig, s, SiteEHentai, SiteExHentai)
	}
}

// Default client settings. A zero Config uses these values.
const (
	// layoutCookieName/layoutCookieValue pin the list layout selector cookie
	// to Extended (`sl=dm_2`), the layout the parser is adapted to.
	layoutCookieName  = "sl"
	layoutCookieValue = "dm_2"

	DefaultTimeout          = 30 * time.Second
	DefaultMaxRetries       = 2
	DefaultRetryDelay       = 200 * time.Millisecond
	DefaultRequestInterval  = time.Second
	DefaultMaxResponseBytes = int64(10 << 20) // 10 MiB
	DefaultUserAgent        = "e-hentai-parser/1.0 (+https://github.com/yusgsysh/e-hentai-parser)"
	maxRetriesLimit         = 10
	maxRetryAfter           = 60 * time.Second
	maxRedirects            = 5
	maxCookieBytes          = 8 << 10

	// layoutCookieName pins listing pages to the Extended layout this SDK is
	// adapted to. dm_2 is the Extended display mode.
	layoutCookieName  = "sl"
	layoutCookieValue = "dm_2"
)

// Config configures a Client. The zero value is usable and talks to
// SiteEHentai with the default timeout, retry, rate-limit and size limits.
//
// HTTPClient, Transport and Proxy are mutually exclusive layers: HTTPClient is
// used as-is (shallow-copied so its fields are never mutated); otherwise a
// client is built from Transport, or from a cloned default transport when
// Proxy is set.
//
// Cookie and CookieJar are applied to the client's cookie jar. An externally
// supplied HTTPClient or CookieJar is never mutated; Config cookies are added
// to the selected jar. The client wraps that jar so every request carries the
// pinned listing layout cookie sl=dm_2, overriding caller or upstream values.
//
// RequestInterval defaults to one second. Set a negative duration to disable
// client-side request spacing (for example in tests). A negative Timeout
// disables the per-request deadline.
type Config struct {
	Site Site

	// BaseURL overrides the canonical origin. It is primarily useful for
	// proxies and tests; it must use http or https and must not contain
	// userinfo, query or fragment.
	BaseURL *url.URL

	// HTTPClient is an optional external client. Its configuration is copied,
	// not mutated. When set, Transport and Proxy must be nil.
	HTTPClient *http.Client
	// CookieJar is an optional external jar. When nil, an external client's
	// jar is reused, or a new standard cookiejar is created.
	CookieJar http.CookieJar
	// Transport is an optional RoundTripper for the SDK-created client.
	Transport http.RoundTripper
	// Proxy routes SDK-created client requests through this HTTP/HTTPS proxy.
	Proxy *url.URL

	// Cookie is a raw Cookie header value, for example
	// "ipb_member_id=...; ipb_pass_hash=...; igneous=...".
	// The SDK never reads environment variables itself; callers may load this
	// string from their configuration or environment before calling NewClient.
	Cookie string

	// UserAgent overrides the default User-Agent.
	UserAgent string
	// Timeout bounds each HTTP attempt (including response body reading).
	Timeout time.Duration
	// MaxRetries is the number of retries after the first attempt. 0 selects
	// DefaultMaxRetries; a negative value disables retries.
	MaxRetries int
	// RetryDelay is the base exponential backoff between retries.
	RetryDelay time.Duration
	// RequestInterval is the minimum spacing between request starts.
	RequestInterval time.Duration
	// MaxResponseBytes caps each response body. 0 selects the 10 MiB default.
	MaxResponseBytes int64
	// CheckRedirect is an optional additional redirect policy. The default
	// same-origin and max-five-hops checks always run first.
	CheckRedirect func(req *http.Request, via []*http.Request) error
}

// Client is a concurrency-safe E-Hentai / ExHentai SDK client.
type Client struct {
	site       Site
	baseURL    *url.URL
	http       *http.Client
	userAgent  string
	timeout    time.Duration
	maxRetries int
	retryDelay time.Duration
	maxBytes   int64
	limiter    rateLimiter
}

type rateLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

// NewClient validates cfg, prepares cookie/cache-safe HTTP plumbing and returns
// a Client. It performs no network requests.
func NewClient(cfg Config) (*Client, error) {
	site, defaultBase, err := normalizeSite(cfg.Site)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(defaultBase)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	base.Path = "/"
	if cfg.BaseURL != nil {
		base = cloneURL(cfg.BaseURL)
		if err := validateBaseURL(base); err != nil {
			return nil, err
		}
	}

	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	if timeout < 0 {
		timeout = 0
	}
	retries := cfg.MaxRetries
	if retries == 0 {
		retries = DefaultMaxRetries
	}
	if retries < 0 {
		retries = 0
	}
	if retries > maxRetriesLimit {
		return nil, fmt.Errorf("%w: MaxRetries %d exceeds limit %d", ErrInvalidConfig, retries, maxRetriesLimit)
	}
	retryDelay := cfg.RetryDelay
	if retryDelay == 0 {
		retryDelay = DefaultRetryDelay
	}
	if retryDelay < 0 {
		return nil, fmt.Errorf("%w: RetryDelay must not be negative", ErrInvalidConfig)
	}
	interval := cfg.RequestInterval
	if interval == 0 {
		interval = DefaultRequestInterval
	} else if interval < 0 {
		interval = 0
	}
	maxBytes := cfg.MaxResponseBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxResponseBytes
	}
	if maxBytes < 0 {
		return nil, fmt.Errorf("%w: MaxResponseBytes must be positive", ErrInvalidConfig)
	}
	userAgent := strings.TrimSpace(cfg.UserAgent)
	if userAgent == "" {
		userAgent = DefaultUserAgent
	}
	if cfg.HTTPClient != nil && (cfg.Transport != nil || cfg.Proxy != nil) {
		return nil, fmt.Errorf("%w: HTTPClient cannot be combined with Transport or Proxy", ErrInvalidConfig)
	}
	if cfg.Transport != nil && cfg.Proxy != nil {
		return nil, fmt.Errorf("%w: Transport cannot be combined with Proxy", ErrInvalidConfig)
	}
	if cfg.Proxy != nil {
		if err := validateProxyURL(cfg.Proxy); err != nil {
			return nil, err
		}
	}

	jar := cfg.CookieJar
	if jar == nil && cfg.HTTPClient != nil {
		jar = cfg.HTTPClient.Jar
	}
	if jar == nil {
		jar, err = cookiejar.New(nil)
		if err != nil {
			return nil, fmt.Errorf("%w: create cookie jar: %v", ErrInvalidConfig, err)
		}
	}
	if strings.TrimSpace(cfg.Cookie) != "" {
		cookies, err := parseConfigCookies(cfg.Cookie, base)
		if err != nil {
			return nil, err
		}
		jar.SetCookies(base, cookies)
	}
	// Always send sl=dm_2 (Extended list layout); caller-supplied sl values and
	// upstream Set-Cookie updates for sl are overridden.
	jar = &layoutPinnedJar{next: jar}

	c := &Client{
		site:       site,
		baseURL:    base,
		userAgent:  userAgent,
		timeout:    timeout,
		maxRetries: retries,
		retryDelay: retryDelay,
		maxBytes:   maxBytes,
		limiter:    rateLimiter{interval: interval},
	}

	if cfg.HTTPClient != nil {
		// Shallow copy so the caller's client fields are never modified.
		hc := *cfg.HTTPClient
		hc.Jar = jar
		hc.Transport = newLayoutTransport(hc.Transport)
		extra := hc.CheckRedirect
		hc.CheckRedirect = c.redirectPolicy(cfg.CheckRedirect, extra)
		c.http = &hc
		return c, nil
	}

	transport := cfg.Transport
	if transport == nil {
		if cfg.Proxy != nil {
			cloned, ok := http.DefaultTransport.(*http.Transport)
			if ok {
				tr := cloned.Clone()
				tr.Proxy = http.ProxyURL(cfg.Proxy)
				transport = tr
			} else {
				transport = &http.Transport{Proxy: http.ProxyURL(cfg.Proxy)}
			}
		} else {
			transport = http.DefaultTransport
		}
	}
	c.http = &http.Client{
		Jar:           jar,
		Transport:     newLayoutTransport(transport),
		CheckRedirect: c.redirectPolicy(cfg.CheckRedirect, nil),
	}
	return c, nil
}

// layoutPinnedJar wraps a cookie jar so every request carries the pinned
// Extended layout cookie (`sl=dm_2`). Reads strip any stored sl value and
// append the pinned one; writes delegate everything else to the wrapped jar.
type layoutPinnedJar struct {
	next http.CookieJar
}

func (j *layoutPinnedJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	if j.next == nil {
		return
	}
	filtered := make([]*http.Cookie, 0, len(cookies))
	for _, c := range cookies {
		if c == nil || c.Name == layoutCookieName {
			continue
		}
		filtered = append(filtered, c)
	}
	j.next.SetCookies(u, filtered)
}

func (j *layoutPinnedJar) Cookies(u *url.URL) []*http.Cookie {
	var cookies []*http.Cookie
	if j.next != nil {
		cookies = j.next.Cookies(u)
	}
	out := make([]*http.Cookie, 0, len(cookies)+1)
	for _, c := range cookies {
		if c == nil || c.Name == layoutCookieName {
			continue
		}
		out = append(out, c)
	}
	out = append(out, &http.Cookie{Name: layoutCookieName, Value: layoutCookieValue, Path: "/"})
	return out
}

func cloneURL(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	cp := *u
	return &cp
}

func validateBaseURL(u *url.URL) error {
	if u == nil || u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("%w: base URL must include a host", ErrInvalidConfig)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("%w: base URL scheme must be http or https", ErrInvalidConfig)
	}
	if u.User != nil {
		return fmt.Errorf("%w: base URL must not contain userinfo", ErrInvalidConfig)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: base URL must not contain query or fragment", ErrInvalidConfig)
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("%w: base URL must not contain a path", ErrInvalidConfig)
	}
	u.Path = "/"
	return nil
}

func validateProxyURL(u *url.URL) error {
	if u == nil || u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("%w: proxy URL must include a host", ErrInvalidConfig)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return fmt.Errorf("%w: unsupported proxy scheme %q", ErrInvalidConfig, u.Scheme)
	}
	return nil
}

func parseConfigCookies(raw string, base *url.URL) ([]*http.Cookie, error) {
	cookie := strings.TrimSpace(raw)
	if cookie == "" {
		return nil, fmt.Errorf("%w: cookie is empty", ErrInvalidConfig)
	}
	if len(cookie) > maxCookieBytes {
		return nil, fmt.Errorf("%w: cookie exceeds %d bytes", ErrInvalidConfig, maxCookieBytes)
	}
	if strings.ContainsAny(cookie, "\r\n\x00") {
		return nil, fmt.Errorf("%w: cookie contains a forbidden newline or NUL byte", ErrInvalidConfig)
	}
	pairs := 0
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, _, ok := strings.Cut(part, "=")
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("%w: cookie must contain name=value pairs separated by ';'", ErrInvalidConfig)
		}
		pairs++
	}
	if pairs == 0 {
		return nil, fmt.Errorf("%w: cookie must contain at least one name=value pair", ErrInvalidConfig)
	}
	req, err := http.NewRequest(http.MethodGet, "https://example.invalid/", nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	req.Header.Set("Cookie", cookie)
	parsed := req.Cookies()
	if len(parsed) == 0 {
		return nil, fmt.Errorf("%w: cookie contains no parsable name=value pairs", ErrInvalidConfig)
	}
	out := make([]*http.Cookie, 0, len(parsed))
	secure := strings.EqualFold(base.Scheme, "https")
	for _, ck := range parsed {
		if strings.TrimSpace(ck.Name) == "" {
			return nil, fmt.Errorf("%w: cookie contains an empty name", ErrInvalidConfig)
		}
		out = append(out, &http.Cookie{
			Name:   ck.Name,
			Value:  ck.Value,
			Path:   "/",
			Secure: secure,
		})
	}
	return out, nil
}

func (c *Client) redirectPolicy(configFn, existing func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("%w: limit %d", ErrTooManyRedirects, maxRedirects)
		}
		if req == nil || req.URL == nil {
			return fmt.Errorf("%w: missing redirect target", ErrInvalidURL)
		}
		target := req.URL
		if target.User != nil {
			return fmt.Errorf("%w: redirect target contains userinfo", ErrCrossOriginRedirect)
		}
		if !strings.EqualFold(target.Scheme, c.baseURL.Scheme) ||
			!strings.EqualFold(target.Host, c.baseURL.Host) {
			return fmt.Errorf("%w: redirected to %s", ErrCrossOriginRedirect, sanitizeURL(target.String()))
		}
		if existing != nil {
			if err := existing(req, via); err != nil {
				return err
			}
		}
		if configFn != nil {
			if err := configFn(req, via); err != nil {
				return err
			}
		}
		return nil
	}
}

// Site returns the configured site.
func (c *Client) Site() Site { return c.site }

// BaseURL returns a copy of the client's effective origin.
func (c *Client) BaseURL() *url.URL { return cloneURL(c.baseURL) }

type pageResponse struct {
	body     []byte
	status   int
	finalURL *url.URL
	header   http.Header
}

type requestError struct {
	method string
	url    string
	err    error
}

func (e *requestError) Error() string {
	return fmt.Sprintf("ehentai: %s %s: %v", e.method, e.url, e.err)
}

func (e *requestError) Unwrap() error { return e.err }

func (c *Client) do(ctx context.Context, method string, target *url.URL) (*pageResponse, error) {
	return c.doRequest(ctx, method, target, nil, "")
}

// doRequest executes a request with an optional body. The body bytes are
// replayed on every retry attempt; callers must only pass idempotent bodies.
func (c *Client) doRequest(ctx context.Context, method string, target *url.URL, body []byte, contentType string) (*pageResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		res, retryAfter, retryable, err := c.doOnce(ctx, method, target, body, contentType)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retryable || attempt == c.maxRetries || ctx.Err() != nil {
			return nil, err
		}
		delay := c.retryDelay << attempt
		if delay <= 0 || delay > maxRetryAfter {
			delay = c.retryDelay
		}
		if retryAfter > delay {
			delay = retryAfter
		}
		if delay > maxRetryAfter {
			// Waiting longer than the safety cap would ignore the caller's
			// time budget; return the original status/error instead.
			return nil, lastErr
		}
		if err := sleepContext(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (c *Client) doOnce(ctx context.Context, method string, target *url.URL, body []byte, contentType string) (res *pageResponse, retryAfter time.Duration, retryable bool, err error) {
	if err := c.limiter.wait(ctx); err != nil {
		return nil, 0, false, err
	}
	attemptCtx := ctx
	var cancel context.CancelFunc
	if c.timeout > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, c.timeout)
	} else {
		attemptCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	var reqBody io.Reader
	if body != nil {
		reqBody = bytes.NewReader(body)
	}
	req, reqErr := http.NewRequestWithContext(attemptCtx, method, target.String(), reqBody)
	if reqErr != nil {
		return nil, 0, false, fmt.Errorf("%w: cannot build request", ErrInvalidURL)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	req.Header.Set("Accept-Language", "en-US,en;q=0.8")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, 0, false, ctxErr
		}
		inner, timeout := unwrapRequestError(err)
		if timeout || attemptCtx.Err() == context.DeadlineExceeded {
			return nil, 0, false, &requestError{method: method, url: sanitizeURL(target.String()), err: context.DeadlineExceeded}
		}
		retry := !errors.Is(inner, ErrTooManyRedirects) && !errors.Is(inner, ErrCrossOriginRedirect) && !errors.Is(inner, ErrInvalidURL)
		if errors.Is(inner, context.Canceled) || errors.Is(inner, context.DeadlineExceeded) {
			retry = false
		}
		return nil, 0, retry, &requestError{method: method, url: sanitizeURL(target.String()), err: inner}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// Drain a bounded amount so keep-alive connections can be reused,
		// without trusting the server's body size.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		statusErr := &HTTPStatusError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
			Method:     method,
			URL:        sanitizeURL(target.String()),
		}
		ra := parseRetryAfter(resp.Header.Get("Retry-After"))
		retry := retryableStatus(resp.StatusCode)
		return nil, ra, retry, statusErr
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, c.maxBytes+1))
	if readErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, 0, false, ctxErr
		}
		if attemptCtx.Err() == context.DeadlineExceeded {
			return nil, 0, false, &requestError{method: method, url: sanitizeURL(target.String()), err: context.DeadlineExceeded}
		}
		inner, timeout := unwrapRequestError(readErr)
		return nil, 0, !timeout, &requestError{method: method, url: sanitizeURL(target.String()), err: inner}
	}
	if int64(len(body)) > c.maxBytes {
		clear(body)
		return nil, 0, false, wrapSentinel(ErrResponseTooLarge, "response exceeds %d bytes", c.maxBytes)
	}
	finalURL := cloneURL(target)
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = cloneURL(resp.Request.URL)
	}
	return &pageResponse{
		body:     body,
		status:   resp.StatusCode,
		finalURL: finalURL,
		header:   resp.Header.Clone(),
	}, 0, false, nil
}

func unwrapRequestError(err error) (inner error, timeout bool) {
	inner = err
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			timeout = true
		}
		if ue.Err != nil {
			inner = ue.Err
		}
	}
	var ne net.Error
	if errors.As(inner, &ne) && ne.Timeout() {
		timeout = true
	}
	return inner, timeout
}

func retryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d < 0 {
			return 0
		}
		return d
	}
	return 0
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (l *rateLimiter) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.interval <= 0 {
		return nil
	}
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	wait := l.next.Sub(now)
	l.next = l.next.Add(l.interval)
	l.mu.Unlock()
	if wait > 0 {
		return sleepContext(ctx, wait)
	}
	return nil
}
