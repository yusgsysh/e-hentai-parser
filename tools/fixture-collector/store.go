package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	manifestFileName = "manifest.json"
	manifestVersion  = 1
	fixtureFileExt   = ".html"
)

type SourceRecord struct {
	Site       string    `json:"site"`
	PageType   string    `json:"page_type"`
	URL        string    `json:"url"`
	FinalURL   string    `json:"final_url"`
	FetchedAt  time.Time `json:"fetched_at"`
	HTTPStatus int       `json:"http_status"`
}

type FixtureRecord struct {
	ID          string         `json:"id"`
	File        string         `json:"file"`
	Site        string         `json:"site"`
	PageType    string         `json:"page_type"`
	SourceURL   string         `json:"source_url"`
	FinalURL    string         `json:"final_url"`
	FetchedAt   time.Time      `json:"fetched_at"`
	SHA256      string         `json:"sha256"`
	Bytes       int            `json:"bytes"`
	ContentType string         `json:"content_type"`
	HTTPStatus  int            `json:"http_status"`
	Redactions  int            `json:"redactions"`
	Sources     []SourceRecord `json:"sources"`
}

type Manifest struct {
	Version  int             `json:"version"`
	Fixtures []FixtureRecord `json:"fixtures"`
}

func decodeStrictJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func loadManifest(dir string) (Manifest, bool, error) {
	var m Manifest
	path := filepath.Join(dir, manifestFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Manifest{Version: manifestVersion, Fixtures: []FixtureRecord{}}, false, nil
		}
		return m, false, fmt.Errorf("read manifest: %w", err)
	}
	if err := decodeStrictJSON(data, &m); err != nil {
		return m, false, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	if m.Version != manifestVersion {
		return m, false, fmt.Errorf("unsupported manifest version %d (want %d)", m.Version, manifestVersion)
	}
	if m.Fixtures == nil {
		m.Fixtures = []FixtureRecord{}
	}
	return m, true, nil
}

