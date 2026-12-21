package main

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	siteEHentai  = "ehentai"
	siteExHentai = "exhentai"
)

// SiteInfo describes one supported upstream site. BaseURL is configurable so
// tests can point the collector at a loopback httptest server; the CLI always
// uses the canonical https origins below.
type SiteInfo struct {
	Name    string
	Host    string
	BaseURL *url.URL
}

func defaultSite(name string) (SiteInfo, error) {
	var raw string
	switch name {
	case siteEHentai:
		raw = "https://e-hentai.org"
	case siteExHentai:
		raw = "https://exhentai.org"
	default:
		return SiteInfo{}, fmt.Errorf("unknown site %q (want %q or %q)", name, siteEHentai, siteExHentai)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return SiteInfo{}, err
	}
	return SiteInfo{Name: name, Host: u.Host, BaseURL: u}, nil
}

func siteCookieEnv(name string) string {
	if name == siteExHentai {
		return "EXHENTAI_COOKIE"
	}
	return "EHENTAI_COOKIE"
}

// PageType is one parser fixture category supported by the collector.
type PageType string

const (
	pageGalleryDetail PageType = "gallery-detail"
	pageListing       PageType = "listing"
	pageSearch        PageType = "search"
	pageGalleryPages  PageType = "gallery-pages"
	pageImage         PageType = "image"
	pageTorrents      PageType = "torrents"
	pageMyTags        PageType = "my-tags"
)

var allPageTypes = []PageType{
	pageGalleryDetail,
	pageListing,
	pageSearch,
	pageGalleryPages,
	pageImage,
	pageTorrents,
	pageMyTags,
}

var pageTypeAliases = map[string]PageType{
	"gallery-detail": pageGalleryDetail,
	"detail":         pageGalleryDetail,
	"listing":        pageListing,
	"list":           pageListing,
	"search":         pageSearch,
	"gallery-pages":  pageGalleryPages,
	"pages":          pageGalleryPages,
	"image":          pageImage,
	"torrents":       pageTorrents,
	"torrent":        pageTorrents,
	"my-tags":        pageMyTags,
	"mytags":         pageMyTags,
}

func parsePageType(raw string) (PageType, error) {
	key := strings.ToLower(strings.TrimSpace(raw))
	if pt, ok := pageTypeAliases[key]; ok {
		return pt, nil
	}
	return "", fmt.Errorf("unknown page type %q (want one of: gallery-detail, listing, search, gallery-pages, image, torrents, my-tags)", raw)
}

