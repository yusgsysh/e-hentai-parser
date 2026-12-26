package ehentai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testServerClient(t *testing.T, handler http.HandlerFunc, mutate func(*Config)) (*Client, *httptest.Server, *url.URL) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Site:            SiteExHentai,
		BaseURL:         base,
		RequestInterval: -1,
		MaxRetries:      -1,
		RetryDelay:      time.Millisecond,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return client, srv, base
}

func writeHTML(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=UTF-8")
	_, _ = w.Write(body)
}

func loadOneFixture(t *testing.T, key string) []byte {
	t.Helper()
	fixtures := loadFixturesByType(t)
	data, ok := fixtures[key]
	if !ok {
		t.Fatalf("fixture %s not found", key)
	}
	return data
}

func TestClientGetGalleryAndByID(t *testing.T) {
	detailHTML := loadOneFixture(t, "exhentai/gallery-detail")
	var paths []string
	client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path != "/g/4421660/6c5fe50e63/" {
			http.NotFound(w, r)
			return
		}
		writeHTML(w, detailHTML)
	}, nil)

	detail, err := client.GetGallery(context.Background(), srv.URL+"/g/4421660/6c5fe50e63/")
	if err != nil {
		t.Fatalf("GetGallery: %v", err)
	}
	if detail.GalleryID != 4421660 || detail.Title == "" || detail.Length <= 0 || len(detail.Tags) == 0 {
		t.Fatalf("unexpected detail: %+v", detail)
	}

	byID, err := client.GetGalleryByID(context.Background(), 4421660, "6c5fe50e63")
	if err != nil {
		t.Fatalf("GetGalleryByID: %v", err)
	}
	if byID.GalleryID != detail.GalleryID || byID.Title != detail.Title {
		t.Fatalf("ByID mismatch: %+v vs %+v", byID, detail)
	}

	// Relative same-origin URL resolves against BaseURL.
	if _, err := client.GetGallery(context.Background(), "/g/4421660/6c5fe50e63/"); err != nil {
		t.Fatalf("relative GetGallery: %v", err)
	}
	if len(paths) != 3 {
		t.Fatalf("paths = %v", paths)
	}

	if _, err := client.GetGallery(context.Background(), srv.URL+"/not-a-gallery"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("invalid gallery URL err = %v, want ErrInvalidURL", err)
	}
	if _, err := client.GetGalleryByID(context.Background(), 0, "tok"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("zero id err = %v, want ErrInvalidArgument", err)
	}
	if _, err := client.GetGalleryByID(context.Background(), 1, "../evil"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("bad token err = %v, want ErrInvalidArgument", err)
	}
	if _, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/?api_key=TOPSECRET"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("sensitive query err = %v, want ErrInvalidURL", err)
	} else if strings.Contains(err.Error(), "TOPSECRET") {
		t.Fatalf("error leaked query secret: %v", err)
	}
	if _, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/#frag"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("fragment err = %v, want ErrInvalidURL", err)
	}
	if _, err := client.GetGallery(context.Background(), "https://other.example/g/1/tok/"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("cross-origin err = %v, want ErrInvalidURL", err)
	}
}

func TestClientGalleryPagesAndImage(t *testing.T) {
	pagesHTML := loadOneFixture(t, "exhentai/gallery-pages")
	imageHTML := loadOneFixture(t, "exhentai/image")
	var gotQueries []string
	client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotQueries = append(gotQueries, r.URL.RawQuery)
		switch r.URL.Path {
		case "/g/4421660/6c5fe50e63/":
			writeHTML(w, pagesHTML)
		case "/s/c91e195f2d/4421660-1":
			writeHTML(w, imageHTML)
		default:
			http.NotFound(w, r)
		}
	}, nil)

	pages, err := client.GetGalleryPages(context.Background(), srv.URL+"/g/4421660/6c5fe50e63/?p=1")
	if err != nil {
		t.Fatalf("GetGalleryPages: %v", err)
	}
	if pages.Total != 506 || len(pages.PageURLs) != 20 || len(pages.Thumbnails) != 20 {
		t.Fatalf("pages total=%d urls=%d thumbs=%d", pages.Total, len(pages.PageURLs), len(pages.Thumbnails))
	}
	if len(gotQueries) == 0 || gotQueries[0] != "p=1" {
		t.Fatalf("query = %v, want p=1 preserved", gotQueries)
	}
	if pages.PageURLs[0] == "" || pages.Thumbnails[0].SpriteURL == "" {
		t.Fatalf("first page missing: %+v / %+v", pages.PageURLs[0], pages.Thumbnails[0])
	}

	image, err := client.GetImage(context.Background(), srv.URL+"/s/c91e195f2d/4421660-1")
	if err != nil {
		t.Fatalf("GetImage: %v", err)
	}
	if image.ImageURL == "" || image.Onclick == "" {
		t.Fatalf("image = %+v", image)
	}
	if !strings.Contains(image.NlFallbackURL, "nl=") {
		t.Fatalf("fallback URL = %q", image.NlFallbackURL)
	}
	if _, err := client.GetImage(context.Background(), srv.URL+"/g/1/tok/"); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("bad image URL err = %v", err)
	}
}

