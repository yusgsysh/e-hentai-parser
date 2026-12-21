package ehentai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"golang.org/x/net/html"

	"github.com/yusgsysh/e-hentai-parser/htmlscan"
)

// AuthState describes the authentication outcome of CheckAuth.
type AuthState string

const (
	// AuthAuthenticated means the response was a real authenticated page.
	AuthAuthenticated AuthState = "authenticated"
	// AuthNotLoggedIn means no valid login session was presented.
	AuthNotLoggedIn AuthState = "not_logged_in"
	// AuthSessionExpired means the session was rejected (for example an
	// ExHentai sad-panda response).
	AuthSessionExpired AuthState = "session_expired"
	// AuthPermissionDenied means the site answered 403 or equivalent.
	AuthPermissionDenied AuthState = "permission_denied"
	// AuthIPBanned means the temporary IP-ban marker was returned.
	AuthIPBanned AuthState = "ip_banned"
	// AuthRateLimited means the site answered 429/503.
	AuthRateLimited AuthState = "rate_limited"
	// AuthAccessBlocked means a challenge or access gate was returned.
	AuthAccessBlocked AuthState = "access_blocked"
	// AuthUnknown means the page was not recognisable as authenticated or
	// as one of the known rejection pages.
	AuthUnknown AuthState = "unknown"
)

// AuthStatus is the result of Client.CheckAuth. It is derived from the actual
// /mytags response, never from the mere presence of cookies.
type AuthStatus struct {
	Authenticated bool      `json:"authenticated"`
	State         AuthState `json:"state"`
	Reason        string    `json:"reason,omitempty"`
	Site          Site      `json:"site"`
	StatusCode    int       `json:"status_code,omitempty"`
	FinalURL      string    `json:"final_url,omitempty"`
}

// AuthError is returned by Client methods when the site rejects the session
// or returns an access restriction page.
type AuthError struct {
	State  AuthState
	Reason string
	Err    error
}

func (e *AuthError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("ehentai: authentication failure (%s): %s", e.State, e.Reason)
	}
	if e.Err != nil {
		return fmt.Sprintf("ehentai: authentication failure (%s): %v", e.State, e.Err)
	}
	return fmt.Sprintf("ehentai: authentication failure (%s)", e.State)
}

func (e *AuthError) Unwrap() error { return e.Err }

func (e *AuthError) Is(target error) bool {
	switch e.State {
	case AuthNotLoggedIn, AuthSessionExpired, AuthUnknown:
		if target == ErrNotAuthenticated {
			return true
		}
	case AuthPermissionDenied:
		if target == ErrPermissionDenied {
			return true
		}
	case AuthIPBanned:
		if target == ErrIPBanned {
			return true
		}
	case AuthRateLimited:
		if target == ErrRateLimited {
			return true
		}
	case AuthAccessBlocked:
		if target == ErrAccessBlocked {
			return true
		}
	}
	if target == ErrNotAuthenticated && e.Err != nil && errors.Is(e.Err, ErrNotAuthenticated) {
		return true
	}
	return false
}

