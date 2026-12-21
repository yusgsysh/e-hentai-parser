package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testEnv(extra map[string]string) func(string) string {
	values := map[string]string{}
	for k, v := range extra {
		values[k] = v
	}
	return func(key string) string {
		if v, ok := values[key]; ok {
			return v
		}
		return ""
	}
}

func withTestSite(t *testing.T, site SiteInfo) {
	t.Helper()
	old := resolveSite
	resolveSite = func(name string) (SiteInfo, error) {
		if name == site.Name {
			return site, nil
		}
		return defaultSite(name)
	}
	t.Cleanup(func() { resolveSite = old })
}

func TestCLIAuth(t *testing.T) {
	t.Run("authenticated", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/mytags" {
				http.NotFound(w, r)
				return
			}
			if r.Header.Get("Cookie") != testCookie {
				t.Errorf("server did not receive configured cookie")
			}
			w.Header().Set("Content-Type", "text/html; charset=UTF-8")
			fmt.Fprint(w, sampleMyTagsHTML())
		}))
		defer server.Close()
		withTestSite(t, testSiteForURL(t, siteExHentai, server.URL))

		var out, errOut bytes.Buffer
		code := run([]string{"auth", "-site", "exhentai"}, &out, &errOut, testEnv(map[string]string{
			"EXHENTAI_COOKIE": testCookie,
			"XDG_CONFIG_HOME": t.TempDir(),
		}))
		if code != 0 {
			t.Fatalf("exit = %d, stdout=%q stderr=%q", code, out.String(), errOut.String())
		}
		if !strings.Contains(out.String(), "authenticated: exhentai") {
			t.Errorf("stdout = %q", out.String())
		}
		secrets, _ := cookieSecretValues(testCookie)
		for _, s := range secrets {
			if strings.Contains(out.String(), s) || strings.Contains(errOut.String(), s) {
				t.Error("cookie secret appeared in command output")
			}
		}
	})

	t.Run("sad panda", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><head></head><body></body></html>`)
		}))
		defer server.Close()
		withTestSite(t, testSiteForURL(t, siteExHentai, server.URL))

		var out, errOut bytes.Buffer
		code := run([]string{"auth", "-site", "exhentai"}, &out, &errOut, testEnv(map[string]string{
			"EXHENTAI_COOKIE": testCookie,
			"XDG_CONFIG_HOME": t.TempDir(),
		}))
		if code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		if !strings.Contains(out.String(), "not authenticated") {
			t.Errorf("stdout = %q", out.String())
		}
	})

	t.Run("missing cookie", func(t *testing.T) {
		var out, errOut bytes.Buffer
		code := run([]string{"auth", "-site", "exhentai"}, &out, &errOut, testEnv(map[string]string{
			"XDG_CONFIG_HOME": t.TempDir(),
		}))
		if code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		if !strings.Contains(errOut.String(), "no cookie configured") || !strings.Contains(errOut.String(), "EXHENTAI_COOKIE") {
			t.Errorf("stderr = %q", errOut.String())
		}
	})

	t.Run("usage errors", func(t *testing.T) {
		var out, errOut bytes.Buffer
		if code := run([]string{"auth"}, &out, &errOut, testEnv(map[string]string{})); code != 2 {
			t.Errorf("missing -site exit = %d, want 2", code)
		}
		out.Reset()
		errOut.Reset()
		if code := run([]string{"auth", "-site", "exhentai", "-timeout", "0s"}, &out, &errOut, testEnv(map[string]string{})); code != 2 {
			t.Errorf("bad timeout exit = %d, want 2", code)
		}
	})
}

func TestCLIFetchStoreListDuplicateAndRefusal(t *testing.T) {
	var requestCount int
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requestCount++
		mu.Unlock()
		switch r.URL.Path {
		case "/g/12345/tok1234567/":
			w.Header().Set("Content-Type", "text/html; charset=UTF-8")
			fmt.Fprint(w, sampleGalleryDetailHTML())
		case "/mytags":
			w.Header().Set("Content-Type", "text/html; charset=UTF-8")
			fmt.Fprint(w, `<html><body><form action="/login"><input type="password" /></form></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	site := testSiteForURL(t, siteExHentai, server.URL)
	withTestSite(t, site)
	env := testEnv(map[string]string{
		"EXHENTAI_COOKIE": testCookie,
		"XDG_CONFIG_HOME": t.TempDir(),
	})
	outDir := filepath.Join(t.TempDir(), "fixtures")
	galleryURL := server.URL + "/g/12345/tok1234567/"

	var out, errOut bytes.Buffer
	code := run([]string{"fetch", "-site", "exhentai", "-type", "gallery-detail", "-url", galleryURL, "-out", outDir}, &out, &errOut, env)
	if code != 0 {
		t.Fatalf("fetch exit = %d, stderr=%q stdout=%q", code, errOut.String(), out.String())
	}
	if !strings.Contains(out.String(), "saved gallery-detail:") {
		t.Errorf("stdout = %q", out.String())
	}
	secrets, _ := cookieSecretValues(testCookie)
	for _, s := range secrets {
		if strings.Contains(out.String(), s) || strings.Contains(errOut.String(), s) {
			t.Error("cookie secret appeared in command output")
		}
	}
	manifest, found, err := loadManifest(outDir)
	if err != nil || !found || len(manifest.Fixtures) != 1 {
		t.Fatalf("manifest: found=%v len=%d err=%v", found, len(manifest.Fixtures), err)
	}
	first := manifest.Fixtures[0]
	if first.Site != siteExHentai || first.PageType != string(pageGalleryDetail) || first.FetchedAt.IsZero() {
		t.Errorf("fixture record = %+v", first)
	}
	fileData, err := os.ReadFile(filepath.Join(outDir, first.File))
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePageContent(pageGalleryDetail, fileData); err != nil {
		t.Errorf("saved fixture invalid: %v", err)
	}
	if err := scanSanitized(fileData); err != nil {
		t.Errorf("saved fixture leak scan: %v", err)
	}

	// Same content again must deduplicate and record another source time.
	out.Reset()
	errOut.Reset()
	code = run([]string{"fetch", "-site", "exhentai", "-type", "gallery-detail", "-url", galleryURL, "-out", outDir}, &out, &errOut, env)
	if code != 0 {
		t.Fatalf("duplicate fetch exit = %d, stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "duplicate gallery-detail:") {
		t.Errorf("stdout = %q", out.String())
	}
	manifest, _, err = loadManifest(outDir)
	if err != nil || len(manifest.Fixtures) != 1 || len(manifest.Fixtures[0].Sources) != 2 {
		t.Fatalf("manifest after duplicate = %+v, err=%v", manifest, err)
	}

	// Refused page must not create any fixture output.
	refusedDir := filepath.Join(t.TempDir(), "refused")
	out.Reset()
	errOut.Reset()
	code = run([]string{"fetch", "-site", "exhentai", "-type", "my-tags", "-url", server.URL + "/mytags", "-out", refusedDir}, &out, &errOut, env)
	if code != 1 {
		t.Fatalf("refused fetch exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "fetch refused my-tags") || !strings.Contains(errOut.String(), "login") {
		t.Errorf("stderr = %q", errOut.String())
	}
	if _, err := os.Stat(refusedDir); !os.IsNotExist(err) {
		t.Errorf("refused fetch created output directory (stat err=%v)", err)
	}

	// Invalid URL for the requested type is a usage error and makes no request.
	mu.Lock()
	before := requestCount
	mu.Unlock()
	out.Reset()
	errOut.Reset()
	code = run([]string{"fetch", "-site", "exhentai", "-type", "listing", "-url", "https://exhentai.org/?f_search=x", "-out", outDir}, &out, &errOut, env)
	if code != 2 || !strings.Contains(errOut.String(), "invalid URL") {
		t.Errorf("invalid url exit=%d stderr=%q", code, errOut.String())
	}
	mu.Lock()
	after := requestCount
	mu.Unlock()
	if after != before {
		t.Error("invalid URL caused a network request")
	}

	// Missing cookie for my-tags fails before any network request.
	out.Reset()
	errOut.Reset()
	code = run([]string{"fetch", "-site", "ehentai", "-type", "my-tags", "-url", "https://e-hentai.org/mytags", "-out", outDir}, &out, &errOut, testEnv(map[string]string{
		"XDG_CONFIG_HOME": t.TempDir(),
	}))
	if code != 1 || !strings.Contains(errOut.String(), "no cookie configured") {
		t.Errorf("missing cookie exit=%d stderr=%q", code, errOut.String())
	}

	// list command
	out.Reset()
	errOut.Reset()
	if code := run([]string{"list", "-dir", outDir}, &out, &errOut, env); code != 0 {
		t.Fatalf("list exit=%d stderr=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "gallery-detail") || !strings.Contains(out.String(), first.ID) {
		t.Errorf("list output = %q", out.String())
	}
	out.Reset()
	if code := run([]string{"list", "-dir", outDir, "-json"}, &out, &errOut, env); code != 0 {
		t.Fatalf("list json exit=%d stderr=%q", code, errOut.String())
	}
	var listed Manifest
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil || len(listed.Fixtures) != 1 {
		t.Errorf("list json = %q, err=%v", out.String(), err)
	}
}

func TestCLIPublicFetchWithoutCookie(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Errorf("public fetch sent unexpected cookie")
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, sampleGalleryDetailHTML())
	}))
	defer server.Close()
	withTestSite(t, testSiteForURL(t, siteEHentai, server.URL))
	outDir := t.TempDir()
	var out, errOut bytes.Buffer
	code := run([]string{
		"fetch", "-site", "ehentai", "-type", "gallery-detail",
		"-url", server.URL + "/g/12345/tok1234567/", "-out", outDir,
	}, &out, &errOut, testEnv(map[string]string{"XDG_CONFIG_HOME": t.TempDir()}))
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%q", code, errOut.String())
	}
	if _, err := os.Stat(filepath.Join(outDir, manifestFileName)); err != nil {
		t.Errorf("manifest not written: %v", err)
	}
}

