# e-hentai-parser

A low-dependency Go SDK and streaming HTML parser for the E-Hentai
(`e-hentai.org`) and ExHentai (`exhentai.org`) sites.

The module has two layers:

- **Parser layer** — stateless functions built on `golang.org/x/net/html`'s
  tokenizer. Bring your own HTML bytes and get typed Go values back.
- **Client layer** — `ehentai.NewClient` wraps the standard `net/http` client
  with cookies, rate limiting, bounded retries, timeouts, same-origin
  redirects, response-size limits, typed errors, authentication checks and
  automatic parser dispatch.

The only module dependency is `golang.org/x/net`. There is no goquery, DOM or
browser dependency. The SDK core never reads environment variables; callers
load secrets into `Config` from their own configuration or environment.

## Install

```bash
go get github.com/yusgsysh/e-hentai-parser@latest
```

Requires Go 1.27.

## SDK quick start

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	ehentai "github.com/yusgsysh/e-hentai-parser"
)

func main() {
	client, err := ehentai.NewClient(ehentai.Config{
		Site:            ehentai.SiteExHentai, // or SiteEHentai
		Cookie:          os.Getenv("EXHENTAI_COOKIE"),
		Timeout:         30 * time.Second,
		MaxRetries:      2,
		RequestInterval: 2 * time.Second,
	})
	if err != nil {
		panic(err)
	}

	ctx := context.Background()
	detail, err := client.GetGallery(ctx, "https://exhentai.org/g/123456/abcdef1234/")
	if err != nil {
		switch {
		case errors.Is(err, ehentai.ErrNotAuthenticated):
			fmt.Println("session rejected")
		case errors.Is(err, ehentai.ErrSessionExpired):
			fmt.Println("ExHentai session expired (sad panda)")
		case errors.Is(err, ehentai.ErrIPBanned):
			fmt.Println("temporary IP ban")
		case errors.Is(err, ehentai.ErrRateLimited):
			fmt.Println("rate limited")
		default:
			fmt.Println("request failed:", err)
		}
		return
	}
	fmt.Printf("%s (%d pages, %.1f)\n", detail.Title, detail.Length, detail.Rating)
}
```

The zero `Config` is usable and talks to E-Hentai with the default timeout
(30s), two retries, a 1s minimum request interval and a 10 MiB response cap.
Set a negative duration/limit to disable optional features (`Timeout: -1`,
`RequestInterval: -1`, `MaxRetries: -1`).

### Cookies and authentication

The client always sends `sl=dm_2`, pinning listing pages to the Extended
layout this SDK parses. Caller-supplied values for `sl` are overridden.

Supported cookie names include `ipb_member_id`, `ipb_pass_hash`, `igneous` and
`sk`. Pass a raw `Cookie` header value in `Config.Cookie`, or inject an
existing `http.CookieJar`, or pass an external `*http.Client`:

```go
// Config cookie header
client, _ := ehentai.NewClient(ehentai.Config{
	Site:   ehentai.SiteExHentai,
	Cookie: "ipb_member_id=...; ipb_pass_hash=...; igneous=...; sk=...",
})

// External CookieJar: the jar is reused, never replaced
client, _ := ehentai.NewClient(ehentai.Config{
	Site:      ehentai.SiteExHentai,
	CookieJar: jar,
})

// External *http.Client: shallow-copied so caller settings are not mutated
client, _ := ehentai.NewClient(ehentai.Config{
	Site:       ehentai.SiteExHentai,
	HTTPClient: myHTTPClient,
})
```

`HTTPClient`, `Transport` and `Proxy` are mutually exclusive configuration
layers. An injected client's timeout, transport, jar and redirect callback are
left untouched; the SDK only wraps redirect checks and reuses/attaches its
selected jar. `Config.Cookie` values are validated (no CR/LF/NUL, bounded
size) and sent only to the configured origin. Every request is sent with the
list layout cookie pinned to `sl=dm_2` (Extended), overriding any caller- or
server-supplied `sl` value, so listing pages stay in the layout the parser is
adapted to.

Authentication status is based on the real `/mytags` response, never on the
presence of a cookie:

```go
status, err := client.CheckAuth(ctx)
if err != nil {
	return err // transport/config error
}
fmt.Println(status.Authenticated, status.State, status.Reason)
```

`AuthState` distinguishes `authenticated`, `not_logged_in`, `session_expired`,
`permission_denied`, `ip_banned`, `rate_limited`, `access_blocked` and
`unknown`. `GetMyTags` returns a `MyTagsSnapshot`; its `APIUID`/`APIKey` fields
are excluded from JSON and redacted by `String`/`GoString`. Use
`snapshot.Public()` when only non-sensitive tag data is needed.

### Switching between E-Hentai and ExHentai

```go
client, err := ehentai.NewClient(ehentai.Config{Site: ehentai.SiteEHentai})
// ...
client, err = ehentai.NewClient(ehentai.Config{Site: ehentai.SiteExHentai})
```

`Site` accepts `e-hentai`, `ehentai`, `e-hentai.org`, `eh` and `exhentai`,
`ex-hentai`, `exhentai.org`, `ex` (case-insensitive; empty defaults to
E-Hentai). `BaseURL` overrides the origin for tests or proxies and must use
HTTP/HTTPS without userinfo, query, fragment or path.

### Search, listings and pagination

```go
minPages := 20
results, err := client.Search(ctx, &ehentai.SearchOptions{
	Keyword:         "artist",
	Categories:      []string{"doujinshi", "manga"},
	Tags:            []string{"female:yuri"},
	MinPages:        &minPages,
	HasTorrent:      true,
	DisableTagFilter: true,
})
if err != nil {
	return err
}
fmt.Println(len(results.Results), results.SearchTotal, results.NextURL)