func TestClientGetTorrents(t *testing.T) {
	torrentsHTML := loadOneFixture(t, "exhentai/torrents")
	var gotQuery url.Values
	client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/gallerytorrents.php" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.Query()
		writeHTML(w, torrentsHTML)
	}, nil)

	torrents, err := client.GetTorrents(context.Background(), srv.URL+"/g/4421563/c8bd98b792/")
	if err != nil {
		t.Fatalf("GetTorrents: %v", err)
	}
	if gotQuery.Get("gid") != "4421563" || gotQuery.Get("t") != "c8bd98b792" {
		t.Fatalf("torrents query = %v, want gid and t token", gotQuery)
	}
	if len(torrents) != 22 {
		t.Fatalf("torrents = %d, want 22", len(torrents))
	}
	for i, tr := range torrents {
		if tr.GTID == "" || tr.Name == "" || tr.DownloadURL == "" {
			t.Fatalf("torrent[%d] = %+v", i, tr)
		}
	}
}

func TestClientSearchListingAndPagination(t *testing.T) {
	searchHTML := loadOneFixture(t, "exhentai/search")
	listingHTML := loadOneFixture(t, "exhentai/listing")
	var lastQuery url.Values
	client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		lastQuery = r.URL.Query()
		switch {
		case r.URL.Query().Get("page") == "next-search":
			writeHTML(w, searchHTML)
		case r.URL.Query().Get("page") == "next-listing":
			writeHTML(w, listingHTML)
		case r.URL.Query().Has("f_search"):
			writeHTML(w, searchHTML)
		case r.URL.Query().Has("no-hits") || r.URL.Path == "/nohits":
			writeHTML(w, []byte(`<html><body><div class="ido"><div><div class="searchtext"><p>Results</p></div></div><div><p>No unfiltered results found.</p></div></div></body></html>`))
		case r.URL.Query().Has("unexpected"):
			writeHTML(w, []byte(`<html><body><p>hello</p></body></html>`))
		default:
			writeHTML(w, listingHTML)
		}
	}, nil)

	minPages := 5
	opts := &SearchOptions{
		Keyword:    "yuri",
		Categories: []string{"manga"},
		Tags:       []string{"female:yuri"},
		MinPages:   &minPages,
		HasTorrent: true,
	}
	page, err := client.Search(context.Background(), opts)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if !page.ResultsFound || len(page.Results) != 25 || !page.SearchTotalOK || page.SearchTotal <= 0 {
		t.Fatalf("search page = %+v", page)
	}
	if got := lastQuery.Get("f_search"); !strings.Contains(got, "yuri") || !strings.Contains(got, "tag:female:yuri") {
		t.Fatalf("f_search = %q", got)
	}
	if lastQuery.Get("f_cats") == "" || lastQuery.Get("advsearch") != "1" || lastQuery.Get("f_spf") != "5" || lastQuery.Get("f_sto") != "on" {
		t.Fatalf("search query = %v", lastQuery)
	}

	// Pagination via returned cursor URL.
	if _, err := client.GetSearchPage(context.Background(), srv.URL+"/?page=next-search"); err != nil {
		t.Fatalf("GetSearchPage: %v", err)
	}
	if lastQuery.Get("page") != "next-search" {
		t.Fatalf("search page query = %v", lastQuery)
	}

	listing, err := client.GetGalleryListing(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetGalleryListing: %v", err)
	}
	if !listing.ResultsFound || len(listing.Results) != 25 {
		t.Fatalf("listing = %+v", listing)
	}
	if len(lastQuery) != 0 {
		t.Fatalf("plain listing query = %v, want empty", lastQuery)
	}

	listingOpts := &ListingOptions{
		Categories: []string{"manga"},
		Nav:        ListingNavOptions{Seek: "2024-01", Jump: "1y"},
	}
	if _, err := client.GetGalleryListing(context.Background(), listingOpts); err != nil {
		t.Fatalf("filtered listing: %v", err)
	}
	if lastQuery.Get("f_cats") == "" || lastQuery.Get("seek") != "2024-01" || lastQuery.Get("jump") != "1y" {
		t.Fatalf("filtered list query = %v", lastQuery)
	}
	if _, err := client.GetListingPage(context.Background(), srv.URL+"/?page=next-listing"); err != nil {
		t.Fatalf("GetListingPage: %v", err)
	}
	if lastQuery.Get("page") != "next-listing" {
		t.Fatalf("listing page query = %v", lastQuery)
	}

	noHits, err := client.GetSearchPage(context.Background(), srv.URL+"/nohits")
	if err != nil {
		t.Fatalf("no-hits search: %v", err)
	}
	if noHits.ResultsFound || noHits.NoHits == "" {
		t.Fatalf("no-hits page = %+v", noHits)
	}
	if _, err := client.GetSearchPage(context.Background(), srv.URL+"/?unexpected=1"); !errors.Is(err, ErrUnexpectedPage) {
		t.Fatalf("unexpected page err = %v, want ErrUnexpectedPage", err)
	}
}

