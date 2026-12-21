package main

import (
	"strings"
	"testing"
)

func TestSanitizeHTMLRedactsSecretsCredentialsAndAccountData(t *testing.T) {
	secrets := []string{
		"cookie-member-987654",
		"cookie-hash-0123456789abcdef0123456789abcdef",
		"account-user~name",
	}
	input := `<html><body>
<div id="nb">Logged in as AccountUser~Name</div>
<a href="https://exhentai.org/?email=alice%40example.com">contact</a>
<script type="text/javascript">
var apiuid = 12345;
var apikey = "deadbeefcafe12345678";
var ipb_member_id = 987654;
var csrf_token = "abc";
</script>
<p>tok: cookie-member-987654 hash=cookie-hash-0123456789abcdef0123456789abcdef acct=account-user~name</p>
<p>escaped: ` + "cookie-member-987654" + ` and alice@example.com</p>
</body></html>`

	out, summary, err := sanitizeHTML([]byte(input), secrets)
	if err != nil {
		t.Fatalf("sanitizeHTML: %v", err)
	}
	got := string(out)
	for _, secret := range secrets {
		if strings.Contains(strings.ToLower(got), strings.ToLower(secret)) {
			t.Errorf("secret survived sanitization: %q", secret)
		}
	}
	for _, bad := range []string{"deadbeefcafe12345678", "12345", "alice@example.com", "alice%40example.com", "AccountUser~Name"} {
		if strings.Contains(strings.ToLower(got), strings.ToLower(bad)) {
			t.Errorf("sensitive value %q survived sanitization", bad)
		}
	}
	for _, want := range []string{
		"var apiuid = " + dummyAPIUID + ";",
		`var apikey = "` + dummyAPIKey + `";`,
		"var ipb_member_id = REDACTED;",
		`var csrf_token = "REDACTED";`,
		"REDACTED_EMAIL",
		"Logged in as REDACTED",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("sanitized HTML missing %q\n%s", want, got)
		}
	}
	if summary.Redactions == 0 {
		t.Error("Redactions = 0, want > 0")
	}
	if err := scanSanitized(out); err != nil {
		t.Errorf("scanSanitized(sanitized) = %v", err)
	}

	out2, summary2, err := sanitizeHTML(out, nil)
	if err != nil {
		t.Fatalf("second sanitize pass: %v", err)
	}
	if string(out2) != got {
		t.Errorf("sanitizeHTML is not idempotent:\nfirst: %s\nsecond: %s", got, out2)
	}
	if summary2.Redactions != 0 {
		t.Errorf("second pass Redactions = %d, want 0", summary2.Redactions)
	}
}

func TestSanitizeHTMLRedactsEscapedSecretVariants(t *testing.T) {
	input := `<html><body><p>a&amp;b secret a&amp;b "a+b"</p></body></html>`
	out, _, err := sanitizeHTML([]byte(input), []string{"a&b"})
	// "a&b" is shorter than 4 bytes and must be refused rather than blindly replaced.
	if err == nil {
		t.Fatal("short secret was accepted")
	}

	out, _, err = sanitizeHTML([]byte(input), []string{"x&yzw"})
	if err != nil {
		t.Fatalf("sanitizeHTML: %v", err)
	}
	if strings.Contains(string(out), "x&amp;yzw") || strings.Contains(string(out), "x%26yzw") || strings.Contains(string(out), "x&yzw") {
		t.Errorf("escaped secret variants survived: %s", out)
	}
}

func TestSanitizeHTMLRefusesUnreliableRedaction(t *testing.T) {
	cases := []struct {
		name    string
		html    string
		secrets []string
		wantErr string
	}{
		{
			name:    "short secret",
			html:    `<html><body>abc</body></html>`,
			secrets: []string{"abc"},
			wantErr: "shorter than 4 bytes",
		},
		{
			name:    "placeholder collision",
			html:    `<html><body>100001</body></html>`,
			secrets: []string{"100001"},
			wantErr: "collides",
		},
		{
			name:    "unclosed credential quote",
			html:    `<html><body><script>var apikey = "abcdef0123456789;` + "\n</script></body></html>",
			secrets: nil,
			wantErr: "unable to reliably redact",
		},
		{
			name:    "credential in unusual form",
			html:    `<html><body><script>apikey = ` + "`" + `abc</script></body></html>`,
			secrets: nil,
			wantErr: "unable to reliably redact",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := sanitizeHTML([]byte(tc.html), tc.secrets)
			if err == nil {
				t.Fatal("expected sanitizeHTML to refuse the page")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestScanSanitizedDetectsLeaks(t *testing.T) {
	if err := scanSanitized([]byte(`<html><body><script>var apiuid = 100001; var apikey = "` + dummyAPIKey + `";</script></body></html>`)); err != nil {
		t.Fatalf("placeholder credentials should pass: %v", err)
	}
	cases := map[string]string{
		"email":       `<html><body>user@example.org</body></html>`,
		"apikey":      `<html><body><script>var apikey = "deadbeef";</script></body></html>`,
		"apiuid":      `<html><body><script>var apiuid = 42;</script></body></html>`,
		"displayname": `<html><body><script>var display_name = "Alice";</script></body></html>`,
		"logged in":   `<html><body>Logged in as Alice</body></html>`,
		"unclosed":    `<html><body><script>var apikey = "unclosed</script></body></html>`,
	}
	for name, html := range cases {
		t.Run(name, func(t *testing.T) {
			if err := scanSanitized([]byte(html)); err == nil {
				t.Fatalf("scanSanitized accepted %q", html)
			}
		})
	}
}

func TestSanitizeStoredURL(t *testing.T) {
	secrets := []string{"cookie-value-123"}
	out, err := sanitizeStoredURL("https://exhentai.org/?f_search=artist%3Afoo&apikey=abc&email=a%40b.com#frag", secrets)
	if err != nil {
		t.Fatalf("sanitizeStoredURL: %v", err)
	}
	if strings.Contains(out, "abc") && strings.Contains(out, "apikey=abc") {
		t.Errorf("sensitive apikey survived: %s", out)
	}
	if !strings.Contains(out, "apikey=REDACTED") {
		t.Errorf("apikey query value not redacted: %s", out)
	}
	if strings.Contains(out, "frag") {
		t.Errorf("fragment not removed: %s", out)
	}
	if strings.Contains(out, "%40b.com") && strings.Contains(out, "a%40b.com") {
		t.Errorf("email survived: %s", out)
	}
	if err := validateStoredURL(out); err != nil {
		t.Errorf("validateStoredURL(redacted) = %v", err)
	}
	if err := validateStoredURL("https://exhentai.org/?apikey=abc"); err == nil {
		t.Error("validateStoredURL accepted unredacted apikey")
	}
	if err := validateStoredURL("https://user:pass@exhentai.org/"); err == nil {
		t.Error("validateStoredURL accepted userinfo")
	}
}

func TestCookieSecretValues(t *testing.T) {
	secrets, err := cookieSecretValues("ipb_member_id=987654; ipb_pass_hash=0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("cookieSecretValues: %v", err)
	}
	if len(secrets) != 2 {
		t.Fatalf("secrets = %v, want 2", secrets)
	}
	if _, err := cookieSecretValues("ipb_member_id=12"); err == nil {
		t.Fatal("short cookie value should be refused")
	}
}
