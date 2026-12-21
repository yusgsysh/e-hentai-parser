package main

import (
	"strings"
	"testing"
)

func TestValidatePageURL(t *testing.T) {
	ehentai, err := defaultSite(siteEHentai)
	if err != nil {
		t.Fatal(err)
	}
	exhentai, err := defaultSite(siteExHentai)
	if err != nil {
		t.Fatal(err)
	}
	valid := []struct {
		site SiteInfo
		typ  PageType
		raw  string
	}{
		{exhentai, pageGalleryDetail, "https://exhentai.org/g/12345/tok1234567/"},
		{exhentai, pageGalleryPages, "https://exhentai.org/g/12345/tok1234567/?p=0"},
		{ehentai, pageListing, "https://e-hentai.org/"},
		{ehentai, pageListing, "https://e-hentai.org/?f_cats=1021"},
		{ehentai, pageListing, "https://e-hentai.org/tag/female:yuri"},
		{ehentai, pageSearch, "https://e-hentai.org/?f_search=language%3Aenglish"},
		{exhentai, pageImage, "https://exhentai.org/s/abc123/12345-1"},
		{exhentai, pageTorrents, "https://exhentai.org/gallerytorrents.php?gid=12345"},
		{exhentai, pageMyTags, "https://exhentai.org/mytags"},
		{exhentai, pageMyTags, "https://exhentai.org/mytags/"},
	}
	for _, tc := range valid {
		if _, err := ValidatePageURL(tc.site, tc.typ, tc.raw); err != nil {
			t.Errorf("ValidatePageURL(%s, %s) = %v, want valid", tc.typ, tc.raw, err)
		}
	}
	invalid := []struct {
		site SiteInfo
		typ  PageType
		raw  string
		want string
	}{
		{exhentai, pageGalleryDetail, "http://exhentai.org/g/1/tok/", "scheme"},
		{exhentai, pageGalleryDetail, "https://e-hentai.org/g/1/tok/", "host"},
		{exhentai, pageGalleryDetail, "https://evil.example/g/1/tok/", "host"},
		{exhentai, pageGalleryDetail, "https://user:pass@exhentai.org/g/1/tok/", "userinfo"},
		{exhentai, pageGalleryDetail, "https://exhentai.org/g/1/tok/#frag", "fragment"},
		{exhentai, pageGalleryDetail, "https://exhentai.org/g/1/tok/?foo=1", "query"},
		{exhentai, pageGalleryDetail, "https://exhentai.org/g/1/tok/?p=abc", "query"},
		{exhentai, pageGalleryDetail, "https://exhentai.org/", "look like"},
		{exhentai, pageListing, "https://exhentai.org/?f_search=x", "f_search"},
		{exhentai, pageListing, "https://exhentai.org/?ipb_member_id=1", "sensitive"},
		{ehentai, pageSearch, "https://e-hentai.org/", "f_search"},
		{ehentai, pageSearch, "https://e-hentai.org/g/1/tok/?f_search=x", "must be /"},
		{exhentai, pageImage, "https://exhentai.org/s/token/notpage", "look like"},
		{exhentai, pageImage, "https://exhentai.org/g/1/tok/", "look like"},
		{exhentai, pageTorrents, "https://exhentai.org/gallerytorrents.php", "gid"},
		{exhentai, pageTorrents, "https://exhentai.org/gallerytorrents.php?gid=0", "gid"},
		{exhentai, pageMyTags, "https://exhentai.org/mytags?apiuid=1", "sensitive"},
		{exhentai, pageMyTags, "https://exhentai.org/mytags?x=1", "must not contain query"},
		{exhentai, pageMyTags, "https://exhentai.org/other", "must be /mytags"},
	}
	for _, tc := range invalid {
		_, err := ValidatePageURL(tc.site, tc.typ, tc.raw)
		if err == nil {
			t.Errorf("ValidatePageURL(%s, %s) accepted invalid URL", tc.typ, tc.raw)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ValidatePageURL(%s, %s) error = %v, want substring %q", tc.typ, tc.raw, err, tc.want)
		}
	}
}

func TestValidatePageContent(t *testing.T) {
	for _, typ := range allPageTypes {
		t.Run(string(typ)+"/valid", func(t *testing.T) {
			html := sampleHTMLForType(typ)
			if err := validatePageContent(typ, []byte(html)); err != nil {
				t.Fatalf("validatePageContent valid %s: %v", typ, err)
			}
		})
	}

	t.Run("search no hits", func(t *testing.T) {
		if err := validatePageContent(pageSearch, []byte(sampleSearchNoHitsHTML())); err != nil {
			t.Fatalf("search no hits rejected: %v", err)
		}
	})

	t.Run("wrong page type", func(t *testing.T) {
		if err := validatePageContent(pageGalleryDetail, []byte(sampleListingHTML())); err == nil {
			t.Fatal("listing HTML accepted as gallery-detail")
		}
		if err := validatePageContent(pageListing, []byte(sampleGalleryDetailHTML())); err == nil {
			t.Fatal("gallery HTML accepted as listing")
		}
		if err := validatePageContent(pageSearch, []byte(sampleListingHTML())); err == nil {
			t.Fatal("plain listing accepted as search")
		}
	})

	errorPages := []struct {
		name string
		html string
		kind string
	}{
		{"sad panda skeleton", `<html><head></head><body></body></html>`, "auth"},
		{"sad panda text", `<html><body>sad panda</body></html>`, "auth"},
		{"ip banned", `<html><body>This IP address has been temporarily banned.</body></html>`, "banned"},
		{"login form", `<html><body><form><input type="password" name="pw"/></form></body></html>`, "auth"},
		{"not logged in text", `<html><body>You are not logged in.</body></html>`, "auth"},
		{"cloudflare challenge", `<html><head><title>Just a moment...</title></head><body></body></html>`, "challenge"},
		{"gallery removed", `<html><body>This gallery has been removed.</body></html>`, "error_page"},
		{"empty body", "   \n", "auth"},
		{"wrong marker", `<html><body><p>some unrelated page</p></body></html>`, "marker"},
	}
	for _, tc := range errorPages {
		t.Run(tc.name, func(t *testing.T) {
			err := validatePageContent(pageGalleryDetail, []byte(tc.html))
			if err == nil {
				t.Fatal("error page accepted")
			}
			if got := errorKind(err); got != tc.kind {
				t.Errorf("kind = %q, want %q (err: %v)", got, tc.kind, err)
			}
		})
	}
}
