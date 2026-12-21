package ehentai

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fixtureManifest struct {
	Version  int `json:"version"`
	Fixtures []struct {
		ID        string `json:"id"`
		File      string `json:"file"`
		Site      string `json:"site"`
		PageType  string `json:"page_type"`
		SourceURL string `json:"source_url"`
	} `json:"fixtures"`
}

func loadFixtureManifest(t *testing.T) fixtureManifest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "fixtures", "manifest.json"))
	if err != nil {
		if os.IsNotExist(err) {
			t.Skip("real HTML fixtures are not present (run tools/fixture-collector to generate them locally)")
		}
		t.Fatalf("read fixture manifest: %v", err)
	}
	var m fixtureManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("parse fixture manifest: %v", err)
	}
	if len(m.Fixtures) == 0 {
		t.Fatal("fixture manifest is empty")
	}
	return m
}

// loadFixturesByType returns sanitized real HTML fixtures collected with the
// existing fixture-collector tool, keyed by site and page type.
func loadFixturesByType(t *testing.T) map[string][]byte {
	t.Helper()
	m := loadFixtureManifest(t)
	out := make(map[string][]byte)
	for _, rec := range m.Fixtures {
		data, err := os.ReadFile(filepath.Join("testdata", "fixtures", rec.File))
		if err != nil {
			if os.IsNotExist(err) {
				t.Skip("real HTML fixtures are not present (run tools/fixture-collector to generate them locally)")
			}
			t.Fatalf("read fixture %s: %v", rec.File, err)
		}
		key := rec.Site + "/" + rec.PageType
		if _, exists := out[key]; !exists {
			out[key] = data
		}
	}
	return out
}

