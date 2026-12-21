package ehentai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/yusgsysh/e-hentai-parser"
)

// Example_standaloneParser shows using the parser layer without the SDK
// Client: fetch HTML bytes yourself and call the streaming parser.
func Example_standaloneParser() {
	page := []byte(`<html><body>
<div class="gpc">Showing 1 - 2 of 2 images</div>
<div id="gdt">
<a href="https://exhentai.org/s/tok1/1-1"><div style="width:100px;height:141px;background:transparent url(https://cdn.example/sprite.webp) -0px -0px no-repeat"></div></a>
<a href="https://exhentai.org/s/tok2/1-2"><div style="width:100px;height:141px;background:transparent url(https://cdn.example/sprite.webp) -100px -0px no-repeat"></div></a>
</div></body></html>`)
	total, pages, thumbs := ehentai.ParseGalleryDocument(page)
	fmt.Printf("total=%d pages=%d first=%s thumb=%dx%d@%d,%d\n",
		total, len(pages), pages[0], thumbs[0].Width, thumbs[0].Height, thumbs[0].X, thumbs[0].Y)
	// Output:
	// total=2 pages=2 first=https://exhentai.org/s/tok1/1-1 thumb=100x141@0,0
}

// ExampleBuildSearchQuery shows the query parameters used by the search page
// and by Client.Search.
func ExampleBuildSearchQuery() {
	q := ehentai.BuildSearchQuery("artist", []string{"doujinshi", "manga"}, &ehentai.SearchOptions{
		Tags:       []string{"female:yuri"},
		HasTorrent: true,
	})
	fmt.Println(q.Get("f_search"))
	fmt.Println(q.Get("f_cats"))
	fmt.Println(q.Get("f_sto"), q.Get("advsearch"))
	// Output:
	// artist tag:female:yuri
	// 1017
	// on 1
}

// ExampleNewClient_cookie shows configuring session cookies on a Client. In a
// real application read these values from your own configuration or
// environment before calling NewClient; the SDK core never reads environment
// variables itself.
func ExampleNewClient_cookie() {
	client, err := ehentai.NewClient(ehentai.Config{
		Site:   ehentai.SiteExHentai,
		Cookie: "ipb_member_id=example; ipb_pass_hash=example; igneous=example; sk=example",
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(client.Site(), client.BaseURL())
	// Output:
	// exhentai https://exhentai.org/
}

// ExampleClient_GetGallery shows the SDK fetching a page from an injected
// same-origin endpoint, parsing it, and reading structured data. The test
// server serves a small inline gallery document so the example runs offline
// without relying on external fixture files.
func ExampleClient_GetGallery() {
	const galleryPage = `<html><body>
<div id="gd1"><div style="background:url(https://cdn.example/cover.jpg)"></div></div>
<div id="gn">Example Gallery</div>
<div id="gdd"><table>
<tr><td class="gdt2">2024-01-02 03:04</td></tr>
<tr><td class="gdt2">123456</td></tr>
<tr><td class="gdt2">Visible</td></tr>
<tr><td class="gdt2">Japanese <span>TR</span></td></tr>
<tr><td class="gdt2">12.3 MB</td></tr>
<tr><td class="gdt2">88 pages</td></tr>
<tr><td class="gdt2">99 times</td></tr>
</table></div>
</body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		_, _ = w.Write([]byte(galleryPage))
	}))
	defer srv.Close()
	base, err := url.Parse(srv.URL)
	if err != nil {
		panic(err)
	}
	client, err := ehentai.NewClient(ehentai.Config{
		Site:            ehentai.SiteEHentai,
		BaseURL:         base,
		RequestInterval: -1,
		MaxRetries:      -1,
	})
	if err != nil {
		panic(err)
	}
	detail, err := client.GetGallery(context.Background(), "/g/123456/secret123/")
	if err != nil {
		panic(err)
	}
	fmt.Printf("gallery=%d title=%q pages=%d\n", detail.GalleryID, detail.Title, detail.Length)
	// Output:
	// gallery=123456 title="Example Gallery" pages=88
}
