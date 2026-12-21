package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func makeTestCollector(t *testing.T, site SiteInfo, cookie string, identifiers []string, delay time.Duration, maxBytes int64) *collector {
	t.Helper()
	opts := collectorOptions{
		Site:         site,
		CookieHeader: cookie,
		Identifiers:  identifiers,
		Delay:        delay,
		Timeout:      5 * time.Second,
		MaxBytes:     maxBytes,
	}
	c, err := newCollector(opts)
	if err != nil {
		t.Fatalf("newCollector: %v", err)
	}
	return c
}

func TestFetchPageAllTypesSanitizesInMemory(t *testing.T) {
	var mu sync.Mutex
	seenPaths := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Cookie"); got != testCookie {
			t.Errorf("Cookie header = %q, want test cookie", got)
		}
		if got := r.Header.Get("User-Agent"); !strings.Contains(got, "fixture-collector") {
			t.Errorf("User-Agent = %q", got)
		}
		mu.Lock()
		seenPaths[r.URL.Path]++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		switch r.URL.Path {
		case "/g/12345/tok1234567/":
			if r.URL.Query().Has("p") {
				fmt.Fprint(w, sampleGalleryPagesHTML())
			} else {
				fmt.Fprint(w, sampleGalleryDetailHTML())
			}
		case "/":
			if r.URL.Query().Has("f_search") {
				fmt.Fprint(w, sampleSearchHTML())
			} else {
				fmt.Fprint(w, sampleListingHTML())
			}
		case "/s/pageToken/12345-1":
			fmt.Fprint(w, sampleImageHTML())
		case "/gallerytorrents.php":
			fmt.Fprint(w, sampleTorrentsHTML())
		case "/mytags":
			fmt.Fprint(w, sampleMyTagsHTML())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	site := testSiteForURL(t, siteExHentai, server.URL)
	c := makeTestCollector(t, site, testCookie, []string{"TestAccount"}, 0, 0)
	cases := []struct {
		typ PageType
		url string
	}{
		{pageGalleryDetail, server.URL + "/g/12345/tok1234567/"},
		{pageGalleryPages, server.URL + "/g/12345/tok1234567/?p=0"},
		{pageListing, server.URL + "/"},
		{pageSearch, server.URL + "/?f_search=language%3Aenglish"},
		{pageImage, server.URL + "/s/pageToken/12345-1"},
		{pageTorrents, server.URL + "/gallerytorrents.php?gid=12345"},
		{pageMyTags, server.URL + "/mytags"},
	}
	for _, tc := range cases {
		t.Run(string(tc.typ), func(t *testing.T) {
			fp, err := c.fetchPage(context.Background(), tc.typ, tc.url)
			if err != nil {
				t.Fatalf("fetchPage: %v", err)
			}
			if fp.status != 200 || fp.contentType == "" || fp.fetchedAt.IsZero() {
				t.Errorf("metadata = status %d contentType %q fetchedAt %v", fp.status, fp.contentType, fp.fetchedAt)
			}
			if err := validatePageContent(tc.typ, fp.sanitized); err != nil {
				t.Errorf("sanitized page failed marker validation: %v", err)
			}
			if err := scanSanitized(fp.sanitized); err != nil {
				t.Errorf("sanitized page failed leak scan: %v", err)
			}
			s := string(fp.sanitized)
			for _, secret := range []string{"987654", "cookie-pass-hash-987654", "TestAccount", "testapikey0123456789", "12345;"} {
				if strings.Contains(s, secret) {
					t.Errorf("secret %q survived in %s fixture", secret, tc.typ)
				}
			}
			if tc.typ == pageMyTags {
				if !strings.Contains(s, dummyAPIUID) || !strings.Contains(s, dummyAPIKey) {
					t.Errorf("my-tags fixture missing deterministic credential placeholders")
				}
				if !strings.Contains(s, "Logged in as REDACTED") {
					t.Errorf("logged-in account text was not redacted")
				}
			}
		})
	}
	mu.Lock()
	defer mu.Unlock()
	for path, n := range seenPaths {
		if n == 0 {
			t.Errorf("path %s was never requested", path)
		}
	}
}