// CheckAuth verifies the session against the real /mytags page. Transport and
// invalid-config errors are returned as errors; page-level rejection states are
// returned as an AuthStatus with Authenticated false and a nil error.
func (c *Client) CheckAuth(ctx context.Context) (*AuthStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target := c.resolvePath("/mytags", nil)
	res, err := c.do(ctx, http.MethodGet, target)
	if err != nil {
		st := &AuthStatus{Site: c.site}
		var statusErr *HTTPStatusError
		if errors.As(err, &statusErr) {
			st.StatusCode = statusErr.StatusCode
		}
		switch {
		case errors.Is(err, ErrNotAuthenticated):
			st.State = AuthNotLoggedIn
			st.Reason = "HTTP 401"
			return st, nil
		case errors.Is(err, ErrPermissionDenied):
			st.State = AuthPermissionDenied
			st.Reason = "HTTP 403"
			return st, nil
		case errors.Is(err, ErrRateLimited):
			st.State = AuthRateLimited
			st.Reason = "HTTP 429 or 503"
			return st, nil
		case errors.Is(err, ErrIPBanned):
			st.State = AuthIPBanned
			st.Reason = "temporary IP ban"
			return st, nil
		case errors.Is(err, ErrAccessBlocked):
			st.State = AuthAccessBlocked
			st.Reason = "access gate"
			return st, nil
		}
		return nil, err
	}
	defer clear(res.body)

	st := &AuthStatus{
		Site:       c.site,
		StatusCode: res.status,
	}
	if res.finalURL != nil {
		st.FinalURL = sanitizeURL(res.finalURL.String())
		if res.finalURL.Path != "/mytags" && res.finalURL.Path != "/mytags/" {
			st.State = AuthNotLoggedIn
			st.Reason = "redirected away from /mytags"
			return st, nil
		}
	}
	if issue := detectPageIssue(res.body, c.site); issue != issueNone {
		st.State = stateForIssue(issue)
		st.Reason = reasonForIssue(issue)
		return st, nil
	}
	if _, err := ParseMyTags(res.body); err != nil {
		if errors.Is(err, ErrParse) || errors.Is(err, ErrEmptyInput) {
			return nil, err
		}
		if !hasMyTagsMarkers(res.body) {
			st.State = AuthNotLoggedIn
			st.Reason = "response is not a My Tags page"
			return st, nil
		}
		st.State = AuthUnknown
		st.Reason = "My Tags page did not contain account credentials"
		return st, nil
	}
	st.Authenticated = true
	st.State = AuthAuthenticated
	return st, nil
}

// IsAuthenticated is a convenience wrapper around CheckAuth.
func (c *Client) IsAuthenticated(ctx context.Context) (bool, error) {
	st, err := c.CheckAuth(ctx)
	if err != nil {
		return false, err
	}
	return st.Authenticated, nil
}

type pageIssue int

const (
	issueNone pageIssue = iota
	issueEmpty
	issueEmptySkeleton
	issueSadPanda
	issueIPBanned
	issueLogin
	issueChallenge
	issueGalleryUnavailable
)

var passwordInputRe = regexp.MustCompile(`(?i)<input\b[^>]*\btype\s*=\s*["']?password\b`)

func detectPageIssue(data []byte, site Site) pageIssue {
	if len(bytes.TrimSpace(data)) == 0 {
		return issueEmpty
	}
	if containsFold(data, "this ip address has been temporarily banned") ||
		containsFold(data, "ip address has been temporarily banned") {
		return issueIPBanned
	}
	if passwordInputRe.Match(data) ||
		containsFold(data, "you are not logged in") ||
		containsFold(data, "you must be logged in") {
		return issueLogin
	}
	if containsFold(data, "just a moment...") {
		return issueChallenge
	}
	if containsFold(data, "gallery not available") ||
		containsFold(data, "this gallery has been removed") ||
		containsFold(data, "this gallery does not exist") ||
		containsFold(data, "invalid gallery") {
		return issueGalleryUnavailable
	}
	if containsFold(data, "sad panda") {
		return issueSadPanda
	}
	if isSadPandaSkeleton(data) {
		return issueEmptySkeleton
	}
	return issueNone
}

func stateForIssue(issue pageIssue) AuthState {
	switch issue {
	case issueEmpty, issueEmptySkeleton, issueSadPanda:
		return AuthSessionExpired
	case issueIPBanned:
		return AuthIPBanned
	case issueLogin:
		return AuthNotLoggedIn
	case issueChallenge:
		return AuthAccessBlocked
	case issueGalleryUnavailable:
		return AuthUnknown
	}
	return AuthUnknown
}

func reasonForIssue(issue pageIssue) string {
	switch issue {
	case issueEmpty:
		return "empty response body (sad panda or rejected session)"
	case issueEmptySkeleton:
		return "page has no visible body text (sad panda or rejected session)"
	case issueSadPanda:
		return "ExHentai sad panda rejection page"
	case issueIPBanned:
		return "temporary IP ban"
	case issueLogin:
		return "login page returned instead of the target page"
	case issueChallenge:
		return "bot challenge page returned"
	case issueGalleryUnavailable:
		return "gallery unavailable"
	}
	return ""
}