func TestClientAuthStatesAndMyTags(t *testing.T) {
	fixtures := loadFixturesByType(t)
	myTagsHTML := fixtures["exhentai/my-tags"]
	loginHTML := []byte(`<html><body><form method="post"><input type="text" name="UserName"/><input type="password" name="PassWord"/></form></body></html>`)
	ipBannedHTML := []byte(`<html><body>This IP address has been temporarily banned</body></html>`)
	challengeHTML := []byte(`<html><body>Just a moment...</body></html>`)

	t.Run("authenticated from real page without cookie", func(t *testing.T) {
		client, _, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/mytags" {
				http.NotFound(w, r)
				return
			}
			if got := r.Header.Get("Cookie"); got != "sl=dm_2" {
				t.Errorf("cookie = %q, want pinned layout cookie sl=dm_2", got)
			}
			writeHTML(w, myTagsHTML)
		}, nil)
		status, err := client.CheckAuth(context.Background())
		if err != nil {
			t.Fatalf("CheckAuth: %v", err)
		}
		if !status.Authenticated || status.State != AuthAuthenticated || status.StatusCode != 200 {
			t.Fatalf("status = %+v", status)
		}
		snap, err := client.GetMyTags(context.Background())
		if err != nil {
			t.Fatalf("GetMyTags: %v", err)
		}
		if len(snap.Tags) == 0 || snap.APIKey == "" {
			t.Fatalf("snapshot fields missing: %+v", snap)
		}
		js, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(js, []byte(snap.APIKey)) || bytes.Contains(js, []byte(`"APIKey"`)) {
			t.Fatalf("JSON leaked credentials: %s", js)
		}
	})

	t.Run("cookie present but login page", func(t *testing.T) {
		client, _, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeHTML(w, loginHTML)
		}, func(c *Config) { c.Cookie = testCookieHeader() })
		status, err := client.CheckAuth(context.Background())
		if err != nil {
			t.Fatalf("CheckAuth: %v", err)
		}
		if status.Authenticated || status.State != AuthNotLoggedIn {
			t.Fatalf("status = %+v", status)
		}
		if _, err := client.GetMyTags(context.Background()); !errors.Is(err, ErrNotAuthenticated) {
			t.Fatalf("GetMyTags err = %v, want ErrNotAuthenticated", err)
		}
	})

	t.Run("sad panda empty body", func(t *testing.T) {
		client, _, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
		}, nil)
		status, err := client.CheckAuth(context.Background())
		if err != nil {
			t.Fatalf("CheckAuth: %v", err)
		}
		if status.Authenticated || status.State != AuthSessionExpired {
			t.Fatalf("status = %+v", status)
		}
		if _, err := client.GetMyTags(context.Background()); !errors.Is(err, ErrNotAuthenticated) || !errors.Is(err, ErrSessionExpired) {
			t.Fatalf("GetMyTags err = %v, want both auth sentinels", err)
		}
	})

	t.Run("IP banned", func(t *testing.T) {
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeHTML(w, ipBannedHTML)
		}, nil)
		status, err := client.CheckAuth(context.Background())
		if err != nil || status.Authenticated || status.State != AuthIPBanned {
			t.Fatalf("status = %+v err = %v", status, err)
		}
		if _, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/"); !errors.Is(err, ErrIPBanned) {
			t.Fatalf("GetGallery err = %v, want ErrIPBanned", err)
		}
	})

	t.Run("challenge", func(t *testing.T) {
		client, _, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeHTML(w, challengeHTML)
		}, nil)
		status, err := client.CheckAuth(context.Background())
		if err != nil || status.Authenticated || status.State != AuthAccessBlocked {
			t.Fatalf("status = %+v err = %v", status, err)
		}
	})

	t.Run("HTTP status auth states", func(t *testing.T) {
		for _, tc := range []struct {
			code  int
			state AuthState
		}{
			{http.StatusUnauthorized, AuthNotLoggedIn},
			{http.StatusForbidden, AuthPermissionDenied},
			{http.StatusTooManyRequests, AuthRateLimited},
			{http.StatusServiceUnavailable, AuthRateLimited},
		} {
			t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
				client, _, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "no", tc.code)
				}, nil)
				status, err := client.CheckAuth(context.Background())
				if err != nil {
					t.Fatalf("CheckAuth: %v", err)
				}
				if status.Authenticated || status.State != tc.state {
					t.Fatalf("status = %+v, want state %q", status, tc.state)
				}
				if status.StatusCode != tc.code {
					t.Fatalf("status code = %d, want %d", status.StatusCode, tc.code)
				}
			})
		}
	})
}

