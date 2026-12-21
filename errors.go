package ehentai

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// Sentinel errors returned by the Parser and Client layers. Use errors.Is to
// test them and errors.As for the structured error types.
var (
	// ErrEmptyInput means an empty or whitespace-only HTML document was given
	// to a parser or an empty URL/argument was passed to the Client.
	ErrEmptyInput = errors.New("ehentai: empty input")
	// ErrInvalidArgument means a client argument is syntactically invalid.
	ErrInvalidArgument = errors.New("ehentai: invalid argument")
	// ErrInvalidURL means a URL is malformed or not allowed for the request.
	ErrInvalidURL = errors.New("ehentai: invalid URL")
	// ErrInvalidConfig means NewClient received an unusable Config.
	ErrInvalidConfig = errors.New("ehentai: invalid config")
	// ErrParse wraps HTML tokenizer failures and structurally broken input.
	ErrParse = errors.New("ehentai: parse error")
	// ErrUnexpectedPage means the response was not the page kind requested.
	ErrUnexpectedPage = errors.New("ehentai: unexpected page")
	// ErrNotAuthenticated means the site did not accept the current session.
	ErrNotAuthenticated = errors.New("ehentai: not authenticated")
	// ErrSessionExpired means a previously working session is no longer valid.
	ErrSessionExpired = errors.New("ehentai: session expired")
	// ErrPermissionDenied means the session is valid but lacks permission.
	ErrPermissionDenied = errors.New("ehentai: permission denied")
	// ErrIPBanned means the site returned its temporary IP-ban marker.
	ErrIPBanned = errors.New("ehentai: IP temporarily banned")
	// ErrRateLimited means the site answered 429/503 or an equivalent limit.
	ErrRateLimited = errors.New("ehentai: rate limited")
	// ErrAccessBlocked means a bot challenge or other access gate was returned.
	ErrAccessBlocked = errors.New("ehentai: access blocked")
	// ErrGalleryUnavailable means the gallery was removed, missing or invalid.
	ErrGalleryUnavailable = errors.New("ehentai: gallery unavailable")
	// ErrHTTPStatus is matched by HTTPStatusError for non-2xx responses.
	ErrHTTPStatus = errors.New("ehentai: unexpected HTTP status")
	// ErrResponseTooLarge means the response exceeded Config.MaxResponseBytes.
	ErrResponseTooLarge = errors.New("ehentai: response too large")
	// ErrTooManyRedirects means the redirect chain exceeded the policy limit.
	ErrTooManyRedirects = errors.New("ehentai: too many redirects")
	// ErrCrossOriginRedirect means a redirect left the configured origin.
	ErrCrossOriginRedirect = errors.New("ehentai: cross-origin redirect blocked")
	// ErrNoResultsTable means a list/search parser found no result table.
	ErrNoResultsTable = errors.New("ehentai: results table not found")
)

// HTTPStatusError describes an HTTP response with an unexpected status code.
// URL is sanitized (no userinfo and no sensitive query values).
type HTTPStatusError struct {
	StatusCode int
	Status     string
	Method     string
	URL        string
}

func (e *HTTPStatusError) Error() string {
	method := e.Method
	if method == "" {
		method = "GET"
	}
	status := e.Status
	if status == "" {
		status = fmt.Sprintf("%d", e.StatusCode)
	}
	return fmt.Sprintf("ehentai: HTTP %s for %s %s", status, method, e.URL)
}

// Is lets callers classify status failures as auth, permission, rate-limit or
// generic HTTP errors with errors.Is.
func (e *HTTPStatusError) Is(target error) bool {
	if target == ErrHTTPStatus {
		return true
	}
	switch {
	case e.StatusCode == 401:
		return target == ErrNotAuthenticated
	case e.StatusCode == 403:
		return target == ErrPermissionDenied
	case e.StatusCode == 429 || e.StatusCode == 503:
		return target == ErrRateLimited
	}
	return false
}

// ParseError wraps a tokenizer or structural parsing failure with the parser
// operation that failed.
type ParseError struct {
	Op  string
	Err error
}

func (e *ParseError) Error() string {
	if e.Op == "" {
		return fmt.Sprintf("ehentai: parse: %v", e.Err)
	}
	return fmt.Sprintf("ehentai: %s parse: %v", e.Op, e.Err)
}

func (e *ParseError) Unwrap() error { return e.Err }
func (e *ParseError) Is(target error) bool {
	return target == ErrParse
}

func parseErr(op string, err error) error {
	if err == nil {
		return nil
	}
	return &ParseError{Op: op, Err: err}
}

// errorCausedBy checks a sentinel without losing the original error.
func wrapSentinel(sentinel error, format string, args ...any) error {
	return fmt.Errorf("%w: %s", sentinel, fmt.Sprintf(format, args...))
}

// sensitiveQueryKey reports whether a query parameter name can carry
// credentials and must never appear in an error string.
func sensitiveQueryKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	switch {
	case k == "cookie", k == "authorization", k == "auth", k == "password", k == "passwd":
		return true
	case k == "key", k == "apikey", k == "api_key", k == "api-key":
		return true
	case k == "token", k == "access_token", k == "session", k == "sessionid", k == "sid":
		return true
	case k == "uid", k == "userid", k == "user", k == "username", k == "email":
		return true
	case strings.HasPrefix(k, "ipb_"), strings.HasPrefix(k, "csrf"), strings.Contains(k, "secret"):
		return true
	case k == "igneous", k == "sk", k == "cf_clearance", k == "apiuid":
		return true
	}
	return false
}

// sanitizeURL returns raw with userinfo and sensitive query values removed,
// safe to include in errors and logs.
func sanitizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return "<invalid URL>"
	}
	u.User = nil
	u.Fragment = ""
	if u.RawQuery != "" {
		q := u.Query()
		clean := url.Values{}
		for k, vs := range q {
			if sensitiveQueryKey(k) {
				clean.Set(k, "REDACTED")
				continue
			}
			for _, v := range vs {
				clean.Add(k, v)
			}
		}
		u.RawQuery = clean.Encode()
	}
	return u.String()
}
