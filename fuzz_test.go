package ehentai

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

var fuzzSeeds = [][]byte{
	[]byte(""),
	[]byte("<"),
	[]byte("<html>"),
	[]byte("<html><head></head><body></body></html>"),
	[]byte(`<html><body><div id="gn">x</div><div id="gdd"><table><tr><td class="gdt2">1 page</td></tr></table></div>`),
	[]byte(`<html><body><div class="gpc">Showing 1 - 20 of 506 images</div><div id="gdt"><a href="/s/a/1-1"><div><div style="width:200px;height:282px;background:url(x) -0px 0"></div></div></a></div></body></html>`),
	[]byte(`<html><body><div class="ido"><div></div><div><div class="searchtext"><p>Found 1 results</p></div><table class="itg gltc"><tr><td class="gl3c"><a href="https://exhentai.org/g/1/tok/"><div class="glink">t</div></a></td></tr></table></div></div></body></html>`),
	[]byte(`<html><body><table class="itg gltm"><tr><td class="gl3m"><a href="/g/1/t/">t</a></td></tr></table></body></html>`),
	[]byte(`<html><body><table class="itg glte"><tr><td class="gl1e"><img src="x"></td><td class="gl2e"><div class="gl3e"><div class="cn">c</div></div><div class="gl4e"><div class="glink">t</div></div></td></tr></table></body></html>`),
	[]byte(`<html><body><img id="img" src="x"><a id="loadfail" onclick="return nl('A-1')">r</a>`),
	[]byte(`<html><body><div id="torrentinfo"><form><div><input name="gtid" value="1"><table><tr><td><span>Size:</span> 1 MB</td></tr></table></div></form></div>`),
	[]byte(`<html><body><table id="ett"><tr><td>Posted</td><td>2020</td></tr></table><div id="etd">c</div></body>`),
	[]byte(`<html><body><form id="usertag_form"><div id="usertag_1"><div id="tagpreview_1" title="a:b"></div></div></form><script>var apiuid = 1; var apikey = "ab";</script>`),
	[]byte(`<div><span><b><!-- unclosed <a href="`),
	[]byte(`<script>var nexturl="?next=1";var prevurl="?prev=2";var rangemin=99;`),
	[]byte(strings.Repeat("<div>", 2000) + strings.Repeat("</div>", 1990)),
	[]byte(strings.Repeat("a", 10000)),
	[]byte("not html at all \x00\xff"),
}

func TestTruncatedRealFixtures(t *testing.T) {
	m := loadFixtureManifest(t)
	for _, rec := range m.Fixtures {
		data, err := os.ReadFile(filepath.Join("testdata", "fixtures", rec.File))
		if err != nil {
			if os.IsNotExist(err) {
				t.Skip("real HTML fixtures are not present (run tools/fixture-collector to generate them locally)")
			}
			t.Fatalf("read %s: %v", rec.File, err)
		}
		cuts := []int{0, 1, 2, len(data) / 8, len(data) / 4, len(data) / 2, len(data) * 3 / 4, len(data) - 1, len(data)}
		for _, n := range cuts {
			if n < 0 || n > len(data) {
				continue
			}
			chunk := data[:n]
			func() {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("%s truncated at %d panicked: %v", rec.File, n, r)
					}
				}()
				_, _ = ParseGalleryDetail(rec.SourceURL, chunk)
				_, _, _, _ = ParseGalleryDocumentWithError(chunk)
				_, _ = ParseListPageWithError(chunk, true)
				_, _ = ParseListPageWithError(chunk, false)
				_, _, _, _ = ParsePageImageWithError(chunk)
				_, _ = ParseGalleryTorrentsWithError(chunk)
				_, _ = ParseGalleryTorrentInfoWithError(chunk)
				_, _ = ParseMyTags(chunk)
			}()
		}
	}
}

func FuzzHTMLScanner(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if !utf8.Valid(data) {
			// The tokenizer accepts arbitrary bytes; keep them all.
		}
		s := newTestScanner(data)
		steps := 0
		for s.Next() {
			steps++
			if steps > len(data)+1000 {
				t.Fatal("scanner did not terminate")
			}
			tok := s.Token()
			_ = tok.ClassHas("x")
			_ = s.InTag("div")
			_ = s.InID("gn")
			_ = s.InClass("x")
			_ = s.ParentIs("div")
			_ = s.Depth()
		}
		_ = s.Err()
	})
}