if results.NextURL != "" {
	next, err := client.GetSearchPage(ctx, results.NextURL)
	if err != nil {
		return err
	}
	_ = next.Results
}

listing, err := client.GetGalleryListing(ctx, &ehentai.ListingOptions{
	Categories: []string{"doujinshi"},
	Nav:        ehentai.ListingNavOptions{Jump: "1w"},
})
if err != nil {
	return err
}
page2, err := client.GetListingPage(ctx, listing.NextURL)
_ = page2
```

Both listing and search pages return `*ListPage` (alias `GalleryListing`) with
`Results`, `ResultsFound`, `Nav`, `NextURL`, `SearchTotal`, `SearchTotalOK`,
`NoHits` and a `Pagination()` view. `Search` / `GetGalleryListing` build only
same-origin URLs and reject sensitive query parameters. For convenience
`BuildSearchQuery` and `BuildCategoryFilter` are also exported for callers
constructing their own requests.

### Other Client methods

All network operations accept `context.Context` and return typed values:

- `GetGallery(ctx, galleryURL)` / `GetGalleryByID(ctx, id, token)` →
  `*GalleryDetail`
- `GetGalleryPages(ctx, galleryURL)` → `*GalleryPages` (page URLs, sprite
  thumbnail geometry, total image count)
- `GetImage(ctx, imageURL)` → `*Image` (full image URL, `nl()` handler and
  escaped fallback URL)
- `GetTorrents(ctx, galleryURL)` → `[]GalleryTorrent` (derives `gid` and `t`
  from the gallery URL)
- `GetTorrentInfo(ctx, galleryURL, gtid)` → `*TorrentInfo` (POSTs the
  `torrent_info=Information` form for one torrent and parses its stats,
  comment and download links)
- `GetMyTags(ctx)` → `*MyTagsSnapshot`
- `Search(ctx, options)` / `GetSearchPage(ctx, pageURL)` → `*ListPage`
- `GetGalleryListing(ctx, options)` / `GetListingPage(ctx, pageURL)` →
  `*ListPage`
- `CheckAuth(ctx)` / `IsAuthenticated(ctx)` → authentication status

### Error handling

Sentinel errors support `errors.Is` and structured errors support `errors.As`:

```go
var statusErr *ehentai.HTTPStatusError
if errors.As(err, &statusErr) {
	log.Printf("status=%d url=%s", statusErr.StatusCode, statusErr.URL)
}
if errors.Is(err, ehentai.ErrParse) {
	// tokenizer or structural parse failure
}
```

Sentinels include `ErrEmptyInput`, `ErrInvalidArgument`, `ErrInvalidURL`,
`ErrInvalidConfig`, `ErrParse`, `ErrUnexpectedPage`, `ErrNotAuthenticated`,
`ErrSessionExpired`, `ErrPermissionDenied`, `ErrIPBanned`, `ErrRateLimited`,
`ErrAccessBlocked`, `ErrGalleryUnavailable`, `ErrHTTPStatus`,
`ErrResponseTooLarge`, `ErrTooManyRedirects`, `ErrCrossOriginRedirect` and
`ErrNoResultsTable`. `HTTPStatusError` maps 401/403/429/503 to the matching
authentication, permission and rate-limit sentinels. URLs in errors and logs
are sanitized: userinfo, fragments and sensitive query values are removed.

Each Parser that previously returned only `(value, ok/class)` also has a
`*WithError` variant: `ParseGalleryDetailWithError`,
`ParseGalleryDocumentWithError`, `ParseListPageWithError`,
`ParsePageImageWithError`, `ParseGalleryTorrentsWithError`,
`ParseGalleryTorrentInfoWithError`. Existing signatures remain available.

### HTTP behaviour

- Standard `net/http`; optional custom `Transport`, HTTP/HTTPS/SOCKS proxy or
  injected `*http.Client`.
- Per-attempt timeout, `context.Context` cancellation, 1s default minimum
  request spacing, bounded retries (default 2, max 10) with exponential
  backoff, `Retry-After` support and a 60s retry-wait safety cap.
- Retries only on network/timeout and 408/429/500/502/503/504 responses.
- Redirects: at most 5 hops, same scheme/host only, no userinfo; cross-origin
  redirects fail with `ErrCrossOriginRedirect`.
- Only HTTP 200 is accepted; response bodies are capped by
  `MaxResponseBytes`; excess bodies fail with `ErrResponseTooLarge`.
- No shared mutable transport is created per request; the default transport
  is reused and a proxy clone is created once per Client.

## Standalone Parser usage

The parser package can still be used without the Client:

```go
package main

