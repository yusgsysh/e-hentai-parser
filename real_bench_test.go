package ehentai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkRealFixtures measures every sanitized fixture collected with
// tools/fixture-collector using the same public parsers applications call.
func BenchmarkRealFixtures(b *testing.B) {
	raw, err := os.ReadFile(filepath.Join("testdata", "fixtures", "manifest.json"))
	if err != nil {
		if os.IsNotExist(err) {
			b.Skip("real HTML fixtures are not present (run tools/fixture-collector to generate them locally)")
		}
		b.Fatalf("read manifest: %v", err)
	}
	var m fixtureManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		b.Fatalf("parse manifest: %v", err)
	}
	for _, rec := range m.Fixtures {
		data, err := os.ReadFile(filepath.Join("testdata", "fixtures", rec.File))
		if err != nil {
			if os.IsNotExist(err) {
				b.Skip("real HTML fixtures are not present (run tools/fixture-collector to generate them locally)")
			}
			b.Fatalf("read fixture %s: %v", rec.File, err)
		}
		name := rec.Site + "/" + rec.PageType + "/" + strings.TrimSuffix(rec.File, ".html")
		if len(name) > 80 {
			name = rec.ID
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(data)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				switch rec.PageType {
				case "gallery-detail":
					d, class := ParseGalleryDetail(rec.SourceURL, data)
					if class != DetailOK || d.Title == "" || len(d.Tags) == 0 {
						b.Fatalf("detail parse failed: class=%d", class)
					}
				case "gallery-pages":
					total, urls, thumbs := ParseGalleryDocument(data)
					if total <= 0 || len(urls) == 0 || len(thumbs) != len(urls) {
						b.Fatalf("pages total=%d urls=%d thumbs=%d", total, len(urls), len(thumbs))
					}
				case "listing":
					results, err := ParseGalleryList(data)
					if err != nil || len(results) == 0 {
						b.Fatalf("listing: results=%d err=%v", len(results), err)
					}
				case "search":
					page := ParseListPage(data, true)
					if !page.ResultsFound || len(page.Results) == 0 {
						b.Fatalf("search: page=%+v", page)
					}
				case "image":
					img, onclick, ok := ParsePageImage(data)
					if !ok || img == "" || onclick == "" {
						b.Fatalf("image: ok=%v img=%q onclick=%q", ok, img, onclick)
					}
				case "torrents":
					torrents := ParseGalleryTorrents(data)
					if len(torrents) == 0 || torrents[0].Name == "" {
						b.Fatalf("torrents=%d", len(torrents))
					}
				case "my-tags":
					snap, err := ParseMyTags(data)
					if err != nil || len(snap.Tags) == 0 {
						b.Fatalf("my-tags: tags=%d err=%v", len(snap.Tags), err)
					}
				default:
					b.Fatalf("unknown page type %q", rec.PageType)
				}
			}
		})
	}
}