func FuzzParseGalleryDetail(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		detail, class := ParseGalleryDetail("https://exhentai.org/g/1/tok/", data)
		_ = detail
		_ = class
	})
}

func FuzzParseGalleryDocument(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _, _, _ = ParseGalleryDocumentWithError(data)
	})
}

func FuzzParseListPage(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed, true)
		f.Add(seed, false)
	}
	f.Fuzz(func(t *testing.T, data []byte, search bool) {
		_, _ = ParseListPageWithError(data, search)
	})
}

func FuzzParsePageImage(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _, _, _ = ParsePageImageWithError(data)
	})
}

func FuzzParseGalleryTorrents(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ParseGalleryTorrentsWithError(data)
		_, _ = ParseGalleryTorrentInfoWithError(data)
	})
}

func FuzzParseMyTags(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		snap, err := ParseMyTags(data)
		if err == nil && snap == nil {
			t.Fatal("nil snapshot with nil error")
		}
	})
}

func FuzzParseGalleryURL(f *testing.F) {
	for _, raw := range []string{
		"https://exhentai.org/g/123456/abcdef1234/",
		"https://e-hentai.org/g/1/tok",
		"g/1/tok",
		"https://exhentai.org/g/1/tok/?p=1#frag",
		"://bad",
		"https://exhentai.org/g//tok/",
		strings.Repeat("/g", 1000),
	} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		domain, id, token := ParseGalleryURL(raw)
		_ = domain
		_ = id
		_ = token
		_ = ExtractNextURL([]byte(raw))
		if u, err := url.Parse(raw); err == nil {
			_, _, _ = parseGalleryPath(u)
			_ = validateGalleryQuery(u)
		}
	})
}

func FuzzPageURLGalleryID(f *testing.F) {
	for _, raw := range []string{
		"https://exhentai.org/s/aaa/123-38",
		"https://exhentai.org/s/bbb/999999-1",
		"https://exhentai.org/g/123/tok/",
		"",
		"://bad",
		"/s/a/1-2-3",
	} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		_, _ = PageURLGalleryID(raw)
		_ = BuildNlFallbackURL(raw, "return nl('abc')")
	})
}

func FuzzBuildSearchQuery(f *testing.F) {
	f.Add("yuri", "doujinshi", "language:english", 3, 4, 5, true, true, true, true, true, true)
	f.Fuzz(func(t *testing.T, keyword, cats, tags string, minPages, maxPages, minRating int, hasTorrent, expunged, noLang, noUploader, noTag, unused bool) {
		var catList, tagList []string
		if cats != "" {
			catList = []string{cats}
		}
		if tags != "" {
			tagList = []string{tags}
		}
		opts := &SearchOptions{
			Keyword:               keyword,
			Categories:            catList,
			Tags:                  tagList,
			MinPages:              &minPages,
			MaxPages:              &maxPages,
			MinRating:             &minRating,
			HasTorrent:            hasTorrent,
			IncludeExpunged:       expunged,
			DisableLanguageFilter: noLang,
			DisableUploaderFilter: noUploader,
			DisableTagFilter:      noTag,
		}
		q := BuildSearchQuery(keyword, catList, opts)
		if q.Get("f_search") == "" && (keyword != "" || tags != "") {
			// Whitespace-only input may legitimately produce no search term.
			if strings.TrimSpace(keyword) != "" || strings.TrimSpace(tags) != "" {
				t.Fatalf("missing f_search for keyword=%q tags=%q", keyword, tags)
			}
		}
		// Encoded query must round-trip without panicking.
		_, _ = url.ParseQuery(q.Encode())
	})
}

func FuzzBuildNlFallbackURL(f *testing.F) {
	f.Add("https://exhentai.org/s/a/1-1", "return nl('A-1')")
	f.Add("https://exhentai.org/s/a/1-1?x=1", "return nl('A&B=1')")
	f.Fuzz(func(t *testing.T, pageURL, onclick string) {
		got := BuildNlFallbackURL(pageURL, onclick)
		if got != "" {
			if _, err := url.Parse(got); err != nil {
				t.Fatalf("built invalid URL %q: %v", got, err)
			}
		}
	})
}