func TestClientCookiesJarAndExternalClient(t *testing.T) {
	detailHTML := loadOneFixture(t, "exhentai/gallery-detail")

	t.Run("config cookie header", func(t *testing.T) {
		var gotHeader string
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			gotHeader = r.Header.Get("Cookie")
			writeHTML(w, detailHTML)
		}, func(c *Config) {
			c.Cookie = testCookieHeader()
		})
		if _, err := client.GetGallery(context.Background(), srv.URL+"/g/4421660/6c5fe50e63/"); err != nil {
			t.Fatalf("GetGallery: %v", err)
		}
		req, _ := http.NewRequest(http.MethodGet, "https://example.invalid/", nil)
		req.Header.Set("Cookie", testCookieHeader())
		want := map[string]string{}
		for _, ck := range req.Cookies() {
			want[ck.Name] = ck.Value
		}
		got := map[string]string{}
		req2, _ := http.NewRequest(http.MethodGet, "https://example.invalid/", nil)
		req2.Header.Set("Cookie", gotHeader)
		for _, ck := range req2.Cookies() {
			got[ck.Name] = ck.Value
		}
		for _, name := range []string{"ipb_member_id", "ipb_pass_hash", "igneous", "sk"} {
			if got[name] != want[name] || got[name] == "" {
				t.Fatalf("cookie %s = %q, want %q (header=%q)", name, got[name], want[name], gotHeader)
			}
		}
		if got["sl"] != "dm_2" {
			t.Fatalf("cookie sl = %q, want pinned dm_2 (header=%q)", got["sl"], gotHeader)
		}
	})

	t.Run("external cookie jar", func(t *testing.T) {
		var gotCookie string
		client, srv, base := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			gotCookie = r.Header.Get("Cookie")
			writeHTML(w, detailHTML)
		}, nil)
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		jar.SetCookies(base, []*http.Cookie{{Name: "ipb_member_id", Value: "42", Path: "/"}})
		c2, err := NewClient(Config{
			Site:            SiteExHentai,
			BaseURL:         base,
			CookieJar:       jar,
			RequestInterval: -1,
			MaxRetries:      -1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c2.GetGallery(context.Background(), srv.URL+"/g/4421660/6c5fe50e63/"); err != nil {
			t.Fatalf("GetGallery: %v", err)
		}
		if !strings.Contains(gotCookie, "ipb_member_id=42") {
			t.Fatalf("cookie header = %q", gotCookie)
		}
		_ = client
	})

	t.Run("external HTTPClient config is not mutated", func(t *testing.T) {
		var redirects atomic.Int32
		extJar, _ := cookiejar.New(nil)
		customRedirect := func(req *http.Request, via []*http.Request) error {
			redirects.Add(1)
			return nil
		}
		ext := &http.Client{Jar: extJar, CheckRedirect: customRedirect, Timeout: 5 * time.Second}
		origRedirectPtr := reflect.ValueOf(ext.CheckRedirect).Pointer()

		client, srv, base := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/g/1/aaa/" {
				http.Redirect(w, r, "/g/1/bbb/", http.StatusFound)
				return
			}
			if r.URL.Path != "/g/1/bbb/" {
				http.NotFound(w, r)
				return
			}
			writeHTML(w, detailHTML)
		}, func(c *Config) {
			c.HTTPClient = ext
		})
		_ = base
		if ext.Jar != extJar || ext.Timeout != 5*time.Second || reflect.ValueOf(ext.CheckRedirect).Pointer() != origRedirectPtr {
			t.Fatal("external HTTPClient fields were mutated")
		}
		if _, err := client.GetGallery(context.Background(), srv.URL+"/g/1/aaa/"); err != nil {
			t.Fatalf("GetGallery through external client: %v", err)
		}
		if redirects.Load() != 1 {
			t.Fatalf("external redirect policy calls = %d, want 1", redirects.Load())
		}
		if reflect.ValueOf(ext.CheckRedirect).Pointer() != origRedirectPtr {
			t.Fatal("external CheckRedirect was replaced")
		}
	})

	t.Run("invalid cookies rejected", func(t *testing.T) {
		for _, raw := range []string{"not-a-pair", "a=1\nb=2", " ; ; "} {
			_, err := NewClient(Config{BaseURL: mustURL(t, "https://exhentai.org"), Cookie: raw})
			if !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("cookie %q err = %v, want ErrInvalidConfig", raw, err)
			}
		}
	})
}

