package ehentai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// GetGallery fetches a gallery detail page and parses it.
//
// galleryURL must be a full same-origin URL of the form
// <base>/g/<id>/<token>/ (a relative URL is resolved against the client
// origin). Authentication and access failures are returned as typed errors
// matching ErrNotAuthenticated, ErrSessionExpired, ErrIPBanned, etc.
func (c *Client) GetGallery(ctx context.Context, galleryURL string) (*GalleryDetail, error) {
	target, err := c.resolveGalleryRef(galleryURL)
	if err != nil {
		return nil, err
	}
	res, err := c.do(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	defer clear(res.body)

	detail, class, meta, perr := parseGalleryDetailDocument(target.String(), res.body)
	if perr != nil {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, perr
	}
	switch class {
	case DetailIPBanned:
		return nil, errorForIssue(issueIPBanned, c.site)
	case DetailSadPanda:
		return nil, errorForIssue(issueSadPanda, c.site)
	case DetailParseError:
		return nil, parseErr("gallery detail", errors.New("tokenizer failed"))
	}
	if !meta.sawMarker {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, c.missingPageError(res.body, "gallery detail")
	}
	return &detail, nil
}

// GetGalleryByID fetches a gallery detail page for galleryID and token on the
// client's configured site. Both values are validated before building the URL.
func (c *Client) GetGalleryByID(ctx context.Context, galleryID int, token string) (*GalleryDetail, error) {
	target, err := c.buildGalleryURL(galleryID, token)
	if err != nil {
		return nil, err
	}
	return c.GetGallery(ctx, target.String())
}

// GetGalleryPages fetches a gallery page-list document and returns the page
// links, their sprite thumbnail geometry and the total image count.
func (c *Client) GetGalleryPages(ctx context.Context, galleryURL string) (*GalleryPages, error) {
	target, err := c.resolveGalleryRef(galleryURL)
	if err != nil {
		return nil, err
	}
	res, err := c.do(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	defer clear(res.body)

	total, urls, thumbs, sawGdt, perr := parseGalleryDocument(res.body)
	if perr != nil {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, perr
	}
	if !sawGdt && total == 0 && len(urls) == 0 {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, c.missingPageError(res.body, "gallery pages")
	}
	return &GalleryPages{
		GalleryURL: target.String(),
		Total:      total,
		PageURLs:   urls,
		Thumbnails: thumbs,
	}, nil
}

// GetImage fetches an image page and returns its full-size image URL, onion
// click handler and nl() fallback URL.
func (c *Client) GetImage(ctx context.Context, imageURL string) (*Image, error) {
	target, err := c.resolveImageRef(imageURL)
	if err != nil {
		return nil, err
	}
	res, err := c.do(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	defer clear(res.body)

	imgURL, onclick, ok, perr := parsePageImageDocument(res.body)
	if perr != nil {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, perr
	}
	if !ok {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, c.missingPageError(res.body, "image")
	}
	return &Image{
		PageURL:       target.String(),
		ImageURL:      imgURL,
		Onclick:       onclick,
		NlFallbackURL: BuildNlFallbackURL(target.String(), onclick),
	}, nil
}

// GetTorrents fetches the gallery torrents page derived from galleryURL and
// returns its torrent entries.
func (c *Client) GetTorrents(ctx context.Context, galleryURL string) ([]GalleryTorrent, error) {
	target, err := c.resolveGalleryRef(galleryURL)
	if err != nil {
		return nil, err
	}
	gid, token, err := parseGalleryPath(target)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("gid", strconv.Itoa(gid))
	q.Set("t", token)
	torrentsURL := c.resolvePath("/gallerytorrents.php", q)
	res, err := c.do(ctx, http.MethodGet, torrentsURL)
	if err != nil {
		return nil, err
	}
	defer clear(res.body)

	torrents, sawMarker, perr := parseGalleryTorrentsDocument(res.body)
	if perr != nil {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, perr
	}
	if !sawMarker {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, c.missingPageError(res.body, "torrents")
	}
	if torrents == nil {
		torrents = make([]GalleryTorrent, 0)
	}
	return torrents, nil
}

// GetTorrentInfo fetches the expanded "Information" view for one torrent of a
// gallery. gtid is the torrent id parsed from GetTorrents or supplied by the
// caller. The request is a same-origin form POST to gallerytorrents.php.
func (c *Client) GetTorrentInfo(ctx context.Context, galleryURL, gtid string) (*TorrentInfo, error) {
	target, err := c.resolveGalleryRef(galleryURL)
	if err != nil {
		return nil, err
	}
	gid, token, err := parseGalleryPath(target)
	if err != nil {
		return nil, err
	}
	gtid, err = normalizeTorrentID(gtid)
	if err != nil {
		return nil, err
	}

	q := url.Values{}
	q.Set("gid", strconv.Itoa(gid))
	q.Set("t", token)
	torrentsURL := c.resolvePath("/gallerytorrents.php", q)
	form := url.Values{}
	form.Set("gtid", gtid)
	form.Set("torrent_info", "Information")

	res, err := c.doRequest(ctx, http.MethodPost, torrentsURL, []byte(form.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return nil, err
	}
	defer clear(res.body)

	info, sawMarker, perr := parseGalleryTorrentInfoDocument(res.body)
	if perr != nil {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, perr
	}
	if !sawMarker {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, c.missingPageError(res.body, "torrent info")
	}
	return &info, nil
}

func normalizeTorrentID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", fmt.Errorf("%w: torrent id is required", ErrInvalidArgument)
	}
	if len(id) > 64 {
		return "", fmt.Errorf("%w: torrent id exceeds 64 characters", ErrInvalidArgument)
	}
	for _, r := range id {
		if !isASCIIAlnum(r) && r != '_' && r != '-' {
			return "", fmt.Errorf("%w: torrent id contains invalid characters", ErrInvalidArgument)
		}
	}
	return id, nil
}

// GetMyTags fetches and parses the authenticated /mytags page.
//
// The returned snapshot still exposes APIUID/APIKey for callers that need the
// upstream API credentials, but those fields are excluded from JSON and
// redacted by String/GoString.
func (c *Client) GetMyTags(ctx context.Context) (*MyTagsSnapshot, error) {
	target := c.resolvePath("/mytags", nil)
	res, err := c.do(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	defer clear(res.body)

	if res.finalURL != nil && res.finalURL.Path != "/mytags" && res.finalURL.Path != "/mytags/" {
		return nil, &AuthError{State: AuthNotLoggedIn, Reason: "redirected away from /mytags", Err: ErrNotAuthenticated}
	}
	snap, perr := ParseMyTags(res.body)
	if perr == nil {
		return snap, nil
	}
	if contentErr := c.checkPageContent(res.body); contentErr != nil {
		return nil, contentErr
	}
	if errors.Is(perr, ErrMissingCredentials) {
		if !hasMyTagsMarkers(res.body) {
			if c.site == SiteExHentai {
				return nil, &AuthError{State: AuthSessionExpired, Reason: "response is not a My Tags page", Err: ErrSessionExpired}
			}
			return nil, &AuthError{State: AuthNotLoggedIn, Reason: "response is not a My Tags page", Err: ErrNotAuthenticated}
		}
		return nil, parseErr("my tags", ErrMissingCredentials)
	}
	if errors.Is(perr, ErrEmptyInput) {
		return nil, errorForIssue(issueEmpty, c.site)
	}
	return nil, perr
}

// Search fetches a search page built from options. Pagination links are
// available in the returned ListPage.NextURL; pass that URL to GetSearchPage
// to fetch the next page.
func (c *Client) Search(ctx context.Context, options *SearchOptions) (*ListPage, error) {
	keyword := ""
	var cats []string
	if options != nil {
		keyword = options.Keyword
		cats = options.Categories
	}
	q := BuildSearchQuery(keyword, cats, options)
	target := c.resolvePath("/", q)
	return c.fetchListPage(ctx, target, true)
}

// GetSearchPage fetches a same-origin search/listing pagination URL returned
// by Search (for example ListPage.NextURL) and parses it as a search page.
func (c *Client) GetSearchPage(ctx context.Context, pageURL string) (*ListPage, error) {
	target, err := c.resolveRef(pageURL)
	if err != nil {
		return nil, err
	}
	return c.fetchListPage(ctx, target, true)
}

// GetGalleryListing fetches the front-page or filtered gallery listing.
// Pagination links are available in the returned ListPage.NextURL; pass that
// URL to GetListingPage to fetch the next page.
func (c *Client) GetGalleryListing(ctx context.Context, options *ListingOptions) (*ListPage, error) {
	q := url.Values{}
	if options != nil {
		if len(options.Categories) > 0 {
			if cat := BuildCategoryFilter(options.Categories); cat != "" {
				q.Set("f_cats", cat)
			}
		}
		options.Nav.Apply(q)
	}
	target := c.resolvePath("/", q)
	return c.fetchListPage(ctx, target, false)
}

// GetListingPage fetches a same-origin listing pagination URL returned by
// GetGalleryListing (for example ListPage.NextURL) and parses it as a listing.
func (c *Client) GetListingPage(ctx context.Context, pageURL string) (*ListPage, error) {
	target, err := c.resolveRef(pageURL)
	if err != nil {
		return nil, err
	}
	return c.fetchListPage(ctx, target, false)
}

func (c *Client) fetchListPage(ctx context.Context, target *url.URL, search bool) (*ListPage, error) {
	res, err := c.do(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	defer clear(res.body)

	p := scanListPage(res.body, search)
	if p.err != nil {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, parseErr("list page", p.err)
	}
	results, found := p.selected()
	page := &ListPage{
		Nav:           p.nav,
		NextURL:       p.nextURL,
		SearchTotal:   p.searchTotal,
		SearchTotalOK: p.searchTotalOK,
		NoHits:        p.noHits,
		Results:       results,
		ResultsFound:  found,
	}
	if search {
		if !found && !p.searchTextFound && !p.searchTotalOK && p.noHits == "" {
			if contentErr := c.checkPageContent(res.body); contentErr != nil {
				return nil, contentErr
			}
			return nil, c.missingPageError(res.body, "search results")
		}
		return page, nil
	}
	if !found {
		if contentErr := c.checkPageContent(res.body); contentErr != nil {
			return nil, contentErr
		}
		return nil, c.missingPageError(res.body, "gallery listing")
	}
	return page, nil
}

func (c *Client) resolvePath(path string, q url.Values) *url.URL {
	u := cloneURL(c.baseURL)
	u.Path = path
	u.RawPath = ""
	u.RawQuery = ""
	if len(q) > 0 {
		u.RawQuery = q.Encode()
	}
	return u
}

func (c *Client) resolveRef(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%w: empty URL", ErrInvalidArgument)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidURL)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: URL must not contain userinfo", ErrInvalidURL)
	}
	if parsed.Fragment != "" {
		return nil, fmt.Errorf("%w: URL must not contain a fragment", ErrInvalidURL)
	}
	u := c.baseURL.ResolveReference(parsed)
	if u.User != nil {
		return nil, fmt.Errorf("%w: URL must not contain userinfo", ErrInvalidURL)
	}
	if !strings.EqualFold(u.Scheme, c.baseURL.Scheme) || !strings.EqualFold(u.Host, c.baseURL.Host) {
		return nil, fmt.Errorf("%w: URL must target %s://%s", ErrInvalidURL, c.baseURL.Scheme, c.baseURL.Host)
	}
	for key := range u.Query() {
		if sensitiveQueryKey(key) {
			return nil, fmt.Errorf("%w: URL contains sensitive query parameter %q", ErrInvalidURL, key)
		}
	}
	return u, nil
}

func (c *Client) resolveGalleryRef(raw string) (*url.URL, error) {
	u, err := c.resolveRef(raw)
	if err != nil {
		return nil, err
	}
	if err := validateGalleryQuery(u); err != nil {
		return nil, err
	}
	if _, _, err := parseGalleryPath(u); err != nil {
		return nil, err
	}
	return u, nil
}

func (c *Client) resolveImageRef(raw string) (*url.URL, error) {
	u, err := c.resolveRef(raw)
	if err != nil {
		return nil, err
	}
	path := strings.TrimSuffix(u.Path, "/")
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(parts) != 3 || parts[0] != "s" || parts[1] == "" || parts[2] == "" {
		return nil, fmt.Errorf("%w: image URL must look like /s/<token>/<gallery-id>-<page>", ErrInvalidURL)
	}
	for _, r := range parts[1] {
		if !isASCIIAlnum(r) {
			return nil, fmt.Errorf("%w: invalid image token", ErrInvalidURL)
		}
	}
	gid, page, ok := strings.Cut(parts[2], "-")
	if !ok || !isDigits(gid) || !isDigits(page) {
		return nil, fmt.Errorf("%w: image URL must look like /s/<token>/<gallery-id>-<page>", ErrInvalidURL)
	}
	if n, err := strconv.ParseInt(gid, 10, 64); err != nil || n <= 0 {
		return nil, fmt.Errorf("%w: invalid gallery id in image URL", ErrInvalidURL)
	}
	return u, nil
}

func (c *Client) buildGalleryURL(galleryID int, token string) (*url.URL, error) {
	if galleryID <= 0 {
		return nil, fmt.Errorf("%w: gallery id must be positive", ErrInvalidArgument)
	}
	if token == "" {
		return nil, fmt.Errorf("%w: gallery token is required", ErrInvalidArgument)
	}
	for _, r := range token {
		if !isASCIIAlnum(r) {
			return nil, fmt.Errorf("%w: gallery token contains invalid characters", ErrInvalidArgument)
		}
	}
	u := c.resolvePath(fmt.Sprintf("/g/%d/%s/", galleryID, token), nil)
	return u, nil
}

func validateGalleryQuery(u *url.URL) error {
	q := u.Query()
	if len(q) == 0 {
		return nil
	}
	if len(q) != 1 {
		return fmt.Errorf("%w: gallery URL accepts only an optional numeric p query parameter", ErrInvalidURL)
	}
	vals, ok := q["p"]
	if !ok || len(vals) != 1 || !isDigits(vals[0]) {
		return fmt.Errorf("%w: gallery URL accepts only an optional numeric p query parameter", ErrInvalidURL)
	}
	return nil
}

func parseGalleryPath(u *url.URL) (galleryID int, token string, err error) {
	path := u.Path
	if !strings.HasPrefix(path, "/g/") {
		return 0, "", fmt.Errorf("%w: gallery URL must look like /g/<id>/<token>/", ErrInvalidURL)
	}
	rest := strings.TrimSuffix(path[len("/g/"):], "/")
	slash := strings.IndexByte(rest, '/')
	if rest == "" || slash <= 0 || slash >= len(rest)-1 || strings.IndexByte(rest[slash+1:], '/') >= 0 {
		return 0, "", fmt.Errorf("%w: gallery URL must look like /g/<id>/<token>/", ErrInvalidURL)
	}
	idPart, token := rest[:slash], rest[slash+1:]
	if !isDigits(idPart) || token == "" {
		return 0, "", fmt.Errorf("%w: gallery URL must look like /g/<id>/<token>/", ErrInvalidURL)
	}
	for _, r := range token {
		if !isASCIIAlnum(r) {
			return 0, "", fmt.Errorf("%w: gallery URL must look like /g/<id>/<token>/", ErrInvalidURL)
		}
	}
	id, convErr := strconv.Atoi(idPart)
	if convErr != nil || id <= 0 {
		return 0, "", fmt.Errorf("%w: invalid gallery id", ErrInvalidURL)
	}
	return id, token, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isASCIIAlnum(b rune) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}
