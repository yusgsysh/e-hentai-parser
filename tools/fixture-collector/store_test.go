package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func canonicalFixtureURL(typ PageType) string {
	switch typ {
	case pageGalleryDetail:
		return "https://exhentai.org/g/12345/tok1234567/"
	case pageGalleryPages:
		return "https://exhentai.org/g/12345/tok1234567/?p=0"
	case pageListing:
		return "https://exhentai.org/"
	case pageSearch:
		return "https://exhentai.org/?f_search=language%3Aenglish"
	case pageImage:
		return "https://exhentai.org/s/pageToken/12345-1"
	case pageTorrents:
		return "https://exhentai.org/gallerytorrents.php?gid=12345"
	case pageMyTags:
		return "https://exhentai.org/mytags"
	}
	return ""
}

func writeManifestFile(t *testing.T, dir string, records ...FixtureRecord) {
	t.Helper()
	m := Manifest{Version: manifestVersion, Fixtures: records}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(dir, manifestFileName), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func buildValidFixtureRecord(t *testing.T, dir, siteName string, typ PageType, sourceHTML string, fetchedAt time.Time) FixtureRecord {
	t.Helper()
	if sourceHTML == "" {
		sourceHTML = sampleHTMLForType(typ)
	}
	sanitized, summary, err := sanitizeHTML([]byte(sourceHTML), []string{"TestAccount"})
	if err != nil {
		t.Fatalf("sanitizeHTML: %v", err)
	}
	if err := validatePageContent(typ, sanitized); err != nil {
		t.Fatalf("validatePageContent(%s): %v", typ, err)
	}
	sum := sha256.Sum256(sanitized)
	hash := hex.EncodeToString(sum[:])
	id := siteName + "-" + string(typ) + "-" + hash[:12]
	file := id + fixtureFileExt
	if err := os.WriteFile(filepath.Join(dir, file), sanitized, 0o644); err != nil {
		t.Fatal(err)
	}
	rawURL := canonicalFixtureURL(typ)
	src := SourceRecord{
		Site:       siteName,
		PageType:   string(typ),
		URL:        rawURL,
		FinalURL:   rawURL,
		FetchedAt:  fetchedAt.UTC(),
		HTTPStatus: 200,
	}
	return FixtureRecord{
		ID:          id,
		File:        file,
		Site:        siteName,
		PageType:    string(typ),
		SourceURL:   rawURL,
		FinalURL:    rawURL,
		FetchedAt:   fetchedAt.UTC(),
		SHA256:      hash,
		Bytes:       len(sanitized),
		ContentType: "text/html; charset=UTF-8",
		HTTPStatus:  200,
		Redactions:  summary.Redactions,
		Sources:     []SourceRecord{src},
	}
}

func TestStoreDedupSourceTimeAndValidate(t *testing.T) {
	dir := t.TempDir()
	site, err := defaultSite(siteExHentai)
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := cookieSecretValues(testCookie)
	if err != nil {
		t.Fatal(err)
	}
	secrets = append(secrets, "TestAccount")
	sanitized, summary, err := sanitizeHTML([]byte(sampleMyTagsHTML()), secrets)
	if err != nil {
		t.Fatalf("sanitizeHTML: %v", err)
	}
	if bytes.Contains(sanitized, []byte("TestAccount")) || bytes.Contains(sanitized, []byte("testapikey0123456789")) {
		t.Fatal("fixture content was not sanitized")
	}
	sourceURL, _ := url.Parse("https://exhentai.org/mytags")
	firstTime := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	secondTime := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	fp := &fetchedPage{
		sanitized:   sanitized,
		summary:     summary,
		status:      200,
		contentType: "text/html; charset=UTF-8",
		finalURL:    sourceURL,
		sourceURL:   sourceURL,
		fetchedAt:   firstTime,
	}
	store, err := openFixtureStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := store.storeFixture(fp, site, pageMyTags, secrets)
	if err != nil {
		t.Fatalf("storeFixture: %v", err)
	}
	if outcome.Duplicate {
		t.Fatal("first store marked duplicate")
	}
	rec := outcome.Record
	if rec.Site != siteExHentai || rec.PageType != string(pageMyTags) || rec.FetchedAt != firstTime {
		t.Errorf("record metadata = %+v", rec)
	}
	if rec.Redactions != summary.Redactions || rec.Redactions == 0 {
		t.Errorf("Redactions = %d, want %d", rec.Redactions, summary.Redactions)
	}
	if len(rec.Sources) != 1 || rec.Sources[0].FetchedAt != firstTime {
		t.Errorf("sources = %+v", rec.Sources)
	}
	fileData, err := os.ReadFile(filepath.Join(dir, rec.File))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fileData, sanitized) {
		t.Error("stored fixture does not match sanitized bytes")
	}
	if bytes.Contains(fileData, []byte("987654")) || bytes.Contains(fileData, []byte("TestAccount")) {
		t.Error("stored fixture contains raw secret")
	}
	manifestData, err := os.ReadFile(filepath.Join(dir, manifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(manifestData, []byte("987654")) || bytes.Contains(manifestData, []byte("TestAccount")) {
		t.Error("manifest contains raw secret")
	}

	fp.fetchedAt = secondTime
	outcome2, err := store.storeFixture(fp, site, pageMyTags, secrets)
	if err != nil {
		t.Fatalf("second storeFixture: %v", err)
	}
	if !outcome2.Duplicate || outcome2.Record.ID != rec.ID || outcome2.Record.File != rec.File {
		t.Errorf("second store = %+v, want duplicate of %s", outcome2, rec.ID)
	}
	if len(outcome2.Record.Sources) != 2 || outcome2.Record.Sources[1].FetchedAt != secondTime {
		t.Errorf("sources after duplicate = %+v", outcome2.Record.Sources)
	}
	if outcome2.Record.FetchedAt != firstTime {
		t.Errorf("primary FetchedAt = %v, want first collection time %v", outcome2.Record.FetchedAt, firstTime)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	htmlCount := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), fixtureFileExt) {
			htmlCount++
		}
	}
	if htmlCount != 1 {
		t.Errorf("html fixture count = %d, want 1 (deduplicated)", htmlCount)
	}

	report, err := validateFixtureDirectory(dir)
	if err != nil {
		t.Fatalf("validateFixtureDirectory: %v", err)
	}
	if len(report.Issues) != 0 || report.Fixtures != 1 {
		t.Errorf("validation report = %+v, want 1 fixture and no issues", report)
	}

	var human bytes.Buffer
	if err := listFixtures(dir, false, &human); err != nil {
		t.Fatalf("listFixtures human: %v", err)
	}
	if !strings.Contains(human.String(), rec.ID) || !strings.Contains(human.String(), "my-tags") {
		t.Errorf("list output = %q", human.String())
	}
	var js bytes.Buffer
	if err := listFixtures(dir, true, &js); err != nil {
		t.Fatalf("listFixtures json: %v", err)
	}
	var listed Manifest
	if err := json.Unmarshal(js.Bytes(), &listed); err != nil {
		t.Fatalf("list JSON invalid: %v", err)
	}
	if len(listed.Fixtures) != 1 || listed.Fixtures[0].ID != rec.ID {
		t.Errorf("JSON list = %+v", listed)
	}
}