func parsePageTypesCSV(raw string) ([]PageType, error) {
	if strings.TrimSpace(raw) == "" {
		return append([]PageType(nil), allPageTypes...), nil
	}
	seen := map[PageType]bool{}
	var out []PageType
	for _, field := range strings.Split(raw, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		pt, err := parsePageType(field)
		if err != nil {
			return nil, err
		}
		if !seen[pt] {
			seen[pt] = true
			out = append(out, pt)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no page types selected")
	}
	return out, nil
}

var (
	galleryPathRe = regexp.MustCompile(`^/g/([0-9]+)/([A-Za-z0-9]+)/?$`)
	tokenRe       = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	imagePathRe   = regexp.MustCompile(`^/s/[A-Za-z0-9]+/[0-9]+-[0-9]+/?$`)
	digitsRe      = regexp.MustCompile(`^[0-9]+$`)
)

// ValidatePageURL checks that raw targets the expected site and has the URL
// shape for the requested page type. It rejects credentials in the URL and
// unexpected paths so a request cannot be redirected or pointed elsewhere.
func ValidatePageURL(site SiteInfo, typ PageType, raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if u.User != nil {
		return nil, fmt.Errorf("URL must not contain userinfo")
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("URL must not contain a fragment")
	}
	if site.BaseURL == nil {
		return nil, fmt.Errorf("site %q has no base URL", site.Name)
	}
	if !strings.EqualFold(u.Scheme, site.BaseURL.Scheme) {
		return nil, fmt.Errorf("URL scheme %q does not match %s", u.Scheme, site.BaseURL.Scheme)
	}
	if !strings.EqualFold(u.Host, site.BaseURL.Host) {
		return nil, fmt.Errorf("URL host %q is not %s", u.Host, site.BaseURL.Host)
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	q := u.Query()
	for key := range q {
		if isSensitiveFieldName(key) {
			return nil, fmt.Errorf("URL contains sensitive query parameter %q; remove it before fetching", key)
		}
	}

	switch typ {
	case pageGalleryDetail, pageGalleryPages:
		if !galleryPathRe.MatchString(path) {
			return nil, fmt.Errorf("%s URL must look like /g/<id>/<token>/", typ)
		}
		for key, vals := range q {
			if key != "p" || len(vals) != 1 || !digitsRe.MatchString(vals[0]) {
				return nil, fmt.Errorf("%s URL only accepts an optional numeric p query parameter", typ)
			}
		}
	case pageListing:
		if path != "/" && !strings.HasPrefix(path, "/tag/") {
			return nil, fmt.Errorf("listing URL must be / or /tag/...")
		}
		if q.Has("f_search") {
			return nil, fmt.Errorf("listing URL must not contain f_search; use the search page type")
		}
	case pageSearch:
		if path != "/" {
			return nil, fmt.Errorf("search URL must be /?f_search=...")
		}
		if !q.Has("f_search") {
			return nil, fmt.Errorf("search URL must include an f_search query parameter")
		}
	case pageImage:
		if !imagePathRe.MatchString(path) {
			return nil, fmt.Errorf("image URL must look like /s/<token>/<gallery-id>-<page>")
		}
	case pageTorrents:
		if path != "/gallerytorrents.php" {
			return nil, fmt.Errorf("torrents URL must be /gallerytorrents.php?gid=<id>")
		}
		for key, vals := range q {
			switch key {
			case "gid":
				if len(vals) != 1 {
					return nil, fmt.Errorf("torrents URL must include exactly one gid")
				}
			case "t":
				if len(vals) != 1 || vals[0] == "" || !tokenRe.MatchString(vals[0]) {
					return nil, fmt.Errorf("torrents URL token t must be alphanumeric")
				}
			default:
				return nil, fmt.Errorf("torrents URL only accepts gid and optional t parameters")
			}
		}
		gid := q.Get("gid")
		if n, err := strconv.ParseInt(gid, 10, 64); err != nil || n <= 0 {
			return nil, fmt.Errorf("torrents URL must include a positive numeric gid")
		}
	case pageMyTags:
		if path != "/mytags" && path != "/mytags/" {
			return nil, fmt.Errorf("my-tags URL must be /mytags")
		}
		if len(q) != 0 {
			return nil, fmt.Errorf("my-tags URL must not contain query parameters")
		}
	default:
		return nil, fmt.Errorf("unsupported page type %q", typ)
	}
	return u, nil
}

func galleryIDFromURL(u *url.URL) (int64, bool) {
	_, id, ok := galleryPathParts(u)
	return id, ok
}

// galleryTokenFromURL returns the gallery token from /g/<id>/<token>/.
func galleryTokenFromURL(u *url.URL) (string, bool) {
	token, _, ok := galleryPathParts(u)
	return token, ok
}

func galleryPathParts(u *url.URL) (token string, id int64, ok bool) {
	m := galleryPathRe.FindStringSubmatch(u.Path)
	if len(m) != 3 {
		return "", 0, false
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || id <= 0 {
		return "", 0, false
	}
	return m[2], id, true
}

func attrPresent(data []byte, attr, value string) bool {
	pattern := `(?i)\b` + attr + `\s*=\s*["']` + regexp.QuoteMeta(value) + `["']`
	return regexp.MustCompile(pattern).Match(data)
}

func classPresent(data []byte, class string) bool {
	pattern := `(?i)\bclass\s*=\s*["'][^"']*\b` + regexp.QuoteMeta(class) + `\b`
	return regexp.MustCompile(pattern).Match(data)
}

var (
	passwordInputRe = regexp.MustCompile(`(?i)<input\b[^>]*\btype\s*=\s*["']?password\b`)
	imgTagRe        = regexp.MustCompile(`(?i)<img\b[^>]*>`)
	attrIDImgRe     = regexp.MustCompile(`(?i)\bid\s*=\s*["']?img\b`)
	attrSrcRe       = regexp.MustCompile(`(?i)\bsrc\s*=`)
)

// pageError classifies validation failures so fetch-all can stop on
// site-wide failures (authentication, ban, rate limiting, challenge) while
// continuing past per-page issues.
type pageError struct {
	Kind   string
	Reason string
}

func (e *pageError) Error() string { return e.Reason }

func newPageError(kind, format string, args ...any) *pageError {
	return &pageError{Kind: kind, Reason: fmt.Sprintf(format, args...)}
}

func errorKind(err error) string {
	if pe, ok := err.(*pageError); ok {
		return pe.Kind
	}
	return ""
}

func fatalKind(kind string) bool {
	switch kind {
	case "auth", "banned", "rate_limited", "challenge":
		return true
	}
	return false
}

func hasHTMLMarker(typ PageType, data []byte) bool {
	switch typ {
	case pageGalleryDetail:
		return (attrPresent(data, "id", "gn") || attrPresent(data, "id", "gj")) &&
			(attrPresent(data, "id", "gdd") || attrPresent(data, "id", "gdc") || attrPresent(data, "id", "gd1"))
	case pageGalleryPages:
		return attrPresent(data, "id", "gdt") &&
			(bytes.Contains(data, []byte("/s/")) || classPresent(data, "gpc") || bytes.Contains(data, []byte("Showing ")))
	case pageListing:
		if !classPresent(data, "itg") {
			return false
		}
		for _, cls := range []string{"glname", "glink", "gl3c", "gl3m", "gl4e", "gl1c", "gl1m", "gl1e", "gl2c", "gl5m"} {
			if classPresent(data, cls) {
				return true
			}
		}
		return false
	case pageSearch:
		if classPresent(data, "searchtext") {
			return true
		}
		lower := bytes.ToLower(data)
		if bytes.Contains(lower, []byte("no unfiltered results")) || bytes.Contains(lower, []byte("no hits found")) {
			return true
		}
		return false
	case pageImage:
		for _, tag := range imgTagRe.FindAll(data, -1) {
			if hasIDImg(tag) && attrSrcRe.Match(tag) {
				return true
			}
		}
		return false
	case pageTorrents:
		return (attrPresent(data, "id", "torrentinfo") || attrPresent(data, "id", "ett")) &&
			(attrPresent(data, "id", "torrentinfo") || bytes.Contains(data, []byte("/torrent/")) || attrPresent(data, "name", "gtid"))
	case pageMyTags:
		return (attrPresent(data, "id", "usertag_form") || attrPresent(data, "id", "tagset_form")) &&
			hasMyTagsCredentials(data)
	default:
		return false
	}
}

func hasIDImg(tag []byte) bool {
	if attrIDImgRe.Match(tag) {
		return true
	}
	return regexp.MustCompile(`(?i)\bid\s*=\s*["']img["']`).Match(tag)
}

var (
	apiUIDAssignRe = regexp.MustCompile(`(?i)\bapi[-_]?uid\b["']?\s*[:=]`)
	apiKeyAssignRe = regexp.MustCompile(`(?i)\bapi[-_]?key\b["']?\s*[:=]`)
)

func hasMyTagsCredentials(data []byte) bool {
	return apiUIDAssignRe.Match(data) && apiKeyAssignRe.Match(data)
}

func pageHasVisibleText(data []byte) bool {
	// Remove comments, script/style blocks and tags, then look for any
	// non-whitespace text. An empty skeleton is how ExHentai rejects a
	// missing/invalid session (the "sad panda" page).
	re := regexp.MustCompile(`(?is)<!--.*?-->|<script\b[^>]*>.*?</script>|<style\b[^>]*>.*?</style>|<[^>]*>`)
	stripped := re.ReplaceAll(data, nil)
	return len(bytes.TrimSpace(stripped)) > 0
}

// validatePageContent rejects error, login, banned and wrong-type documents
// before sanitization and again after sanitization.
func validatePageContent(typ PageType, data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return newPageError("auth", "empty response body (authentication rejected or sad panda page)")
	}
	lower := bytes.ToLower(data)
	switch {
	case bytes.Contains(lower, []byte("this ip address has been temporarily banned")),
		bytes.Contains(lower, []byte("ip address has been temporarily banned")):
		return newPageError("banned", "site reports a temporary IP ban")
	case bytes.Contains(lower, []byte("sad panda")):
		return newPageError("auth", "site returned the ExHentai sad panda rejection page")
	case passwordInputRe.Match(data),
		bytes.Contains(lower, []byte("you are not logged in")),
		bytes.Contains(lower, []byte("you must be logged in")):
		return newPageError("auth", "login/authentication page returned instead of the target page")
	case bytes.Contains(lower, []byte("just a moment...")):
		return newPageError("challenge", "bot challenge page returned instead of the target page")
	case bytes.Contains(lower, []byte("gallery not available")),
		bytes.Contains(lower, []byte("this gallery has been removed")),
		bytes.Contains(lower, []byte("this gallery does not exist")),
		bytes.Contains(lower, []byte("invalid gallery")):
		return newPageError("error_page", "gallery unavailable error page returned")
	}
	if !hasHTMLMarker(typ, data) {
		if !pageHasVisibleText(data) {
			return newPageError("auth", "page has no visible content or target markers (authentication rejected or sad panda page)")
		}
		return newPageError("marker", "response does not contain the expected %s page features", typ)
	}
	return nil
}