func TestRealFixturesExerciseEveryParser(t *testing.T) {
	m := loadFixtureManifest(t)
	seen := map[string]bool{}
	for _, rec := range m.Fixtures {
		seen[rec.Site+"/"+rec.PageType] = true
		data, err := os.ReadFile(filepath.Join("testdata", "fixtures", rec.File))
		if err != nil {
			t.Fatalf("read fixture %s: %v", rec.File, err)
		}
		name := rec.Site + "/" + rec.PageType
		t.Run(name, func(t *testing.T) {
			switch rec.PageType {
			case "gallery-detail":
				detail, class, err := ParseGalleryDetailWithError(rec.SourceURL, data)
				if err != nil {
					t.Fatalf("ParseGalleryDetailWithError: %v", err)
				}
				if class != DetailOK {
					t.Fatalf("class = %d, want DetailOK", class)
				}
				if detail.Title == "" || detail.GalleryID <= 0 || detail.Token == "" {
					t.Fatalf("identity missing: %+v", detail)
				}
				if detail.Length <= 0 || detail.Posted == "" || detail.Cat == "" {
					t.Fatalf("metadata missing: %+v", detail)
				}
				if len(detail.Tags) == 0 {
					t.Fatalf("tags missing: %+v", detail)
				}
			case "gallery-pages":
				total, urls, thumbs, err := ParseGalleryDocumentWithError(data)
				if err != nil {
					t.Fatalf("ParseGalleryDocumentWithError: %v", err)
				}
				if total <= 0 || len(urls) == 0 || len(thumbs) != len(urls) {
					t.Fatalf("pages total=%d urls=%d thumbs=%d", total, len(urls), len(thumbs))
				}
				for i, u := range urls {
					if !strings.Contains(u, "/s/") {
						t.Fatalf("url[%d] = %q", i, u)
					}
					if thumbs[i].SpriteURL == "" || thumbs[i].Width <= 0 || thumbs[i].Height <= 0 {
						t.Fatalf("thumb[%d] = %+v", i, thumbs[i])
					}
				}
			case "listing":
				results, err := ParseGalleryList(data)
				if err != nil {
					t.Fatalf("ParseGalleryList: %v", err)
				}
				if len(results) == 0 {
					t.Fatal("no listing results")
				}
				for i, r := range results {
					if r.GalleryID <= 0 || r.Token == "" || r.Title == "" || r.URL == "" {
						t.Fatalf("result[%d] = %+v", i, r)
					}
				}
			case "search":
				page, err := ParseListPageWithError(data, true)
				if err != nil {
					t.Fatalf("ParseListPageWithError: %v", err)
				}
				if !page.ResultsFound || len(page.Results) == 0 {
					t.Fatalf("search results found=%v len=%d", page.ResultsFound, len(page.Results))
				}
				if !page.SearchTotalOK || page.SearchTotal <= 0 {
					t.Fatalf("search total = %d ok=%v", page.SearchTotal, page.SearchTotalOK)
				}
			case "image":
				imgURL, onclick, ok, err := ParsePageImageWithError(data)
				if err != nil {
					t.Fatalf("ParsePageImageWithError: %v", err)
				}
				if !ok || imgURL == "" || onclick == "" {
					t.Fatalf("image ok=%v url=%q onclick=%q", ok, imgURL, onclick)
				}
				if fallback := BuildNlFallbackURL(rec.SourceURL, onclick); !strings.Contains(fallback, "nl=") {
					t.Fatalf("fallback = %q", fallback)
				}
			case "torrents":
				torrents, err := ParseGalleryTorrentsWithError(data)
				if err != nil {
					t.Fatalf("ParseGalleryTorrentsWithError: %v", err)
				}
				if len(torrents) == 0 {
					t.Fatal("no torrents parsed")
				}
				for i, tr := range torrents {
					if tr.GTID == "" || tr.Name == "" || tr.Size == "" || tr.Posted == "" {
						t.Fatalf("torrent[%d] = %+v", i, tr)
					}
					if !strings.Contains(tr.DownloadURL, "/torrent/") {
						t.Fatalf("torrent[%d] download url = %q", i, tr.DownloadURL)
					}
				}
			case "my-tags":
				snap, err := ParseMyTags(data)
				if err != nil {
					t.Fatalf("ParseMyTags: %v", err)
				}
				if snap.APIUID <= 0 || snap.APIKey == "" {
					t.Fatalf("credentials missing: uid=%d keylen=%d", snap.APIUID, len(snap.APIKey))
				}
				if len(snap.Tags) == 0 || snap.TagsetID <= 0 {
					t.Fatalf("tags=%d tagset=%d", len(snap.Tags), snap.TagsetID)
				}
				encoded, err := json.Marshal(snap)
				if err != nil {
					t.Fatalf("marshal snapshot: %v", err)
				}
				if bytes.Contains(encoded, []byte(snap.APIKey)) {
					t.Fatal("Marshal leaked APIKey")
				}
				if strings.Contains(string(encoded), "APIKey") || strings.Contains(string(encoded), "APIUID") {
					t.Fatalf("Marshal contains credential field names: %s", encoded)
				}
				if strings.Contains(snap.String(), snap.APIKey) || strings.Contains(snap.String(), "100001") {
					t.Fatalf("String leaked credentials: %s", snap.String())
				}
			default:
				t.Fatalf("unknown fixture page type %q", rec.PageType)
			}
		})
	}
	for _, want := range []string{
		"ehentai/gallery-detail", "ehentai/listing", "ehentai/search", "ehentai/gallery-pages", "ehentai/image",
		"exhentai/gallery-detail", "exhentai/listing", "exhentai/search", "exhentai/gallery-pages",
		"exhentai/image", "exhentai/torrents", "exhentai/my-tags",
	} {
		if !seen[want] {
			t.Errorf("missing real fixture %s", want)
		}
	}
}

func TestFixtureDeduplicationFields(t *testing.T) {
	fixtures := loadFixturesByType(t)
	search := fixtures["exhentai/search"]
	if !bytes.Contains(search, []byte("searchtext")) {
		t.Fatal("search fixture is missing searchtext marker")
	}
}
