package main

import (
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

const (
	dummyAPIUID  = "100001"
	dummyAPIKey  = "00000000000000000000000000000000"
	redacted     = "REDACTED"
	redactedMail = "REDACTED_EMAIL"
)

// credentialNames covers API credentials, session/account identifiers and
// common personal account fields. Names are matched case-insensitively with
// word boundaries.
const credentialNames = `api[-_]?uid|api[-_]?key|authenticity_token|refresh_token|access_token|display_name|displayname|ipb_member_id|ipb_pass_hash|cf_clearance|session_token|session_id|sessionid|user_name|username|user_id|userid|pass_hash|csrf_token|igneous|e_mail|email|csrf|uid|sk`

var (
	credentialNameRe   = regexp.MustCompile(`(?i)\b(` + credentialNames + `)\b`)
	credentialAssignRe = regexp.MustCompile(`(?i)\b(?:` + credentialNames + `)\b["']?[ \t]*[:=][ \t]*`)

	credQuoteDoubleRe   = regexp.MustCompile(`(?i)(\b(?:` + credentialNames + `)\b["']?[ \t]*[:=][ \t]*)("[^"\r\n]*")`)
	credQuoteSingleRe   = regexp.MustCompile(`(?i)(\b(?:` + credentialNames + `)\b["']?[ \t]*[:=][ \t]*)('[^'\r\n]*')`)
	credQuoteBacktickRe = regexp.MustCompile("(?i)(\\b(?:" + credentialNames + ")\\b[\"']?[ \\t]*[:=][ \\t]*)(`[^`\\r\\n]*`)")
	credUnquotedRe      = regexp.MustCompile(`(?i)(\b(?:` + credentialNames + `)\b["']?[ \t]*[:=][ \t]*)([^"'` + "`" + ` \t\r\n;<>&}][^"'` + "`" + `\r\n;<>&}]*)`)

	emailRe     = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	emailScanRe = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)

	loggedInAsRe = regexp.MustCompile(`(?i)(logged in as[ \t]*(?:<[^>]*>[ \t]*)*)([^<\r\n]+)`)
)

// SanitizeSummary reports how many replacements were applied without
// including any sensitive source value.
type SanitizeSummary struct {
	Redactions int
}

var placeholderValues = []string{dummyAPIUID, dummyAPIKey, redacted, redactedMail}

type secretMatcher struct {
	variants []string
}

func newSecretMatcher(secrets []string) (*secretMatcher, error) {
	seen := map[string]bool{}
	var variants []string
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if len(secret) < 4 {
			return nil, errors.New("sensitive value is shorter than 4 bytes; cannot redact it reliably")
		}
		all := []string{
			secret,
			html.EscapeString(secret),
			url.QueryEscape(secret),
			url.PathEscape(secret),
		}
		for _, v := range all {
			if v == "" || seen[v] {
				continue
			}
			for _, p := range placeholderValues {
				if strings.Contains(p, v) {
					return nil, errors.New("sensitive value collides with a redaction placeholder; cannot redact it reliably")
				}
			}
			seen[v] = true
			variants = append(variants, v)
		}
	}
	sort.Slice(variants, func(i, j int) bool {
		if len(variants[i]) != len(variants[j]) {
			return len(variants[i]) > len(variants[j])
		}
		return variants[i] < variants[j]
	})
	return &secretMatcher{variants: variants}, nil
}

func (m *secretMatcher) redact(s string) (string, int) {
	total := 0
	for _, v := range m.variants {
		n := strings.Count(s, v)
		if n == 0 {
			continue
		}
		s = strings.ReplaceAll(s, v, redacted)
		total += n
	}
	return s, total
}

func (m *secretMatcher) remains(s string) bool {
	for _, v := range m.variants {
		if strings.Contains(s, v) {
			return true
		}
	}
	return false
}

func normalizeFieldName(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	raw = strings.ReplaceAll(raw, "_", "")
	raw = strings.ReplaceAll(raw, "-", "")
	return raw
}

var sensitiveFieldNames = map[string]bool{
	"apiuid": true, "apikey": true,
	"ipbmemberid": true, "ipbpasshash": true, "igneous": true, "cfclearance": true,
	"passhash": true, "sessionid": true, "sessiontoken": true,
	"userid": true, "uid": true, "username": true, "usernam": true,
	"displayname": true, "email": true, "emailaddress": true,
	"authenticitytoken": true, "csrftoken": true, "csrf": true,
	"accesstoken": true, "refreshtoken": true, "sk": true, "cookie": true,
}

func isSensitiveFieldName(name string) bool {
	return sensitiveFieldNames[normalizeFieldName(name)]
}

func expectedCredentialValue(prefix string) string {
	m := credentialNameRe.FindStringSubmatch(prefix)
	if len(m) < 2 {
		return redacted
	}
	switch normalizeFieldName(m[1]) {
	case "apiuid":
		return dummyAPIUID
	case "apikey":
		return dummyAPIKey
	default:
		return redacted
	}
}

func replaceCredentialMatches(re *regexp.Regexp, input string, count *int) string {
	return re.ReplaceAllStringFunc(input, func(match string) string {
		sub := re.FindStringSubmatch(match)
		if len(sub) < 3 {
			return match
		}
		prefix, literal := sub[1], sub[2]
		want := expectedCredentialValue(prefix)
		var out string
		if len(literal) >= 2 && (literal[0] == '"' || literal[0] == '\'' || literal[0] == '`') && literal[len(literal)-1] == literal[0] {
			q := literal[0]
			out = prefix + string(q) + want + string(q)
		} else {
			out = prefix + want
		}
		if out != match {
			*count++
		}
		return out
	})
}