func TestValidateFixtureDirectoryCoversAllTypes(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Add(-30 * time.Minute)
	var records []FixtureRecord
	for _, typ := range allPageTypes {
		rec := buildValidFixtureRecord(t, dir, siteExHentai, typ, "", now)
		records = append(records, rec)
	}
	writeManifestFile(t, dir, records...)
	report, err := validateFixtureDirectory(dir)
	if err != nil {
		t.Fatalf("validateFixtureDirectory: %v", err)
	}
	if len(report.Issues) != 0 {
		t.Fatalf("issues = %v", report.Issues)
	}
	if report.Fixtures != len(allPageTypes) {
		t.Errorf("Fixtures = %d, want %d", report.Fixtures, len(allPageTypes))
	}
}

func TestValidateFixtureDirectoryDetectsCorruption(t *testing.T) {
	setup := func(t *testing.T) (string, FixtureRecord) {
		t.Helper()
		dir := t.TempDir()
		rec := buildValidFixtureRecord(t, dir, siteExHentai, pageMyTags, "", time.Now().UTC().Add(-time.Hour).Truncate(time.Second))
		writeManifestFile(t, dir, rec)
		return dir, rec
	}

	t.Run("tampered fixture", func(t *testing.T) {
		dir, rec := setup(t)
		path := filepath.Join(dir, rec.File)
		data, _ := os.ReadFile(path)
		data = append(data, '\n')
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		report, err := validateFixtureDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(report.Issues, "\n")
		if !strings.Contains(joined, "sha256 mismatch") || !strings.Contains(joined, "byte size") {
			t.Errorf("issues = %s", joined)
		}
	})

	t.Run("leaking and wrong page content", func(t *testing.T) {
		dir, rec := setup(t)
		bad := []byte(`<html><body>leak user@example.org <script>var apikey = "real-secret-value";</script></body></html>`)
		if err := os.WriteFile(filepath.Join(dir, rec.File), bad, 0o644); err != nil {
			t.Fatal(err)
		}
		report, err := validateFixtureDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(report.Issues, "\n")
		if !strings.Contains(joined, "page feature validation failed") {
			t.Errorf("missing page validation issue: %s", joined)
		}
		if !strings.Contains(joined, "sanitization validation failed") {
			t.Errorf("missing sanitization issue: %s", joined)
		}
	})

	t.Run("missing fixture", func(t *testing.T) {
		dir, rec := setup(t)
		if err := os.Remove(filepath.Join(dir, rec.File)); err != nil {
			t.Fatal(err)
		}
		report, err := validateFixtureDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(report.Issues, "\n"), "cannot stat fixture") {
			t.Errorf("issues = %v", report.Issues)
		}
	})

	t.Run("orphan fixture file", func(t *testing.T) {
		dir, _ := setup(t)
		if err := os.WriteFile(filepath.Join(dir, "orphan.html"), []byte("<html></html>"), 0o644); err != nil {
			t.Fatal(err)
		}
		report, err := validateFixtureDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(report.Issues, "\n"), "orphan fixture file") {
			t.Errorf("issues = %v", report.Issues)
		}
	})

	t.Run("unknown manifest field", func(t *testing.T) {
		dir, rec := setup(t)
		data, _ := json.Marshal(rec)
		raw := `{"version":1,"fixtures":[` + string(data) + `],"cookie":"nope"}`
		if err := os.WriteFile(filepath.Join(dir, manifestFileName), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := validateFixtureDirectory(dir); err == nil || !strings.Contains(err.Error(), "unknown field") {
			t.Fatalf("err = %v, want unknown field rejection", err)
		}
	})

	t.Run("manifest email leak", func(t *testing.T) {
		dir, rec := setup(t)
		rec.SourceURL = "https://exhentai.org/mytags?contact=user@example.org"
		rec.Sources[0].URL = rec.SourceURL
		writeManifestFile(t, dir, rec)
		if _, err := validateFixtureDirectory(dir); err == nil || !strings.Contains(err.Error(), "email") {
			t.Fatalf("err = %v, want email rejection", err)
		}
	})

	t.Run("unredacted sensitive source parameter", func(t *testing.T) {
		dir, rec := setup(t)
		rec.SourceURL = "https://exhentai.org/mytags?apikey=still-secret"
		rec.Sources[0].URL = rec.SourceURL
		writeManifestFile(t, dir, rec)
		report, err := validateFixtureDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(report.Issues, "\n"), "unredacted sensitive parameter") {
			t.Errorf("issues = %v", report.Issues)
		}
	})

	t.Run("missing timestamp", func(t *testing.T) {
		dir, rec := setup(t)
		rec.FetchedAt = time.Time{}
		if err := os.WriteFile(filepath.Join(dir, manifestFileName), mustJSON(t, Manifest{Version: 1, Fixtures: []FixtureRecord{rec}}), 0o644); err != nil {
			t.Fatal(err)
		}
		report, err := validateFixtureDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(report.Issues, "\n"), "missing fetched_at") {
			t.Errorf("issues = %v", report.Issues)
		}
	})

	t.Run("duplicate content hash", func(t *testing.T) {
		dir, rec := setup(t)
		data, err := os.ReadFile(filepath.Join(dir, rec.File))
		if err != nil {
			t.Fatal(err)
		}
		second := rec
		second.ID = rec.ID + "-copy"
		second.File = second.ID + fixtureFileExt
		if err := os.WriteFile(filepath.Join(dir, second.File), data, 0o644); err != nil {
			t.Fatal(err)
		}
		writeManifestFile(t, dir, rec, second)
		report, err := validateFixtureDirectory(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(report.Issues, "\n"), "duplicate fixture content hash") {
			t.Errorf("issues = %v", report.Issues)
		}
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

func TestValidateFixtureDirectoryMissingManifest(t *testing.T) {
	if _, err := validateFixtureDirectory(t.TempDir()); err == nil {
		t.Fatal("missing manifest should error")
	}
	if _, found, err := loadManifest(t.TempDir()); err != nil || found {
		t.Fatalf("loadManifest missing should be empty, got %v", err)
	}
	if err := listFixtures(t.TempDir(), false, &bytes.Buffer{}); err == nil {
		t.Fatal("list without manifest should error")
	}
}
