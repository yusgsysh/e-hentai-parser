# e-hentai-parser

Go parsing library for E-Hentai and ExHentai HTML pages. It builds the query
values those sites use and extracts gallery details, listings, search results,
page lists, image URLs, torrents, and My Tags data.

This is a pure parsing package: it has no HTTP client, cookie handling, cache
policy, or server integration. Callers fetch page bytes with their own
authenticated client and pass them to the parsing functions, keeping session
and cache policy outside the library.

## Install

```bash
go get github.com/yusgsysh/e-hentai-parser@latest
```

Requires Go 1.27.

## Usage

```go
import "github.com/yusgsysh/e-hentai-parser"

galleryURL := "https://e-hentai.org/g/123456/abcdef1234/"

detail, class := ehentai.ParseGalleryDetail(galleryURL, pageBytes)
switch class {
case ehentai.DetailSadPanda:
	// ExHentai rejected the session (sad panda page).
case ehentai.DetailIPBanned:
	// Temporary IP ban marker.
case ehentai.DetailOK:
	// detail is populated.
	_ = detail.Title
}

// Build a listing or search query.
query := ehentai.BuildSearchQuery("artist", []string{"doujinshi"}, &ehentai.SearchOptions{
	HasTorrent: true,
})
```

Both `e-hentai.org` and `exhentai.org` are supported. URL helpers preserve the
domain found in the input URL.

## Public API

- **Gallery detail**: `ParseGalleryDetail` returns `GalleryDetail` plus a
  `DetailClass` (`DetailOK`, `DetailSadPanda`, `DetailIPBanned`).
- **Gallery pages**: `ParseGalleryDocument`, `ExtractGalleryPages`,
  `GalleryTotalImages`, `PageURLGalleryID`.
- **Listings and search pages**: `ParseListPage`, `ParseGalleryList`,
  `ParseSearchResults`, `ParseSearchTotal`, `ParseSearchTotalText`,
  `ParseListingNav`, `ParseListingNavText`, `ParseListingNavBytes`,
  `ExtractNextURL`, `BuildSearchQuery`.
- **Image pages**: `ParsePageImage`, `BuildNlFallbackURL`.
- **Torrents**: `ParseGalleryTorrents`, `ParseGalleryTorrentInfo`.
- **My Tags**: `ParseMyTags` (returns `ErrMissingCredentials` when the page has
  no `apiuid`/`apikey`).
- **URL and rating helpers**: `ParseGalleryURL`, `ParseStars`,
  `BuildCategoryFilter`.

`ParseListPage` returns a `ListPage` whose `ResultsFound` distinguishes a page
with an empty result table from a page without one. Check both `ResultsFound`
and `len(Results)`.

The package accepts HTML bytes only. Cookie values, upstream URLs returned by
the parsers, and any caching or access policy belong to the caller.

## Development

```bash
gofmt -l .
go test ./...
go vet ./...
```

CI runs formatting, tests, and `go vet` on pushes and pull requests.

## Releases

Versions are published from Git tags:

```bash
git tag v0.2.0
git push origin v0.2.0
```

## Used by

[manga-reader-public](https://github.com/yusgsysh/manga-reader-public)
