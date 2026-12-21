# Fixture Collector

Standalone Go CLI that fetches, validates, sanitizes and stores real
E-Hentai / ExHentai HTML pages as parser test fixtures.

It lives in its own Go module (`tools/fixture-collector/go.mod`) and uses only
the Go standard library (`net/http`, `mime`, `regexp`, `crypto/sha256`, ...).
It does not import the parser core, and the parser core does not import it.
No runtime dependency is added to the parser library.

## Build and test

```bash
cd tools/fixture-collector
go build ./...
go vet ./...
go test ./...
```

The binary produced by `go build .` is `fixture-collector`.

## Commands

```text
fixture-collector auth       -site <ehentai|exhentai> [flags]
fixture-collector fetch      -site <ehentai|exhentai> -type <type> -url <url> [flags]
fixture-collector fetch-all  -site <ehentai|exhentai> -gallery <url> -search <query> [flags]
fixture-collector validate   [-dir <fixture-dir>]
fixture-collector list       [-dir <fixture-dir>] [-json]
```

Default fixture directory is `testdata/fixtures` (relative to the working
directory).

### `auth`

Requests `/mytags` and reports whether the configured cookie reaches the real
authenticated My Tags page. A sad panda/empty page, login form, IP ban,
challenge page, HTTP 401/403/429/503 response, redirect to another path, or a
page without My Tags markers is reported as not authenticated. The cookie is
never printed.

```bash
fixture-collector auth -site exhentai
```

### `fetch`

Fetches one page, runs the full HTTP, URL, page-feature and sanitization
checks, and stores the sanitized result.

```bash
fixture-collector fetch \
  -site exhentai -type gallery-detail \
  -url https://exhentai.org/g/12345/abcdef1234/ \
  -out testdata/fixtures
```

Flags: `-out`, `-config`, `-timeout` (default 30s).

### `fetch-all`

Collects all selected page types for one site with limited concurrency and a
minimum request interval. Defaults to all seven types.

```bash
fixture-collector fetch-all \
  -site exhentai \
  -gallery https://exhentai.org/g/12345/abcdef1234/ \
  -search 'language:english' \
  -out testdata/fixtures
```

Flags:

| Flag | Default | Notes |
| --- | --- | --- |
| `-gallery` | required for gallery-derived types | Gallery detail URL; torrents URL derives `gid` and `t` (gallery token) from it |
| `-search` | required for `search` type | Encoded as `f_search` |
| `-image-url` | discovered from gallery page | Optional explicit image page URL |
| `-types` | all seven types | Comma-separated page type list |
| `-out` | `testdata/fixtures` | Public fixture output directory |
| `-config` | XDG config path | Owner-only config file |
| `-timeout` | `30s` | Per-request timeout |
| `-delay` | `2s` | Minimum spacing between requests; must be `>= 1s` |
| `-concurrency` | `1` | Worker count; must be `1` or `2` |

Image fixture URL discovery uses the first same-site `/s/<token>/<gid>-<page>`
link from the sanitized gallery page. If discovery fails, pass `-image-url`.

On a site-wide failure (authentication, IP ban, challenge page, HTTP 429/503,
missing required markers, etc.) remaining tasks are cancelled and reported as
skipped rather than retried.

### `validate`

Validates an existing fixture directory entirely offline; it performs no
network requests and does not read cookies or config.

```bash
fixture-collector validate -dir testdata/fixtures
```

Checks:

- strict `manifest.json` schema and version, duplicate IDs/files/hashes;
- every fixture file is a regular file, matches recorded byte size and
  SHA-256, and no orphan `.html` fixture files exist;
- `source_url`, `final_url` and every `sources[]` entry have canonical site,
  https, valid page-type URL shape and redacted sensitive query parameters;
- source/time records exist (`fetched_at`, `sources`, `http_status == 200`);
- page-type feature markers still pass;
- sanitization leak scan passes (no email addresses, no unresolved
  credential/account assignment values, no logged-in account text).

### `list`

Lists manifest fixtures in a table, or prints the manifest JSON with `-json`.

```bash
fixture-collector list -dir testdata/fixtures
fixture-collector list -dir testdata/fixtures -json
```

### Exit codes

- `0`: success / validation passed / authenticated
- `1`: refused page, not authenticated, runtime error, validation issues
- `2`: usage error (missing/invalid flags, invalid URL/type, unsafe limits)

## Cookie configuration

Cookies are read from environment variables first, then from an owner-only
local JSON config file:

- E-Hentai: `EHENTAI_COOKIE`
- ExHentai: `EXHENTAI_COOKIE`

Default config path:

- `$XDG_CONFIG_HOME/e-hentai-fixture-collector/config.json`, or
- `$HOME/.config/e-hentai-fixture-collector/config.json`

Example `config.json`:

```json
{
  "ehentai_cookie": "ipb_member_id=...; ipb_pass_hash=...",
  "exhentai_cookie": "ipb_member_id=...; ipb_pass_hash=...; igneous=...",
  "account_identifiers": ["optional-username-to-redact"]
}
```

Config file rules:

