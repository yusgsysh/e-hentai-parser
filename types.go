// Package ehentai provides an E-Hentai / ExHentai SDK and the streaming HTML
// parsers it is built on.
//
// The Parser half is stateless: callers fetch bytes themselves and pass them to
// the Parse functions. The Client half wraps the standard net/http client with
// cookie management, same-origin redirect enforcement, bounded retries,
// rate limiting, response size limits and automatic parser dispatch.
//
// Callers that only need HTML extraction can keep using the Parse functions;
// callers that want page fetching can construct a Client with NewClient.
package ehentai

import (
	"fmt"
	"net/url"
)

// SearchResult represents a parsed search or gallery listing result.
type SearchResult struct {
	Domain    string
	GalleryID int
	Token     string
	Cat       string
	Cover     string
	Posted    string
	Rating    float64
	URL       string
	Title     string
	Tags      []string
	Uploader  string
	Pages     int
}

// GalleryDetail represents parsed gallery detail page data.
type GalleryDetail struct {
	Domain       string
	GalleryID    int
	Token        string
	Cover        string
	Title        string
	TitleJpn     string
	Cat          string
	Uploader     string
	Posted       string
	Parent       int
	Visible      string
	Language     string
	Translated   string
	FileSize     string
	Length       int
	Favorited    int
	RatingCount  int
	Rating       float64
	TorrentCount int
	Tags         []TagItem
}

// TagItem is one tag parsed from a gallery detail page's tag table.
type TagItem struct {
	Namespace string
	Name      string
}