// scanCredentialLeaks rejects output where any credential/account assignment
// still has a value other than the deterministic placeholder (or has a
// malformed/unclosed value we cannot reason about).
func scanCredentialLeaks(s string) error {
	matches := credentialAssignRe.FindAllStringIndex(s, -1)
	for _, loc := range matches {
		matchText := s[loc[0]:loc[1]]
		prefix := matchText
		name := credentialNameRe.FindStringSubmatch(prefix)
		if len(name) < 2 {
			continue
		}
		want := expectedCredentialValue(prefix)
		rest := s[loc[1]:]
		value, ok := readCredentialValue(rest)
		if !ok {
			return fmt.Errorf("unable to reliably redact credential/account field %q (unclosed or malformed value)", name[1])
		}
		if value != want {
			return fmt.Errorf("unable to reliably redact credential/account field %q (unexpected value remains)", name[1])
		}
	}
	return nil
}

func readCredentialValue(rest string) (string, bool) {
	if rest == "" {
		return "", false
	}
	switch rest[0] {
	case '"', '\'', '`':
		q := rest[0]
		end := strings.IndexByte(rest[1:], q)
		if end < 0 {
			return "", false
		}
		return rest[1 : 1+end], true
	}
	end := strings.IndexAny(rest, ";<>&}\r\n\"'`")
	if end < 0 {
		end = len(rest)
	}
	return strings.TrimSpace(rest[:end]), true
}

func scanLoggedInAs(s string) error {
	for _, m := range loggedInAsRe.FindAllStringSubmatch(s, -1) {
		if len(m) < 3 {
			continue
		}
		if strings.TrimSpace(m[2]) != redacted {
			return errors.New("unable to reliably redact account display text (logged in as ...)")
		}
	}
	return nil
}

// scanSanitized checks a fixture that is about to be saved or is being
// validated offline. It does not know the original cookie, but verifies every
// known credential/account assignment carries only a deterministic placeholder
// and no email address remains.
func scanSanitized(data []byte) error {
	s := string(data)
	if err := scanCredentialLeaks(s); err != nil {
		return err
	}
	if emailScanRe.MatchString(s) {
		return errors.New("email address remains in sanitized HTML")
	}
	if err := scanLoggedInAs(s); err != nil {
		return err
	}
	return nil
}

// sanitizeHTML transforms raw HTML in memory into a safe fixture. It replaces
// configured secrets, API credentials, account fields, email addresses and
// "logged in as" text, then verifies that no known leak remains. On error the
// caller must refuse to save the page.
func sanitizeHTML(data []byte, secrets []string) ([]byte, SanitizeSummary, error) {
	var summary SanitizeSummary
	matcher, err := newSecretMatcher(secrets)
	if err != nil {
		return nil, summary, err
	}
	s := string(data)

	s, n := matcher.redact(s)
	summary.Redactions += n

	count := 0
	for _, re := range []*regexp.Regexp{credQuoteDoubleRe, credQuoteSingleRe, credQuoteBacktickRe, credUnquotedRe} {
		s = replaceCredentialMatches(re, s, &count)
	}
	summary.Redactions += count

	emailCount := 0
	s = emailRe.ReplaceAllStringFunc(s, func(match string) string {
		emailCount++
		return redactedMail
	})
	summary.Redactions += emailCount

	loggedInCount := 0
	s = loggedInAsRe.ReplaceAllStringFunc(s, func(match string) string {
		m := loggedInAsRe.FindStringSubmatch(match)
		if len(m) < 3 {
			return match
		}
		out := m[1] + redacted
		if out != match {
			loggedInCount++
		}
		return out
	})
	summary.Redactions += loggedInCount

	if matcher.remains(s) {
		return nil, summary, errors.New("unable to reliably redact: a configured secret still appears in the page")
	}
	if err := scanSanitized([]byte(s)); err != nil {
		return nil, summary, fmt.Errorf("unable to reliably redact: %w", err)
	}
	return []byte(s), summary, nil
}

// sanitizeStoredURL removes secrets and sensitive query parameter values
// before a URL is written to the manifest.
func sanitizeStoredURL(raw string, secrets []string) (string, error) {
	matcher, err := newSecretMatcher(secrets)
	if err != nil {
		return "", err
	}
	cleaned, _ := matcher.redact(strings.TrimSpace(raw))
	cleaned = emailRe.ReplaceAllString(cleaned, redactedMail)
	u, err := url.Parse(cleaned)
	if err != nil {
		return "", fmt.Errorf("invalid URL for manifest: %w", err)
	}
	u.User = nil
	u.Fragment = ""
	q := u.Query()
	for key, vals := range q {
		if !isSensitiveFieldName(key) {
			continue
		}
		for i := range vals {
			vals[i] = redacted
		}
		q[key] = vals
	}
	u.RawQuery = q.Encode()
	out := u.String()
	if matcher.remains(out) {
		return "", errors.New("unable to reliably redact: a configured secret still appears in the source URL")
	}
	return out, nil
}

// validateStoredURL verifies a URL recorded in the manifest has no personal
// parameters or credentials.
func validateStoredURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL %q: %w", raw, err)
	}
	if u.User != nil {
		return errors.New("stored URL contains userinfo")
	}
	for key, vals := range u.Query() {
		if !isSensitiveFieldName(key) {
			continue
		}
		for _, v := range vals {
			if v != redacted {
				return fmt.Errorf("stored URL contains unredacted sensitive parameter %q", key)
			}
		}
	}
	return nil
}