func errorForIssue(issue pageIssue, site Site) error {
	switch issue {
	case issueEmpty, issueEmptySkeleton, issueSadPanda:
		if site == SiteExHentai {
			return &AuthError{State: AuthSessionExpired, Reason: reasonForIssue(issue), Err: ErrSessionExpired}
		}
		return &AuthError{State: AuthNotLoggedIn, Reason: reasonForIssue(issue), Err: ErrNotAuthenticated}
	case issueIPBanned:
		return &AuthError{State: AuthIPBanned, Reason: reasonForIssue(issue), Err: ErrIPBanned}
	case issueLogin:
		return &AuthError{State: AuthNotLoggedIn, Reason: reasonForIssue(issue), Err: ErrNotAuthenticated}
	case issueChallenge:
		return &AuthError{State: AuthAccessBlocked, Reason: reasonForIssue(issue), Err: ErrAccessBlocked}
	case issueGalleryUnavailable:
		return fmt.Errorf("%w: %s", ErrGalleryUnavailable, reasonForIssue(issue))
	}
	return nil
}

// checkPageContent rejects empty, auth, ban, challenge and unavailable pages
// before a parser runs. It returns nil when the page looks like content.
func (c *Client) checkPageContent(data []byte) error {
	if issue := detectPageIssue(data, c.site); issue != issueNone {
		return errorForIssue(issue, c.site)
	}
	return nil
}

func (c *Client) missingPageError(data []byte, what string) error {
	if !hasPageContent(data) {
		if c.site == SiteExHentai {
			return &AuthError{State: AuthSessionExpired, Reason: "empty " + what + " response", Err: ErrSessionExpired}
		}
		return &AuthError{State: AuthNotLoggedIn, Reason: "empty " + what + " response", Err: ErrNotAuthenticated}
	}
	return wrapSentinel(ErrUnexpectedPage, "response is not a %s page", what)
}

func isSadPandaSkeleton(data []byte) bool {
	s := htmlscan.NewFiltered(data)
	for s.Next() {
		tok := s.Token()
		switch tok.Type {
		case html.TextToken:
			if s.InTag("script") || s.InTag("style") || s.InTag("head") {
				continue
			}
			if strings.TrimSpace(tok.Text) != "" {
				return false
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			switch tok.Tag {
			case "html", "head", "body", "title", "meta", "link", "base", "script", "style":
			default:
				return false
			}
		}
	}
	return true
}

func hasPageContent(data []byte) bool {
	if hasVisibleBodyText(data) {
		return true
	}
	s := htmlscan.NewFiltered(data)
	for s.Next() {
		tok := s.Token()
		if tok.Type == html.StartTagToken || tok.Type == html.SelfClosingTagToken {
			switch tok.Tag {
			case "html", "head", "body", "title", "meta", "link", "base", "script", "style":
			default:
				return true
			}
		}
	}
	return false
}

func hasVisibleBodyText(data []byte) bool {
	s := htmlscan.NewFiltered(data)
	for s.Next() {
		tok := s.Token()
		if tok.Type != html.TextToken {
			continue
		}
		if s.InTag("script") || s.InTag("style") || s.InTag("head") {
			continue
		}
		if strings.TrimSpace(tok.Text) != "" {
			return true
		}
	}
	// A tokenizer error with visible bytes still counts as body text; the
	// caller can then report a parse error rather than misclassifying auth.
	return s.Err() != nil && len(bytes.TrimSpace(data)) > 0
}

func containsFold(data []byte, needle string) bool {
	if needle == "" {
		return true
	}
	n := len(needle)
	if n > len(data) {
		return false
	}
	first := lowerASCII(needle[0])
	for i := 0; i+n <= len(data); i++ {
		if lowerASCII(data[i]) != first {
			continue
		}
		ok := true
		for j := 1; j < n; j++ {
			if lowerASCII(data[i+j]) != lowerASCII(needle[j]) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func hasMyTagsMarkers(data []byte) bool {
	return containsAttrValue(data, "usertag_form") || containsAttrValue(data, "tagset_form")
}

func containsAttrValue(data []byte, value string) bool {
	for _, quote := range []string{`"`, `'`, ``} {
		if containsFold(data, `id=`+quote+value+quote) {
			return true
		}
	}
	return false
}