func TestClientPinsExtendedLayoutCookie(t *testing.T) {
	detailHTML := loadOneFixture(t, "exhentai/gallery-detail")
	var mu sync.Mutex
	var sent []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		set := map[string]string{}
		for _, ck := range r.Cookies() {
			set[ck.Name] = ck.Value
		}
		mu.Lock()
		sent = append(sent, set)
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "sl", Value: "dm_0", Path: "/"})
		writeHTML(w, detailHTML)
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	client, err := NewClient(Config{
		Site:            SiteExHentai,
		BaseURL:         base,
		Cookie:          "ipb_member_id=1; ipb_pass_hash=2; sl=dm_0",
		RequestInterval: -1,
		MaxRetries:      -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := client.GetGallery(context.Background(), srv.URL+"/g/4421660/6c5fe50e63/"); err != nil {
			t.Fatalf("GetGallery: %v", err)
		}
	}
	if len(sent) != 2 {
		t.Fatalf("requests = %d, want 2", len(sent))
	}
	for i, got := range sent {
		if got["sl"] != "dm_2" {
			t.Errorf("request %d sl = %q, want dm_2", i, got["sl"])
		}
	}
}

func TestClientRetriesStatusesAndErrors(t *testing.T) {
	detailHTML := loadOneFixture(t, "exhentai/gallery-detail")
	base := mustURL(t, "https://exhentai.org")

	t.Run("503 retried then succeeds", func(t *testing.T) {
		var count atomic.Int32
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			n := count.Add(1)
			if r.Method != http.MethodGet {
				t.Errorf("method = %s", r.Method)
			}
			if n < 3 {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			writeHTML(w, detailHTML)
		}, func(c *Config) {
			c.MaxRetries = 2
		})
		if _, err := client.GetGallery(context.Background(), srv.URL+"/g/4421660/6c5fe50e63/"); err != nil {
			t.Fatalf("GetGallery: %v", err)
		}
		if count.Load() != 3 {
			t.Fatalf("requests = %d, want 3", count.Load())
		}
	})

	t.Run("404 not retried", func(t *testing.T) {
		var count atomic.Int32
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			http.NotFound(w, r)
		}, func(c *Config) { c.MaxRetries = 2 })
		_, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/")
		if !errors.Is(err, ErrHTTPStatus) {
			t.Fatalf("err = %v, want ErrHTTPStatus", err)
		}
		var statusErr *HTTPStatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != 404 {
			t.Fatalf("status error = %#v", err)
		}
		if count.Load() != 1 {
			t.Fatalf("requests = %d, want 1", count.Load())
		}
	})

	t.Run("401 and 403 classification and no retry", func(t *testing.T) {
		for _, tc := range []struct {
			code int
			want error
		}{
			{http.StatusUnauthorized, ErrNotAuthenticated},
			{http.StatusForbidden, ErrPermissionDenied},
		} {
			var count atomic.Int32
			client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				w.WriteHeader(tc.code)
			}, func(c *Config) { c.MaxRetries = 2 })
			_, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/")
			if !errors.Is(err, tc.want) {
				t.Fatalf("code %d err = %v, want %v", tc.code, err, tc.want)
			}
			if count.Load() != 1 {
				t.Fatalf("code %d requests = %d, want 1", tc.code, count.Load())
			}
		}
	})

	t.Run("Retry-After is respected and context bound", func(t *testing.T) {
		var count atomic.Int32
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
		}, func(c *Config) {
			c.MaxRetries = 2
			c.RetryDelay = time.Millisecond
		})
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := client.GetGallery(ctx, srv.URL+"/g/1/tok/")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("elapsed = %v, waiting not bounded by context", elapsed)
		}
		if count.Load() != 1 {
			t.Fatalf("requests = %d, want 1 before Retry-After wait", count.Load())
		}
	})

	t.Run("retry after 503 with Retry-After zero", func(t *testing.T) {
		var count atomic.Int32
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if count.Add(1) == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			writeHTML(w, detailHTML)
		}, func(c *Config) { c.MaxRetries = 1 })
		if _, err := client.GetGallery(context.Background(), srv.URL+"/g/4421660/6c5fe50e63/"); err != nil {
			t.Fatalf("GetGallery: %v", err)
		}
		if count.Load() != 2 {
			t.Fatalf("requests = %d, want 2", count.Load())
		}
	})

	t.Run("network error retried via custom transport", func(t *testing.T) {
		var count atomic.Int32
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if count.Add(1) == 1 {
				return nil, errors.New("temporary dial failure")
			}
			if req.Header.Get("User-Agent") == "" {
				t.Error("User-Agent not set")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       io.NopCloser(bytes.NewReader(detailHTML)),
				Request:    req,
			}, nil
		})
		client, err := NewClient(Config{
			Site:            SiteExHentai,
			BaseURL:         base,
			Transport:       rt,
			RequestInterval: -1,
			MaxRetries:      1,
			RetryDelay:      time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.GetGallery(context.Background(), "https://exhentai.org/g/4421660/6c5fe50e63/"); err != nil {
			t.Fatalf("GetGallery: %v", err)
		}
		if count.Load() != 2 {
			t.Fatalf("attempts = %d, want 2", count.Load())
		}
	})

	_ = base
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientTimeoutContextRedirectsAndLimits(t *testing.T) {
	detailHTML := loadOneFixture(t, "exhentai/gallery-detail")

	t.Run("request timeout", func(t *testing.T) {
		var count atomic.Int32
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			select {
			case <-time.After(300 * time.Millisecond):
				writeHTML(w, detailHTML)
			case <-r.Context().Done():
			}
		}, func(c *Config) {
			c.Timeout = 30 * time.Millisecond
			c.MaxRetries = 2
		})
		start := time.Now()
		_, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want DeadlineExceeded", err)
		}
		if time.Since(start) > 250*time.Millisecond {
			t.Fatalf("timeout took %v", time.Since(start))
		}
		if count.Load() != 1 {
			t.Fatalf("timeout attempts = %d, want 1 (timeouts not retried)", count.Load())
		}
	})

	t.Run("context cancellation", func(t *testing.T) {
		started := make(chan struct{})
		client, _, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-time.After(time.Second):
			case <-r.Context().Done():
			}
		}, nil)
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-started
			cancel()
		}()
		_, err := client.CheckAuth(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("same-origin redirect allowed", func(t *testing.T) {
		var paths []string
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			if r.URL.Path == "/g/1/aaa/" {
				http.Redirect(w, r, "/g/1/bbb/", http.StatusFound)
				return
			}
			writeHTML(w, detailHTML)
		}, nil)
		if _, err := client.GetGallery(context.Background(), srv.URL+"/g/1/aaa/"); err != nil {
			t.Fatalf("GetGallery: %v", err)
		}
		if len(paths) != 2 || paths[0] != "/g/1/aaa/" || paths[1] != "/g/1/bbb/" {
			t.Fatalf("paths = %v", paths)
		}
	})

	t.Run("cross-origin redirect rejected", func(t *testing.T) {
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://evil.example/g/1/bbb/", http.StatusFound)
		}, func(c *Config) {
			c.MaxRetries = 2
		})
		_, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/")
		if !errors.Is(err, ErrCrossOriginRedirect) {
			t.Fatalf("err = %v, want ErrCrossOriginRedirect", err)
		}
	})

	t.Run("too many redirects", func(t *testing.T) {
		var count atomic.Int32
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			http.Redirect(w, r, "/g/1/tok/", http.StatusFound)
		}, func(c *Config) {
			c.MaxRetries = 2
		})
		_, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/")
		if !errors.Is(err, ErrTooManyRedirects) {
			t.Fatalf("err = %v, want ErrTooManyRedirects", err)
		}
		if n := count.Load(); n == 0 || n > 5 {
			t.Fatalf("redirect attempts = %d, want at most 5", n)
		}
	})

	t.Run("custom CheckRedirect runs after safety checks", func(t *testing.T) {
		var called atomic.Int32
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://evil.example/x", http.StatusFound)
		}, func(c *Config) {
			c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				called.Add(1)
				return nil
			}
		})
		if _, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/"); !errors.Is(err, ErrCrossOriginRedirect) {
			t.Fatalf("err = %v, want ErrCrossOriginRedirect", err)
		}
		if called.Load() != 0 {
			t.Fatalf("custom CheckRedirect called despite default rejection")
		}
	})

	t.Run("response size limit", func(t *testing.T) {
		big := bytes.Repeat([]byte("a"), 1024)
		client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeHTML(w, big)
		}, func(c *Config) { c.MaxResponseBytes = 64 })
		_, err := client.GetGallery(context.Background(), srv.URL+"/g/1/tok/")
		if !errors.Is(err, ErrResponseTooLarge) {
			t.Fatalf("err = %v, want ErrResponseTooLarge", err)
		}
	})

	t.Run("request interval", func(t *testing.T) {
		myTagsHTML := loadOneFixture(t, "exhentai/my-tags")
		var mu = make(chan time.Time, 4)
		client, _, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
			mu <- time.Now()
			writeHTML(w, myTagsHTML)
		}, func(c *Config) { c.RequestInterval = 30 * time.Millisecond })
		if _, err := client.CheckAuth(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := client.GetMyTags(context.Background()); err != nil {
			t.Fatal(err)
		}
		first, second := <-mu, <-mu
		if gap := second.Sub(first); gap < 20*time.Millisecond {
			t.Fatalf("request gap = %v, want >= 20ms", gap)
		}
	})
}