import (
	"fmt"

	ehentai "github.com/yusgsysh/e-hentai-parser"
)

func parseGallery(galleryURL string, htmlBytes []byte) {
	detail, class, err := ehentai.ParseGalleryDetailWithError(galleryURL, htmlBytes)
	if err != nil {
		fmt.Println("parse error:", err)
		return
	}
	switch class {
	case ehentai.DetailSadPanda:
		fmt.Println("ExHentai rejected the session")
	case ehentai.DetailIPBanned:
		fmt.Println("temporary IP ban")
	case ehentai.DetailOK:
		fmt.Println(detail.Title)
	}

	// Build a listing/search query without making a request.
	q := ehentai.BuildSearchQuery("artist", []string{"doujinshi"}, &ehentai.SearchOptions{HasTorrent: true})
	fmt.Println(q.Encode())
}
```

Public Parser API:

- Gallery detail: `ParseGalleryDetail`, `ParseGalleryDetailWithError`.
- Gallery pages: `ParseGalleryDocument`, `ParseGalleryDocumentWithError`,
  `ExtractGalleryPages`, `GalleryTotalImages`, `PageURLGalleryID`.
- Listings/search: `ParseListPage`, `ParseListPageWithError`,
  `ParseGalleryList`, `ParseSearchResults`, `ParseSearchTotal`,
  `ParseSearchTotalText`, `ParseListingNav`, `ParseListingNavText`,
  `ParseListingNavBytes`, `ExtractNextURL`, `BuildSearchQuery`,
  `BuildCategoryFilter`.
- Image pages: `ParsePageImage`, `ParsePageImageWithError`,
  `BuildNlFallbackURL`.
- Torrents: `ParseGalleryTorrents`, `ParseGalleryTorrentsWithError`,
  `ParseGalleryTorrentInfo`, `ParseGalleryTorrentInfoWithError`.
- My Tags: `ParseMyTags` (returns `ErrMissingCredentials` when the page lacks
  `apiuid`/`apikey`; the returned snapshot redacts credentials in JSON and
  string formatting).
- URL/rating helpers: `ParseGalleryURL`, `ParseStars`.

`ParseListPage` returns a `ListPage` whose `ResultsFound` distinguishes a page
with an empty result table from a page without one. Malformed or truncated
HTML never panics; tokenizer failures are reported by the `*WithError`
functions and typed error sentinels.

## HTML fixtures and fixture collector

Real sanitized HTML fixtures are generated locally into `testdata/fixtures/`
with a `manifest.json` by the collector. They cover E-Hentai and ExHentai
gallery details, listings, search, gallery pages, image pages, torrents and My
Tags. The directory is gitignored: sanitized HTML fixtures are **not**
committed, and raw HTML/credentials are never committed. When fixtures are
present, offline Parser and Client fixture regression tests run against them;
when the directory is absent, those tests skip cleanly while the synthetic,
fuzz, client-protocol and example tests still run without network access.

The fixtures were collected with the existing standalone collector in
[`tools/fixture-collector/`](tools/fixture-collector), which has its own README
and Go module. It fetches, validates, sanitizes and stores pages without
importing the parser core:

```bash
cd tools/fixture-collector
go build ./...

# Configure cookies via environment variables or an owner-only config file
# (see tools/fixture-collector/README.md), then:
fixture-collector auth -site exhentai
fixture-collector fetch-all -site exhentai \
  -gallery https://exhentai.org/g/12345/abcdef1234/ \
  -search 'language:english' -out ../../testdata/fixtures
fixture-collector validate -dir ../../testdata/fixtures
```

Sanitized fixtures stay local (ignored by Git); raw HTML and credentials are
never committed. Fixes made to the collector for this work are documented in
`OPTIMIZATION_REPORT.md`.

## Development

```bash
gofmt -l .
go test ./...
go vet ./...

cd tools/fixture-collector
gofmt -l .
go test ./...
go vet ./...
```

CI runs formatting, `go vet` and tests for the root module and the nested
fixture-collector module. Run `go test -run '^$' -bench . -benchmem .` for
parser benchmarks and `go test -run '^$' -bench BenchmarkRealFixtures -benchmem .`
for benchmarks over the real fixtures.

## Releases

Versions are published from Git tags:

```bash
git tag v0.3.0
git push origin v0.3.0
```

## Used by

[manga-reader-public](https://github.com/yusgsysh/manga-reader-public)
