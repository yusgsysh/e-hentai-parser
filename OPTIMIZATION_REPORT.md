# Optimization Report — Fixture Collector

## Scope

Added a standalone fixture collector at `tools/fixture-collector/` for
E-Hentai and ExHentai HTML test data. It is a separate Go module
(`github.com/yusgsysh/e-hentai-parser/tools/fixture-collector`) using only the
Go standard library (`net/http` and friends). It does not import the parser
core and the parser core does not depend on it; `go test ./...` at the module
root continues to exclude the nested tool module, and CI now runs the tool's
`go vet` and `go test` separately.

Commands added:

- `auth`: checks authenticated `/mytags` access and never prints cookie values.
- `fetch`: fetches, validates, sanitizes and stores one fixture.
- `fetch-all`: collects selected/supported page types with rate limiting,
  bounded concurrency, image-URL discovery and fatal-error cancellation.
- `validate`: offline validation of manifest, hashes, page markers,
  deduplication invariants and sanitization rules.
- `list`: table or `-json` listing of manifest fixtures.

Supported page types: `gallery-detail`, `listing`, `search`,
`gallery-pages`, `image`, `torrents`, `my-tags` (plus short aliases).

## Usage

Build and test:

```bash
cd tools/fixture-collector
go build ./...
go vet ./...
go test ./...
```

Cookie sources (environment takes precedence):

```bash
export EHENTAI_COOKIE='ipb_member_id=...; ipb_pass_hash=...'
export EXHENTAI_COOKIE='ipb_member_id=...; ipb_pass_hash=...; igneous=...'
```

Or an owner-only config file at
`$XDG_CONFIG_HOME/e-hentai-fixture-collector/config.json` (default
`$HOME/.config/...`) with `ehentai_cookie`, `exhentai_cookie` and optional
`account_identifiers`. The file must be `chmod 600` (no group/other bits) and
must not be a symlink.

Commands:

```bash
fixture-collector auth -site exhentai

fixture-collector fetch \
  -site exhentai -type gallery-detail \
  -url https://exhentai.org/g/12345/abcdef1234/ \
  -out testdata/fixtures

fixture-collector fetch-all \
  -site exhentai \
  -gallery https://exhentai.org/g/12345/abcdef1234/ \
  -search 'language:english' \
  -out testdata/fixtures \
  -delay 2s -concurrency 1

fixture-collector validate -dir testdata/fixtures
fixture-collector list -dir testdata/fixtures
fixture-collector list -dir testdata/fixtures -json
```

Defaults: config dir `testdata/fixtures`, timeout `30s`, `fetch-all` delay
`2s` (minimum `1s`), concurrency `1` (allowed `1` or `2`). Exit codes: `0`
success, `1` refused/not authenticated/runtime/validation issues, `2` usage
or flag errors.

## Collection results

Live E-Hentai/ExHentai collection was not run in this environment because no
`EHENTAI_COOKIE`/`EXHENTAI_COOKIE` credential or local collector config is
present. No credentials were printed or bypassed. The full collection path was
instead exercised against local `httptest` servers:

- All seven page types fetched, validated, sanitized and stored successfully.
- `fetch-all` default run collected 7 fixtures (`saved=7 duplicate=0 failed=0
  skipped=0`), derived the torrents URL from the gallery URL, derived the
  search URL from `-search`, and discovered the image page URL from the
  sanitized gallery-pages document.
- Re-fetching identical content produced `duplicate` and no second `.html`
  file; the manifest retained one fixture and recorded a second source event
  with its own collection timestamp.
- Refused pages (login page, wrong markers, bad status/content type, redirect
  off site, unclosed credential syntax, oversized body) created no fixture
  output directory/file.
- Missing cookie for ExHentai/`my-tags` failed before any network request;
  public E-Hentai fetch worked without a cookie.

Collection artifacts are written only to the `-out` directory as sanitized
HTML plus `manifest.json`. Manifest records include sanitized source/final
URLs, site, page type, HTTP status, content type, byte count, SHA-256,
fetched timestamp, redaction count and a `sources[]` history. Fixture files
are written atomically after validation; raw HTML is kept in memory and
cleared after sanitization.

## Security validation results

Automated suite result: `101 passed`, `go vet ./...` clean, `gofmt -l .`
clean, `go test -race ./...` passed.

Validated properties:

1. **Transport and target checks**
   - Only HTTPS for real sites (HTTP allowed only for loopback tests).
   - Scheme/host must match the configured site; userinfo, fragments,
     sensitive query parameters and wrong path/query shapes are rejected.
   - CheckRedirect caps at 5 hops and rejects cross-origin redirects; final
     URL is re-validated against the page-type URL rules.
   - HTTP status must be `200`; `Content-Type` must be `text/html` or
     `application/xhtml+xml`; response body capped at 10 MiB.
2. **Page identity checks**
   - Sad panda/empty pages, login/password forms, "not logged in" text, IP
     ban markers, challenge pages and gallery-unavailable pages are refused.
   - Each page type requires its parser-relevant markers; markers are checked
     before sanitization and again after sanitization.
3. **Sanitization and leak prevention**
   - Cookie values are parsed into secrets; values shorter than 4 bytes or
     colliding with placeholders are refused. Raw, HTML-escaped,
     URL-query-escaped and URL-path-escaped variants are replaced.
   - `apiuid` and `apikey` are rewritten to deterministic parser-shape dummy
     values; session/account credential fields (`ipb_member_id`,
     `ipb_pass_hash`, `igneous`, `cf_clearance`, `sk`, `session_*`, `user*`,
     `email`, `csrf*`, `authenticity_token`, etc.) become `REDACTED`.
   - Email addresses become `REDACTED_EMAIL`; `Logged in as ...` account text
     becomes `REDACTED`; optional configured account identifiers are
     redacted.
   - Post-sanitization leak scan rejects any surviving secret variant,
     unresolved/malformed or unexpected credential assignment, email or
     unredacted logged-in text. Unreliable pages (e.g. unclosed quoted
     credential) are refused with a reason, not saved.
   - Manifest URLs are sanitized (secrets, emails, sensitive query parameter
     values and userinfo removed); source URL records never contain raw
     cookies or API credentials.
4. **Offline validation**
   - Strict manifest JSON schema/version, duplicate IDs/files/hashes,
     regular-file checks, byte-size/SHA-256 verification, canonical HTTPS
     site/page-type URLs, source/time metadata, page markers, leak scan and
     orphan `.html` detection.
   - Corruption tests confirmed detection of tampered hashes, wrong/leaking
     page content, missing fixtures, orphan files, unknown manifest fields,
     email leaks, unredacted sensitive query parameters, missing timestamps
     and duplicate content hashes.
5. **Access-limit compliance**
   - Shared rate limiter enforces minimum spacing (`fetch-all` CLI requires
     `>= 1s`, default `2s`); concurrency limited to 1–2.
   - No retries on 429/503; site-wide auth/ban/challenge/rate-limit failures
     cancel pending tasks instead of continuing requests.
   - Test verified request spacing and that a banned response stopped
     remaining tasks (one request observed after fatal error).