func writeFileAtomic(dir, finalPath string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(dir, ".fixture-collector-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return err
	}
	if err := os.Rename(tmpName, finalPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

type fixtureStore struct {
	dir      string
	mu       sync.Mutex
	manifest Manifest
}

func openFixtureStore(dir string) (*fixtureStore, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("fixture directory is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create fixture directory: %w", err)
	}
	m, _, err := loadManifest(dir)
	if err != nil {
		return nil, err
	}
	return &fixtureStore{dir: dir, manifest: m}, nil
}

func (s *fixtureStore) saveManifestLocked() error {
	sort.Slice(s.manifest.Fixtures, func(i, j int) bool {
		return s.manifest.Fixtures[i].ID < s.manifest.Fixtures[j].ID
	})
	data, err := json.MarshalIndent(s.manifest, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(s.dir, filepath.Join(s.dir, manifestFileName), data, 0o644)
}

type storeOutcome struct {
	Record    FixtureRecord
	Duplicate bool
}

// storeFixture writes only sanitized bytes. It deduplicates fixtures by the
// SHA-256 of their sanitized content and records every source collection time
// in the manifest. If the sanitized bytes are identical to an existing
// fixture, no second file is created.
func (s *fixtureStore) storeFixture(fp *fetchedPage, site SiteInfo, typ PageType, secrets []string) (storeOutcome, error) {
	if fp == nil {
		return storeOutcome{}, errors.New("no fetched page")
	}
	sourceURL, err := sanitizeStoredURL(fp.sourceURL.String(), secrets)
	if err != nil {
		return storeOutcome{}, err
	}
	finalURL, err := sanitizeStoredURL(fp.finalURL.String(), secrets)
	if err != nil {
		return storeOutcome{}, err
	}
	if err := validateStoredURL(sourceURL); err != nil {
		return storeOutcome{}, fmt.Errorf("source URL: %w", err)
	}
	if err := validateStoredURL(finalURL); err != nil {
		return storeOutcome{}, fmt.Errorf("final URL: %w", err)
	}
	sum := sha256.Sum256(fp.sanitized)
	hash := hex.EncodeToString(sum[:])
	source := SourceRecord{
		Site:       site.Name,
		PageType:   string(typ),
		URL:        sourceURL,
		FinalURL:   finalURL,
		FetchedAt:  fp.fetchedAt.UTC(),
		HTTPStatus: fp.status,
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.manifest.Fixtures {
		rec := &s.manifest.Fixtures[i]
		if rec.SHA256 != hash {
			continue
		}
		path := filepath.Join(s.dir, rec.File)
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
			return storeOutcome{}, fmt.Errorf("manifest references missing or non-regular fixture %s", rec.File)
		}
		rec.Sources = append(rec.Sources, source)
		if err := s.saveManifestLocked(); err != nil {
			return storeOutcome{}, fmt.Errorf("update manifest: %w", err)
		}
		return storeOutcome{Record: *rec, Duplicate: true}, nil
	}

	id := fmt.Sprintf("%s-%s-%s", site.Name, typ, hash[:12])
	file := id + fixtureFileExt
	for _, rec := range s.manifest.Fixtures {
		if rec.ID == id || rec.File == file {
			return storeOutcome{}, fmt.Errorf("fixture id collision for %s with a different content hash", id)
		}
	}
	path := filepath.Join(s.dir, file)
	if _, err := os.Lstat(path); err == nil {
		return storeOutcome{}, fmt.Errorf("fixture file %s already exists without a matching manifest entry", file)
	} else if !errors.Is(err, os.ErrNotExist) {
		return storeOutcome{}, fmt.Errorf("stat fixture file %s: %w", file, err)
	}
	if err := writeFileAtomic(s.dir, path, fp.sanitized, 0o644); err != nil {
		return storeOutcome{}, fmt.Errorf("write fixture %s: %w", file, err)
	}
	record := FixtureRecord{
		ID:          id,
		File:        file,
		Site:        site.Name,
		PageType:    string(typ),
		SourceURL:   sourceURL,
		FinalURL:    finalURL,
		FetchedAt:   fp.fetchedAt.UTC(),
		SHA256:      hash,
		Bytes:       len(fp.sanitized),
		ContentType: fp.contentType,
		HTTPStatus:  fp.status,
		Redactions:  fp.summary.Redactions,
		Sources:     []SourceRecord{source},
	}
	s.manifest.Fixtures = append(s.manifest.Fixtures, record)
	if err := s.saveManifestLocked(); err != nil {
		_ = os.Remove(path)
		return storeOutcome{}, fmt.Errorf("write manifest: %w", err)
	}
	return storeOutcome{Record: record}, nil
}

var validFixtureIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func parseStoredSiteAndType(rec FixtureRecord) (SiteInfo, PageType, error) {
	site, err := defaultSite(rec.Site)
	if err != nil {
		return SiteInfo{}, "", err
	}
	typ, err := parsePageType(rec.PageType)
	if err != nil {
		return SiteInfo{}, "", err
	}
	if string(typ) != rec.PageType {
		return SiteInfo{}, "", fmt.Errorf("page_type %q is not canonical (want %q)", rec.PageType, typ)
	}
	if site.Name != rec.Site {
		return SiteInfo{}, "", fmt.Errorf("site %q is not canonical", rec.Site)
	}
	return site, typ, nil
}

func validateStoredPageURL(site SiteInfo, typ PageType, raw, label string) error {
	if err := validateStoredURL(raw); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	if emailScanRe.MatchString(raw) {
		return fmt.Errorf("%s contains an email-like value", label)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s: invalid URL: %w", label, err)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("%s: stored URLs must use https", label)
	}
	if _, err := ValidatePageURL(site, typ, raw); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	return nil
}

type validationReport struct {
	Fixtures int
	Issues   []string
}

// validateFixtureDirectory validates an existing fixture directory entirely
// offline: manifest schema, deduplication invariant, metadata/URL safety,
// hashes, page-type features and sanitization leak rules.
func validateFixtureDirectory(dir string) (validationReport, error) {
	var report validationReport
	manifestPath := filepath.Join(dir, manifestFileName)
	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return report, fmt.Errorf("manifest not found in %s", dir)
		}
		return report, fmt.Errorf("read manifest: %w", err)
	}
	if emailScanRe.Match(rawManifest) {
		return report, errors.New("manifest contains an email-like value")
	}
	var manifest Manifest
	if err := decodeStrictJSON(rawManifest, &manifest); err != nil {
		return report, fmt.Errorf("parse manifest: %w", err)
	}
	if manifest.Version != manifestVersion {
		return report, fmt.Errorf("unsupported manifest version %d (want %d)", manifest.Version, manifestVersion)
	}
	report.Fixtures = len(manifest.Fixtures)

	seenID := map[string]bool{}
	seenFile := map[string]bool{}
	seenHash := map[string]bool{}
	now := time.Now().UTC()

	addIssue := func(rec FixtureRecord, format string, args ...any) {
		prefix := rec.File
		if prefix == "" {
			prefix = rec.ID
		}
		if prefix == "" {
			prefix = "(record)"
		}
		report.Issues = append(report.Issues, fmt.Sprintf("%s: %s", prefix, fmt.Sprintf(format, args...)))
	}

	for _, rec := range manifest.Fixtures {
		if rec.ID == "" || !validFixtureIDRe.MatchString(rec.ID) {
			addIssue(rec, "invalid fixture id %q", rec.ID)
			continue
		}
		if seenID[rec.ID] {
			addIssue(rec, "duplicate fixture id %q", rec.ID)
		}
		seenID[rec.ID] = true
		if rec.File != rec.ID+fixtureFileExt {
			addIssue(rec, "file %q does not match id %q", rec.File, rec.ID)
			continue
		}
		if seenFile[rec.File] {
			addIssue(rec, "duplicate fixture file %q", rec.File)
		}
		seenFile[rec.File] = true

		site, typ, err := parseStoredSiteAndType(rec)
		if err != nil {
			addIssue(rec, "%v", err)
			continue
		}
		if rec.HTTPStatus != 200 {
			addIssue(rec, "unexpected stored HTTP status %d (want 200)", rec.HTTPStatus)
		}
		if rec.FetchedAt.IsZero() {
			addIssue(rec, "missing fetched_at timestamp")
		} else if rec.FetchedAt.After(now.Add(24 * time.Hour)) {
			addIssue(rec, "fetched_at is in the future")
		}
		if len(rec.SHA256) != 64 {
			addIssue(rec, "invalid sha256 length")
		} else if _, err := hex.DecodeString(rec.SHA256); err != nil || strings.ToLower(rec.SHA256) != rec.SHA256 {
			addIssue(rec, "invalid sha256 value")
		}
		if seenHash[rec.SHA256] {
			addIssue(rec, "duplicate fixture content hash %s (dedup invariant violated)", rec.SHA256)
		}
		seenHash[rec.SHA256] = true
		if rec.Bytes <= 0 {
			addIssue(rec, "invalid fixture byte size %d", rec.Bytes)
		}
		if rec.Redactions < 0 {
			addIssue(rec, "invalid redaction count %d", rec.Redactions)
		}
		mediaType, _, err := mime.ParseMediaType(rec.ContentType)
		if err != nil || (mediaType != "text/html" && mediaType != "application/xhtml+xml") {
			addIssue(rec, "invalid content_type %q", rec.ContentType)
		}
		if err := validateStoredPageURL(site, typ, rec.SourceURL, "source_url"); err != nil {
			addIssue(rec, "%v", err)
		}
		if err := validateStoredPageURL(site, typ, rec.FinalURL, "final_url"); err != nil {
			addIssue(rec, "%v", err)
		}
		if len(rec.Sources) == 0 {
			addIssue(rec, "missing source collection records")
		} else {
			if rec.Sources[0].URL != rec.SourceURL || rec.Sources[0].FinalURL != rec.FinalURL {
				addIssue(rec, "first source record does not match primary source_url/final_url")
			}
			for si, src := range rec.Sources {
				if src.Site != rec.Site {
					addIssue(rec, "sources[%d]: site %q does not match %q", si, src.Site, rec.Site)
				}
				if src.PageType != rec.PageType {
					addIssue(rec, "sources[%d]: page_type %q does not match %q", si, src.PageType, rec.PageType)
				}
				if src.HTTPStatus != 200 {
					addIssue(rec, "sources[%d]: unexpected HTTP status %d", si, src.HTTPStatus)
				}
				if src.FetchedAt.IsZero() {
					addIssue(rec, "sources[%d]: missing fetched_at", si)
				} else if src.FetchedAt.After(now.Add(24 * time.Hour)) {
					addIssue(rec, "sources[%d]: fetched_at is in the future", si)
				}
				if err := validateStoredPageURL(site, typ, src.URL, fmt.Sprintf("sources[%d].url", si)); err != nil {
					addIssue(rec, "%v", err)
				}
				if err := validateStoredPageURL(site, typ, src.FinalURL, fmt.Sprintf("sources[%d].final_url", si)); err != nil {
					addIssue(rec, "%v", err)
				}
			}
		}

		path := filepath.Join(dir, rec.File)
		info, err := os.Lstat(path)
		if err != nil {
			addIssue(rec, "cannot stat fixture: %v", err)
			continue
		}
		if !info.Mode().IsRegular() {
			addIssue(rec, "fixture is not a regular file")
			continue
		}
		if info.Size() > 50<<20 {
			addIssue(rec, "fixture is too large to validate (%d bytes)", info.Size())
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			addIssue(rec, "cannot read fixture: %v", err)
			continue
		}
		if len(data) != rec.Bytes {
			addIssue(rec, "recorded byte size %d does not match file size %d", rec.Bytes, len(data))
		}
		sum := sha256.Sum256(data)
		hash := hex.EncodeToString(sum[:])
		if hash != rec.SHA256 {
			addIssue(rec, "sha256 mismatch (record %s, file %s)", rec.SHA256, hash)
		}
		if err := validatePageContent(typ, data); err != nil {
			addIssue(rec, "page feature validation failed: %v", err)
		}
		if err := scanSanitized(data); err != nil {
			addIssue(rec, "sanitization validation failed: %v", err)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return report, fmt.Errorf("read fixture directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == manifestFileName || !strings.HasSuffix(name, fixtureFileExt) {
			continue
		}
		if !seenFile[name] {
			report.Issues = append(report.Issues, fmt.Sprintf("%s: orphan fixture file is not listed in manifest.json", name))
		}
	}
	return report, nil
}

func listFixtures(dir string, asJSON bool, w io.Writer) error {
	manifest, found, err := loadManifest(dir)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("manifest not found in %s", dir)
	}
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(manifest)
	}
	if len(manifest.Fixtures) == 0 {
		_, err := fmt.Fprintln(w, "No fixtures.")
		return err
	}
	recs := append([]FixtureRecord(nil), manifest.Fixtures...)
	sort.Slice(recs, func(i, j int) bool { return recs[i].ID < recs[j].ID })
	fmt.Fprintf(w, "%-44s %-8s %-14s %-20s %9s %s\n", "ID", "SITE", "TYPE", "FETCHED_AT", "BYTES", "FILE")
	for _, rec := range recs {
		fmt.Fprintf(w, "%-44s %-8s %-14s %-20s %9d %s\n",
			rec.ID, rec.Site, rec.PageType, rec.FetchedAt.UTC().Format(time.RFC3339), rec.Bytes, rec.File)
	}
	return nil
}