func TestCLIFetchAllAllTypesAndImageDiscovery(t *testing.T) {
	var mu sync.Mutex
	paths := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != testCookie {
			t.Errorf("request missing configured cookie")
		}
		mu.Lock()
		paths[r.URL.Path]++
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
			if r.URL.Query().Get("f_search") == testSearchQuery {
				fmt.Fprint(w, sampleSearchHTML())
			} else if !r.URL.Query().Has("f_search") {
				fmt.Fprint(w, sampleListingHTML())
			} else {
				http.Error(w, "bad search query", http.StatusBadRequest)
			}
		case "/s/pageToken/12345-1":
			fmt.Fprint(w, sampleImageHTML())
		case "/gallerytorrents.php":
			if r.URL.Query().Get("gid") != "12345" || r.URL.Query().Get("t") != "tok1234567" {
				http.Error(w, "bad gid or token", http.StatusBadRequest)
				return
			}
			fmt.Fprint(w, sampleTorrentsHTML())
		case "/mytags":
			fmt.Fprint(w, sampleMyTagsHTML())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	withTestSite(t, testSiteForURL(t, siteExHentai, server.URL))
	outDir := filepath.Join(t.TempDir(), "fixtures")
	env := testEnv(map[string]string{
		"EXHENTAI_COOKIE": testCookie,
		"XDG_CONFIG_HOME": t.TempDir(),
	})
	var out, errOut bytes.Buffer
	code := run([]string{
		"fetch-all",
		"-site", "exhentai",
		"-gallery", server.URL + "/g/12345/tok1234567/",
		"-search", testSearchQuery,
		"-out", outDir,
		"-delay", "1s",
		"-concurrency", "2",
	}, &out, &errOut, env)
	if code != 0 {
		t.Fatalf("fetch-all exit = %d\nstdout=%s\nstderr=%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "fetch-all complete: saved=7 duplicate=0 failed=0 skipped=0") {
		t.Errorf("stdout = %s", out.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %s", errOut.String())
	}
	manifest, found, err := loadManifest(outDir)
	if err != nil || !found || len(manifest.Fixtures) != len(allPageTypes) {
		t.Fatalf("manifest fixtures = %d (found=%v err=%v), want %d", len(manifest.Fixtures), found, err, len(allPageTypes))
	}
	seenTypes := map[string]bool{}
	for _, rec := range manifest.Fixtures {
		seenTypes[rec.PageType] = true
		if rec.Site != siteExHentai || len(rec.Sources) != 1 || rec.HTTPStatus != 200 || rec.FetchedAt.IsZero() {
			t.Errorf("bad record: %+v", rec)
		}
		data, err := os.ReadFile(filepath.Join(outDir, rec.File))
		if err != nil {
			t.Errorf("read %s: %v", rec.File, err)
			continue
		}
		typ, _ := parsePageType(rec.PageType)
		if err := validatePageContent(typ, data); err != nil {
			t.Errorf("%s validation: %v", rec.File, err)
		}
		if err := scanSanitized(data); err != nil {
			t.Errorf("%s leak scan: %v", rec.File, err)
		}
		if bytes.Contains(data, []byte("TestAccount")) {
			t.Errorf("%s contains account identifier", rec.File)
		}
	}
	for _, typ := range allPageTypes {
		if !seenTypes[string(typ)] {
			t.Errorf("missing fixture for %s", typ)
		}
	}
	secrets, _ := cookieSecretValues(testCookie)
	for _, s := range secrets {
		if strings.Contains(out.String(), s) || strings.Contains(errOut.String(), s) {
			t.Error("cookie secret appeared in command output")
		}
	}
	mu.Lock()
	imageHits := paths["/s/pageToken/12345-1"]
	mu.Unlock()
	if imageHits != 1 {
		t.Errorf("image endpoint hits = %d, want 1 (discovered)", imageHits)
	}
}

func TestCLIFetchAllAbortsOnFatalAndValidatesFlags(t *testing.T) {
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
	withTestSite(t, site)
	env := testEnv(map[string]string{
		"EXHENTAI_COOKIE": testCookie,
		"XDG_CONFIG_HOME": t.TempDir(),
	})

	outDir := filepath.Join(t.TempDir(), "fixtures")
	var out, errOut bytes.Buffer
	code := run([]string{
		"fetch-all", "-site", "exhentai",
		"-gallery", server.URL + "/g/12345/tok1234567/",
		"-search", "x",
		"-types", "listing,search",
		"-out", outDir,
		"-delay", "1s",
	}, &out, &errOut, env)
	if code != 1 {
		t.Fatalf("exit = %d, want 1\nstdout=%s\nstderr=%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "failed listing") || !strings.Contains(errOut.String(), "skipped search") {
		t.Errorf("stderr = %s", errOut.String())
	}
	mu.Lock()
	if hits != 1 {
		t.Errorf("server hits = %d, want 1 after fatal cancel", hits)
	}
	mu.Unlock()

	usageCases := [][]string{
		{"fetch-all"},
		{"fetch-all", "-site", "exhentai", "-gallery", server.URL + "/g/12345/tok1234567/", "-search", "x", "-delay", "500ms"},
		{"fetch-all", "-site", "exhentai", "-gallery", server.URL + "/g/12345/tok1234567/", "-search", "x", "-concurrency", "3"},
		{"fetch-all", "-site", "exhentai", "-search", "x"},
		{"fetch-all", "-site", "exhentai", "-gallery", server.URL + "/g/12345/tok1234567/", "-types", "search"},
		{"fetch-all", "-site", "exhentai", "-gallery", "https://evil.example/g/1/tok/", "-search", "x"},
		{"fetch-all", "-site", "exhentai", "-gallery", server.URL + "/g/12345/tok1234567/", "-search", "x", "-types", "bogus"},
	}
	for _, args := range usageCases {
		out.Reset()
		errOut.Reset()
		if code := run(args, &out, &errOut, env); code != 2 {
			t.Errorf("run(%v) exit = %d, want 2 (stderr=%q)", args, code, errOut.String())
		}
	}
}

func TestCLIValidateAndTopLevelUsage(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	rec := buildValidFixtureRecord(t, dir, siteExHentai, pageMyTags, "", now)
	writeManifestFile(t, dir, rec)

	var out, errOut bytes.Buffer
	if code := run([]string{"validate", "-dir", dir}, &out, &errOut, testEnv(nil)); code != 0 {
		t.Fatalf("validate exit=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "validation passed: 1 fixture") {
		t.Errorf("stdout = %q", out.String())
	}

	// Corrupt the fixture and expect validation to report issues.
	if err := os.WriteFile(filepath.Join(dir, rec.File), []byte(`<html><body>corrupt</body></html>`), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate", "-dir", dir}, &out, &errOut, testEnv(nil)); code != 1 {
		t.Fatalf("corrupt validate exit=%d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "issue:") || !strings.Contains(out.String(), "validation failed") {
		t.Errorf("stdout=%q stderr=%q", out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"validate", "-dir", filepath.Join(t.TempDir(), "missing")}, &out, &errOut, testEnv(nil)); code != 1 {
		t.Errorf("missing dir validate exit=%d, want 1", code)
	}

	out.Reset()
	errOut.Reset()
	if code := run(nil, &out, &errOut, testEnv(nil)); code != 2 {
		t.Errorf("no args exit=%d, want 2", code)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"help"}, &out, &errOut, testEnv(nil)); code != 0 {
		t.Errorf("help exit=%d, want 0", code)
	}
	if !strings.Contains(out.String(), "fetch-all") {
		t.Errorf("help output = %q", out.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"bogus"}, &out, &errOut, testEnv(nil)); code != 2 {
		t.Errorf("unknown command exit=%d, want 2", code)
	}
}