func TestFetchPageRejectsBadResponses(t *testing.T) {
	cases := []struct {
		name     string
		typ      PageType
		path     string
		handler  func(w http.ResponseWriter, r *http.Request)
		wantKind string
		maxBytes int64
	}{
		{
			name: "http 404", typ: pageGalleryDetail, path: "/g/12345/tok1234567/", wantKind: "http",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, sampleGalleryDetailHTML())
			},
		},
		{
			name: "http 403", typ: pageGalleryDetail, path: "/g/12345/tok1234567/", wantKind: "auth",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
			},
		},
		{
			name: "http 429", typ: pageGalleryDetail, path: "/g/12345/tok1234567/", wantKind: "rate_limited",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
			},
		},
		{
			name: "wrong content type", typ: pageGalleryDetail, path: "/g/12345/tok1234567/", wantKind: "content_type",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"ok":true}`)
			},
		},
		{
			name: "missing content type", typ: pageGalleryDetail, path: "/g/12345/tok1234567/", wantKind: "content_type",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header()["Content-Type"] = nil
				fmt.Fprint(w, sampleGalleryDetailHTML())
			},
		},
		{
			name: "unrelated html", typ: pageGalleryDetail, path: "/g/12345/tok1234567/", wantKind: "marker",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, `<html><body><p>unrelated page</p></body></html>`)
			},
		},
		{
			name: "sad panda", typ: pageMyTags, path: "/mytags", wantKind: "auth",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, `<html><head></head><body></body></html>`)
			},
		},
		{
			name: "ip banned", typ: pageMyTags, path: "/mytags", wantKind: "banned",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, `<html><body>This IP address has been temporarily banned.</body></html>`)
			},
		},
		{
			name: "login page", typ: pageMyTags, path: "/mytags", wantKind: "auth",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, `<html><body><form action="/login"><input type="password" /></form></body></html>`)
			},
		},
		{
			name: "sanitization refused", typ: pageMyTags, path: "/mytags", wantKind: "sanitize",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, `<html><body><form id="usertag_form"></form><div id="tagset_form"></div><script>var apiuid = 100; var apikey = `+"`"+`unclosed</script></body></html>`)
			},
		},
		{
			name: "response too large", typ: pageGalleryDetail, path: "/g/12345/tok1234567/", wantKind: "size", maxBytes: 64,
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, sampleGalleryDetailHTML())
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(tc.handler))
			defer server.Close()
			site := testSiteForURL(t, siteExHentai, server.URL)
			c := makeTestCollector(t, site, testCookie, nil, 0, tc.maxBytes)
			_, err := c.fetchPage(context.Background(), tc.typ, server.URL+tc.path)
			if err == nil {
				t.Fatal("expected fetchPage to fail")
			}
			if got := errorKind(err); got != tc.wantKind {
				t.Errorf("error kind = %q, want %q (err: %v)", got, tc.wantKind, err)
			}
		})
	}

	t.Run("redirect to other host rejected", func(t *testing.T) {
		otherHits := 0
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			otherHits++
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, sampleGalleryDetailHTML())
		}))
		defer other.Close()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/g/12345/tok1234567/", http.StatusFound)
		}))
		defer server.Close()
		site := testSiteForURL(t, siteExHentai, server.URL)
		c := makeTestCollector(t, site, testCookie, nil, 0, 0)
		_, err := c.fetchPage(context.Background(), pageGalleryDetail, server.URL+"/g/12345/tok1234567/")
		if err == nil || errorKind(err) != "redirect" {
			t.Fatalf("err = %v (kind %q), want redirect rejection", err, errorKind(err))
		}
		if otherHits != 0 {
			t.Errorf("other host received %d requests, want 0", otherHits)
		}
	})

	t.Run("redirect to login path rejected", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/login" {
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, `<html><body>login page</body></html>`)
				return
			}
			http.Redirect(w, r, "/login", http.StatusFound)
		}))
		defer server.Close()
		site := testSiteForURL(t, siteExHentai, server.URL)
		c := makeTestCollector(t, site, testCookie, nil, 0, 0)
		_, err := c.fetchPage(context.Background(), pageGalleryDetail, server.URL+"/g/12345/tok1234567/")
		if err == nil || errorKind(err) != "url" {
			t.Fatalf("err = %v (kind %q), want final URL rejection", err, errorKind(err))
		}
	})
}

func TestCheckAuth(t *testing.T) {
	newServer := func(status int, body string, redirectTo string) (*httptest.Server, *string) {
		var gotCookie string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCookie = r.Header.Get("Cookie")
			if redirectTo != "" && r.URL.Path == "/mytags" {
				http.Redirect(w, r, redirectTo, http.StatusFound)
				return
			}
			if status != 200 {
				w.WriteHeader(status)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, body)
		}))
		return server, &gotCookie
	}

	t.Run("authenticated", func(t *testing.T) {
		server, gotCookie := newServer(200, sampleMyTagsHTML(), "")
		defer server.Close()
		site := testSiteForURL(t, siteExHentai, server.URL)
		c := makeTestCollector(t, site, testCookie, nil, 0, 0)
		status, err := c.checkAuth(context.Background())
		if err != nil {
			t.Fatalf("checkAuth: %v", err)
		}
		if !status.Authenticated {
			t.Fatalf("Authenticated = false: %s", status.Reason)
		}
		if *gotCookie != testCookie {
			t.Errorf("cookie header = %q, want test cookie", *gotCookie)
		}
		if !strings.HasSuffix(status.FinalURL, "/mytags") {
			t.Errorf("FinalURL = %q", status.FinalURL)
		}
	})

	for name, body := range map[string]string{
		"sad panda": `<html><head></head><body></body></html>`,
		"login":     `<html><body><form><input type="password" /></form></body></html>`,
		"banned":    `<html><body>This IP address has been temporarily banned.</body></html>`,
		"wrong":     `<html><body>Some other page</body></html>`,
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := newServer(200, body, "")
			defer server.Close()
			site := testSiteForURL(t, siteExHentai, server.URL)
			c := makeTestCollector(t, site, testCookie, nil, 0, 0)
			status, err := c.checkAuth(context.Background())
			if err != nil {
				t.Fatalf("checkAuth: %v", err)
			}
			if status.Authenticated || status.Reason == "" {
				t.Errorf("status = %+v, want not authenticated with reason", status)
			}
		})
	}

	t.Run("redirected to login", func(t *testing.T) {
		server, _ := newServer(200, `<html><body>login page</body></html>`, "/login")
		defer server.Close()
		site := testSiteForURL(t, siteExHentai, server.URL)
		c := makeTestCollector(t, site, testCookie, nil, 0, 0)
		status, err := c.checkAuth(context.Background())
		if err != nil {
			t.Fatalf("checkAuth: %v", err)
		}
		if status.Authenticated || !strings.Contains(status.Reason, "/login") {
			t.Errorf("status = %+v, want redirect reason", status)
		}
	})

	t.Run("http 403", func(t *testing.T) {
		server, _ := newServer(403, "", "")
		defer server.Close()
		site := testSiteForURL(t, siteExHentai, server.URL)
		c := makeTestCollector(t, site, testCookie, nil, 0, 0)
		status, err := c.checkAuth(context.Background())
		if err != nil {
			t.Fatalf("checkAuth: %v", err)
		}
		if status.Authenticated || !strings.Contains(status.Reason, "403") {
			t.Errorf("status = %+v", status)
		}
	})
}