func TestClientProxyAndTransport(t *testing.T) {
	imageHTML := loadOneFixture(t, "exhentai/image")
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Host != "example.invalid" {
			t.Errorf("proxy target host = %q, want example.invalid", r.URL.Host)
		}
		writeHTML(w, imageHTML)
	}))
	defer proxy.Close()
	proxyURL, _ := url.Parse(proxy.URL)
	base := mustURL(t, "http://example.invalid")
	client, err := NewClient(Config{
		Site:            SiteExHentai,
		BaseURL:         base,
		Proxy:           proxyURL,
		RequestInterval: -1,
		MaxRetries:      -1,
	})
	if err != nil {
		t.Fatalf("NewClient with proxy: %v", err)
	}
	img, err := client.GetImage(context.Background(), "http://example.invalid/s/abc/123-1")
	if err != nil {
		t.Fatalf("GetImage through proxy: %v", err)
	}
	if img.ImageURL == "" || hits.Load() != 1 {
		t.Fatalf("img=%+v proxy hits=%d", img, hits.Load())
	}

	t.Run("custom transport", func(t *testing.T) {
		detailHTML := loadOneFixture(t, "exhentai/gallery-detail")
		var seen atomic.Int32
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			seen.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     http.Header{"Content-Type": []string{"text/html"}},
				Body:       io.NopCloser(bytes.NewReader(detailHTML)),
				Request:    req,
			}, nil
		})
		c, err := NewClient(Config{
			Site:            SiteExHentai,
			BaseURL:         mustURL(t, "https://exhentai.org"),
			Transport:       rt,
			RequestInterval: -1,
			MaxRetries:      -1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.GetGallery(context.Background(), "https://exhentai.org/g/4421660/6c5fe50e63/"); err != nil {
			t.Fatalf("GetGallery with custom transport: %v", err)
		}
		if seen.Load() != 1 {
			t.Fatalf("transport calls = %d, want 1", seen.Load())
		}
	})
}