// GalleryPageThumb describes where a page thumbnail lives inside the gallery's
// sprite image. The site renders thumbnails with a CSS background-position, so
// the visible cell is (X, Y) with size (Width, Height) in sprite pixels.
type GalleryPageThumb struct {
	SpriteURL string `json:"sprite_url"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

// ListingNavOptions carries the upstream "Jump/Seek" query parameters. Seek is a
// date expression (YYYY, YY-MM or YYYY-MM-DD); Jump is a relative offset
// (e.g. 3d, 1w, 6m, 1y).
type ListingNavOptions struct {
	Seek string
	Jump string
}

// Apply merges the navigation parameters into an existing query.
func (n *ListingNavOptions) Apply(q url.Values) {
	if n == nil {
		return
	}
	if n.Seek != "" {
		q.Set("seek", n.Seek)
	}
	if n.Jump != "" {
		q.Set("jump", n.Jump)
	}
}

// cursorFromURL extracts the gid cursor from a prevurl/nexturl value.
func cursorFromURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if v := u.Query().Get("next"); v != "" {
		return v
	}
	return u.Query().Get("prev")
}

// ListingNav is the navigation metadata parsed from a listing page. It lets
// clients build a Jump/Seek UI: Prev/Next are the neighbouring cursor ids and
// the date/range fields describe the seekable span.
type ListingNav struct {
	Prev      string `json:"prev"`
	Next      string `json:"next"`
	MinDate   string `json:"min_date"`
	MaxDate   string `json:"max_date"`
	RangeMin  int    `json:"range_min"`
	RangeMax  int    `json:"range_max"`
	RangeSpan int    `json:"range_span"`
}

// SearchOptions controls the search parameters encoded by BuildSearchQuery
// and used by Client.Search. Keyword and Categories are optional convenience
// fields for the Client API; BuildSearchQuery also accepts them directly as
// arguments for backwards compatibility.
type SearchOptions struct {
	// Keyword is the free-form f_search value.
	Keyword string
	// Categories restricts results to the named categories. Empty means all.
	Categories []string
	Tags       []string

	MinPages  *int
	MaxPages  *int
	MinRating *int

	HasTorrent      bool
	IncludeExpunged bool

	DisableLanguageFilter bool
	DisableUploaderFilter bool
	DisableTagFilter      bool
}

// UserTag is one tag row on the source My Tags page. Tag is the full
// "namespace:name" form from the preview title attribute.
type UserTag struct {
	TagID  int64
	Tag    string
	Watch  bool
	Hide   bool
	Color  string // "" means the default colour for the tag's state
	Weight int
}

// MyTagsSnapshot is a parsed /mytags page: the account API credentials, the
// active tagset, and every row currently configured on the source.
//
// APIUID and APIKey are authentication material. They are never included in
// JSON output and String/GoString redact them so accidental logging does not
// leak credentials. Code that only needs the public tag configuration should
// copy TagsetID, TagsetColor and Tags.
type MyTagsSnapshot struct {
	APIUID      int64     `json:"-"`
	APIKey      string    `json:"-"`
	TagsetID    int       `json:"tagset_id"`
	TagsetColor string    `json:"tagset_color"`
	Tags        []UserTag `json:"tags"`
}

// String redacts credentials so snapshots can be logged safely.
func (s *MyTagsSnapshot) String() string {
	if s == nil {
		return "<nil>"
	}
	return fmt.Sprintf("MyTagsSnapshot{TagsetID:%d TagsetColor:%q Tags:%d}", s.TagsetID, s.TagsetColor, len(s.Tags))
}

// GoString redacts credentials for %#v formatting.
func (s *MyTagsSnapshot) GoString() string { return s.String() }

// Public returns a copy of the non-sensitive My Tags data.
func (s *MyTagsSnapshot) Public() MyTags {
	if s == nil {
		return MyTags{}
	}
	return MyTags{TagsetID: s.TagsetID, TagsetColor: s.TagsetColor, Tags: append([]UserTag(nil), s.Tags...)}
}

// MyTags is the public, non-sensitive part of a MyTagsSnapshot.
type MyTags struct {
	TagsetID    int       `json:"tagset_id"`
	TagsetColor string    `json:"tagset_color"`
	Tags        []UserTag `json:"tags"`
}

// GalleryTorrent is one torrent entry from the ExHentai gallery torrents page.
type GalleryTorrent struct {
	GTID      string `json:"gtid"`
	Name      string `json:"name"`
	Size      string `json:"size"`
	Posted    string `json:"posted"`
	Seeds     int    `json:"seeds"`
	Peers     int    `json:"peers"`
	Downloads int    `json:"downloads"`
	Uploader  string `json:"uploader"`

	// DownloadURL is the upstream redistributable .torrent link. It is resolved
	// and proxied server-side, never exposed to API clients.
	DownloadURL string `json:"-"`
}

// GalleryTorrentInfo is the expanded "Information" view of one torrent: tracker
// stats, the personal/redistributable download links and the uploader comment.
type GalleryTorrentInfo struct {
	Posted       string `json:"posted"`
	Seeds        int    `json:"seeds"`
	Uploader     string `json:"uploader"`
	Dlers        int    `json:"dlers"`
	Size         string `json:"size"`
	Completes    int    `json:"completes"`
	Comments     string `json:"comments"`
	Personalized bool   `json:"personalized"`
}

// TorrentInfo is the expanded "Information" view plus the raw personal and
// redistributable download links parsed from the response page.
type TorrentInfo struct {
	Info               GalleryTorrentInfo
	PersonalizedURL    string
	RedistributableURL string
}

// DetailClass classifies a gallery detail document while it is parsed.
type DetailClass int

const (
	// DetailOK is a regular gallery detail page.
	DetailOK DetailClass = iota
	// DetailSadPanda is the empty ExHentai rejection page.
	DetailSadPanda
	// DetailIPBanned carries the temporary IP-ban marker.
	DetailIPBanned
	// DetailParseError means the tokenizer failed before the page was fully read.
	DetailParseError
)

// ListPage is the result of one streaming pass over a listing or search page.
type ListPage struct {
	Results       []SearchResult
	ResultsFound  bool
	Nav           ListingNav
	NextURL       string
	SearchTotal   int
	SearchTotalOK bool
	NoHits        string
}

// GalleryPages is the structured result of a gallery page-list document.
type GalleryPages struct {
	GalleryURL string             `json:"gallery_url,omitempty"`
	Total      int                `json:"total"`
	PageURLs   []string           `json:"page_urls"`
	Thumbnails []GalleryPageThumb `json:"thumbnails"`
}

// Image is the structured result of an image page document.
type Image struct {
	PageURL       string `json:"page_url"`
	ImageURL      string `json:"image_url"`
	Onclick       string `json:"onclick,omitempty"`
	NlFallbackURL string `json:"nl_fallback_url,omitempty"`
}

// ListingOptions controls the URL built by Client.GetGalleryListing.
type ListingOptions struct {
	// Categories optionally restricts the listing to named categories.
	Categories []string
	// Nav carries the Jump/Seek query parameters.
	Nav ListingNavOptions
}

// Pagination is a small view of the cursor/next links parsed from a listing or
// search page. It complements ListPage.NextURL and ListingNav.
type Pagination struct {
	NextURL string `json:"next_url,omitempty"`
	Prev    string `json:"prev,omitempty"`
	Next    string `json:"next,omitempty"`
}

// Pagination returns the pagination view of a parsed list page.
func (p ListPage) Pagination() Pagination {
	return Pagination{NextURL: p.NextURL, Prev: p.Nav.Prev, Next: p.Nav.Next}
}

// GalleryListing is an alias for ListPage kept for callers that prefer the
// model name. Both listing and search pages use the same result type.
type GalleryListing = ListPage

// Torrent is an alias for GalleryTorrent.
type Torrent = GalleryTorrent