func TestExecuteFetchTasksRateLimitsAndAbortsOnFatal(t *testing.T) {
	t.Run("spacing and concurrency", func(t *testing.T) {
		var mu sync.Mutex
		var starts []time.Time
		inFlight, maxInFlight := 0, 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			starts = append(starts, time.Now())
			inFlight++
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			mu.Lock()
			inFlight--
			mu.Unlock()
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, sampleGalleryDetailHTML())
		}))
		defer server.Close()
		site := testSiteForURL(t, siteExHentai, server.URL)
		const delay = 60 * time.Millisecond
		c := makeTestCollector(t, site, testCookie, nil, delay, 0)
		store, err := openFixtureStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		rawURL := server.URL + "/g/12345/tok1234567/"
		tasks := []fetchTask{
			{typ: pageGalleryDetail, rawURL: rawURL},
			{typ: pageGalleryDetail, rawURL: rawURL},
			{typ: pageGalleryDetail, rawURL: rawURL},
		}
		results := executeFetchTasks(context.Background(), c, store, site, tasks, 2)
		if len(results) != 3 {
			t.Fatalf("results = %d, want 3", len(results))
		}
		for _, res := range results {
			if res.err != nil {
				t.Errorf("task error: %v", res.err)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(starts) != 3 {
			t.Fatalf("requests = %d, want 3", len(starts))
		}
		for i := 1; i < len(starts); i++ {
			if gap := starts[i].Sub(starts[i-1]); gap < delay-15*time.Millisecond {
				t.Errorf("request gap = %v, want >= ~%v", gap, delay)
			}
		}
		if maxInFlight > 2 {
			t.Errorf("max in-flight = %d, want <= 2", maxInFlight)
		}
	})

	t.Run("fatal error cancels remaining tasks", func(t *testing.T) {
		var mu sync.Mutex
		hits := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><body>This IP address has been temporarily banned.</body></html>`)
		}))
		defer server.Close()
		site := testSiteForURL(t, siteExHentai, server.URL)
		c := makeTestCollector(t, site, testCookie, nil, 0, 0)
		store, err := openFixtureStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		tasks := []fetchTask{
			{typ: pageGalleryDetail, rawURL: server.URL + "/g/12345/tok1234567/"},
			{typ: pageListing, rawURL: server.URL + "/"},
			{typ: pageMyTags, rawURL: server.URL + "/mytags"},
		}
		results := executeFetchTasks(context.Background(), c, store, site, tasks, 1)
		skipped, failed := 0, 0
		for _, res := range results {
			if res.skipped {
				skipped++
			}
			if res.err != nil {
				failed++
			}
		}
		if failed != 1 || skipped != 2 {
			t.Errorf("failed=%d skipped=%d, want 1/2", failed, skipped)
		}
		mu.Lock()
		defer mu.Unlock()
		if hits != 1 {
			t.Errorf("server hits = %d, want 1 (remaining tasks cancelled)", hits)
		}
	})
}

func TestDiscoverImageURL(t *testing.T) {
	site := testSiteForURL(t, siteExHentai, "http://127.0.0.1:1234")
	got, ok := discoverImageURL(site, []byte(sampleGalleryPagesHTML()))
	if !ok {
		t.Fatal("image URL not discovered from gallery page")
	}
	if got != "http://127.0.0.1:1234/s/pageToken/12345-1" {
		t.Errorf("discovered = %q", got)
	}
	if _, ok := discoverImageURL(site, []byte(`<html><body><a href="https://evil.example/s/x/1-1">x</a></body></html>`)); ok {
		t.Error("offsite image link should be rejected")
	}
	if _, ok := discoverImageURL(site, []byte(`<html><body><a href="/g/1/tok/">x</a></body></html>`)); ok {
		t.Error("non-image link should not be discovered")
	}
}