func TestClientDoesNotLeakSecretsAndValidatesConfig(t *testing.T) {
	secretCookie := testCookieHeader() + "; note=SUPERSECRETCOOKIE"
	client, srv, _ := testServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "server failure", http.StatusInternalServerError)
	}, func(c *Config) { c.Cookie = secretCookie })
	_, err := client.GetGallery(context.Background(), srv.URL+"/g/4421660/6c5fe50e63/")
	if err == nil {
		t.Fatal("expected error")
	}
	for _, secret := range []string{"SUPERSECRETCOOKIE", "igsecret", "sksecret"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret %q: %v", secret, err)
		}
	}
	if !strings.Contains(err.Error(), "/g/4421660/6c5fe50e63/") {
		t.Fatalf("error should retain safe URL context: %v", err)
	}

	if got := sanitizeURL("https://user:USERPASSWORD@exhentai.org/path?api_key=KEYVALUE&f_search=cat&sk=SKVALUE"); strings.Contains(got, "USERPASSWORD") || strings.Contains(got, "KEYVALUE") || strings.Contains(got, "SKVALUE") {
		t.Fatalf("sanitizeURL leaked secret: %s", got)
	}

	invalidConfigs := []Config{
		{Site: Site("unknown")},
		{BaseURL: mustURL(t, "ftp://exhentai.org")},
		{BaseURL: mustURL(t, "https://user:pass@exhentai.org")},
		{BaseURL: mustURL(t, "https://exhentai.org/some/path")},
		{BaseURL: mustURL(t, "https://exhentai.org/?x=1")},
		{MaxResponseBytes: -1},
		{MaxRetries: 100},
		{RetryDelay: -time.Second},
		{Proxy: mustURL(t, "ftp://proxy.example")},
		{HTTPClient: &http.Client{}, Proxy: mustURL(t, "http://proxy.example")},
		{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, nil }), Proxy: mustURL(t, "http://proxy.example")},
	}
	for i, cfg := range invalidConfigs {
		if _, err := NewClient(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("invalid config[%d] err = %v, want ErrInvalidConfig", i, err)
		}
	}

	zero, err := NewClient(Config{})
	if err != nil {
		t.Fatalf("NewClient(zero): %v", err)
	}
	if zero.Site() != SiteEHentai || zero.BaseURL().Host != "e-hentai.org" {
		t.Fatalf("zero client site=%q base=%v", zero.Site(), zero.BaseURL())
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func testCookieHeader() string {
	return strings.Join([]string{
		"ipb_member_id" + "=" + "123",
		"ipb_pass_hash" + "=" + "pass456",
		"igneous" + "=" + "ig789",
		"sk" + "=" + "skabc",
	}, "; ")
}