- permissions must not grant group/other access (`chmod 600` or stricter);
- symlinks and non-regular files are rejected;
- unknown JSON fields and trailing data are rejected;
- file size is capped at 64 KiB; cookies are limited to 8 KiB and one line;
- cookies must contain valid `name=value` pairs.

Cookie values are held in memory only, never logged, never written to
fixtures or manifests. Public E-Hentai pages can be fetched without a cookie;
ExHentai and `my-tags` require one. `auth` always requires one.

## Page types

| Type | URL shape | Required page features |
| --- | --- | --- |
| `gallery-detail` | `/g/<id>/<token>/` | `#gn`/`#gj` plus `#gdd`, `#gdc`, or `#gd1` |
| `gallery-pages` | `/g/<id>/<token>/` (optional `?p=N`) | `#gdt` plus image links/`.gpc`/`Showing` |
| `listing` | `/` or `/tag/...` (no `f_search`) | `.itg` with gallery cell classes |
| `search` | `/?f_search=...` | `.searchtext` or no-hits text |
| `image` | `/s/<token>/<gid>-<page>` | `<img id="img" ... src=...>` |
| `torrents` | `/gallerytorrents.php?gid=<id>&t=<token>` | `#torrentinfo` or `#ett` with torrent data |
| `my-tags` | `/mytags` | `#usertag_form`/`#tagset_form` and credential script fields |

Aliases accepted by `-type`/`-types`: `detail`, `list`, `pages`, `torrent`,
`mytags`.

## Validation and sanitization pipeline

Raw HTML exists only in memory and is never written to disk. For every page:

1. Validate target URL: scheme/host must match the configured site, no
   userinfo/fragment, no sensitive query parameters, exact path/query shape
   for the page type.
2. Enforce request spacing, send `GET` with a descriptive User-Agent and the
   Cookie header if configured. Redirects are limited to 5 and must stay on
   the same scheme/host; any other redirect is rejected.
3. Require HTTP `200` and `Content-Type: text/html` (or
   `application/xhtml+xml`). Read at most 10 MiB.
4. Validate the final URL again against the page-type URL rules.
5. Reject empty/sad panda/login/IP-ban/challenge/gallery-unavailable pages and
   require the page-type feature markers.
6. Sanitize in memory:
   - replace every cookie value (raw, HTML-escaped, URL-escaped variants) and
     configured `account_identifiers` with `REDACTED`;
   - rewrite credential/account assignments (`apiuid`/`apikey` get
     deterministic dummy values that preserve the parser-visible shape;
     `ipb_member_id`, `ipb_pass_hash`, `igneous`, `cf_clearance`, `sk`,
     `session_*`, `user*`, `email`, `csrf`/`csrf_token`, `authenticity_token`,
     etc. become `REDACTED`);
   - replace email addresses with `REDACTED_EMAIL`;
   - replace `Logged in as ...` account text with `REDACTED`;
   - re-scan for every secret variant, unresolved/malformed credential field
     values, emails and logged-in text.
7. Re-validate page-type feature markers on the sanitized bytes.
8. Only then atomically write the sanitized fixture and update
   `manifest.json`.

Pages that cannot be redacted reliably are refused with a reason, for
example: a cookie value shorter than 4 bytes, a secret colliding with a
redaction placeholder, a secret still present after replacement, an unclosed
credential string, or an unusual credential syntax that cannot be parsed
safely. Refused pages never create fixture files or a manifest.

## Access limits

- concurrency is capped at 2 workers (default 1);
- request starts are globally spaced by at least 1s in `fetch-all` (default
  2s), enforced by a shared rate limiter;
- no retry loop, captcha bypass, cookie rotation or access-control workaround;
- site-wide auth/ban/challenge/rate-limit responses stop further requests;
- no raw HTML is persisted before sanitization; temp files are created only
  after sanitization for atomic writes.

## Fixture storage

Each fixture is stored as `<site>-<type>-<sha256-prefix>.html` (sanitized HTML,
mode `0644`) with `manifest.json` at the fixture directory root.

Deduplication is by SHA-256 of the sanitized content. Fetching identical
content again does not create another file; the new collection event is
appended to that fixture's `sources` with its own URL, final URL, fetch time
and HTTP status.

```json
{
  "version": 1,
  "fixtures": [
    {
      "id": "exhentai-my-tags-0123456789ab",
      "file": "exhentai-my-tags-0123456789ab.html",
      "site": "exhentai",
      "page_type": "my-tags",
      "source_url": "https://exhentai.org/mytags",
      "final_url": "https://exhentai.org/mytags",
      "fetched_at": "2026-12-21T00:00:00Z",
      "sha256": "...",
      "bytes": 1234,
      "content_type": "text/html; charset=UTF-8",
      "http_status": 200,
      "redactions": 5,
      "sources": [
        {
          "site": "exhentai",
          "page_type": "my-tags",
          "url": "https://exhentai.org/mytags",
          "final_url": "https://exhentai.org/mytags",
          "fetched_at": "2026-12-21T00:00:00Z",
          "http_status": 200
        }
      ]
    }
  ]
}
```
