package main

import (
	"net/url"
	"testing"
)

const (
	testCookie      = "ipb_member_id=987654; ipb_pass_hash=cookie-pass-hash-987654"
	testGalleryURL  = "https://exhentai.org/g/12345/tok1234567/"
	testImageURL    = "https://exhentai.org/s/pageToken/12345-1"
	testSearchQuery = "language:english"
)

func testSiteForURL(t *testing.T, name, raw string) SiteInfo {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return SiteInfo{Name: name, Host: u.Host, BaseURL: u}
}

func sampleGalleryDetailHTML() string {
	return `<!DOCTYPE html><html><body>
<div id="gd1"><div style="background:url(https://cdn.test/cover.jpg) 0px 0px no-repeat"></div></div>
<div id="gn">Test Gallery</div>
<div id="gj">テスト</div>
<div id="gdc"><div>Doujinshi</div></div>
<div id="gdn"><a href="https://exhentai.org/uploader/test">test</a></div>
<div id="gdd"><table><tbody>
<tr><td class="gdt1">Posted</td><td class="gdt2">2024-01-02 03:04</td></tr>
<tr><td class="gdt1">Parent</td><td class="gdt2">0</td></tr>
<tr><td class="gdt1">Visible</td><td class="gdt2">Yes</td></tr>
<tr><td class="gdt1">Language</td><td class="gdt2">Japanese <span>TR</span></td></tr>
<tr><td class="gdt1">File Size</td><td class="gdt2">12.3 MB</td></tr>
<tr><td class="gdt1">Length</td><td class="gdt2">24 pages</td></tr>
<tr><td class="gdt1">Favorited</td><td class="gdt2">10 times</td></tr>
</tbody></table></div>
<div id="rating_count">12</div><div id="rating_label">Average: 4.5</div>
<div id="taglist"><table><tbody><tr><td>language:</td><td><a href="/tag/english">english</a></td></tr></tbody></table></div>
</body></html>`
}

func sampleGalleryPagesHTML() string {
	return `<!DOCTYPE html><html><body>
<div class="gpc">Showing 1 - 1 of 24 images</div>
<div id="gdt" class="gt200">
<a href="/s/pageToken/12345-1"><div><div title="Page 1: 01.png" style="width:200px;height:282px;background:transparent url(https://cdn.test/1-0.webp) -0px 0 no-repeat"></div><div>Page 1</div></div></a>
</div>
</body></html>`
}

func sampleListingHTML() string {
	return `<!DOCTYPE html><html><body><div class="ido"><div></div><div>
<table class="itg gltc"><tbody>
<tr><th></th><th>Published</th><th>Title</th></tr>
<tr>
<td class="gl1c glcat"><div class="cn ct2">Doujinshi</div></td>
<td class="gl2c"><div class="glthumb"><img src="https://cdn.test/thumb.jpg" /></div><div><div>2024-01-01</div></div><div class="ir" style="background-position:-16px -1px"></div><div>24 pages</div></td>
<td class="gl3c glname"><a href="https://exhentai.org/g/12345/tok1234567/"><div class="glink">Gallery One</div></a></td>
<td class="gl4c glhide"><div><a href="/uploader/test">test</a></div></td>
</tr>
</tbody></table>
<div class="searchnav"><a id="dnext" href="https://exhentai.org/?next=12345">Next &gt;</a></div>
</div></div>
<script>var prevurl="https://exhentai.org/?prev=1";var nexturl="https://exhentai.org/?next=2";var mindate="2007-03-20";var maxdate="2026-10-01";var rangemin=74;var rangemax=80;var rangespan=2;</script>
</body></html>`
}

func sampleSearchHTML() string {
	return `<!DOCTYPE html><html><body><div class="ido"><div></div><div>
<div class="searchtext"><p>Found 1 results</p></div>
<table class="itg gltc"><tbody>
<tr><th></th><th>Published</th><th>Title</th></tr>
<tr>
<td class="gl1c glcat"><div class="cn">Manga</div></td>
<td class="gl2c"><div class="glthumb"><img src="https://cdn.test/s.jpg" /></div><div>2024-02-02</div><div>20 pages</div></td>
<td class="gl3c glname"><a href="https://exhentai.org/g/12345/tok1234567/"><div class="glink">Search Result</div></a></td>
<td class="gl4c"><div><a href="/uploader/su">su</a></div></td>
</tr>
</tbody></table>
<a id="unext" href="https://exhentai.org/?next=2">Next &gt;</a>
</div></div></body></html>`
}

func sampleSearchNoHitsHTML() string {
	return `<!DOCTYPE html><html><body><div class="ido"><div></div><div>
<div class="searchtext"><p>No unfiltered results found.</p></div>
</div></div></body></html>`
}

func sampleImageHTML() string {
	return `<!DOCTYPE html><html><body>
<div id="imgd"><img id="img" src="https://cdn.test/full.webp"/></div>
<a href="#" id="loadfail" onclick="return nl('SZF-123')">Reload</a>
</body></html>`
}

func sampleTorrentsHTML() string {
	return `<!DOCTYPE html><html><body><div id="torrentinfo"><form>
<div><input type="hidden" name="gtid" value="42" />
<table><tbody>
<tr><td><span>Posted:</span> 2024-01-01 00:00</td><td><span>Size:</span> 12 MiB</td><td><span>Seeds:</span> 3</td><td><span>Peers:</span> 1</td><td><span>Downloads:</span> 5</td></tr>
<tr><td><span>Uploader:</span> someone</td></tr>
<tr><td><a href="https://exhentai.org/torrent/42/test.torrent">Test.torrent</a></td></tr>
</tbody></table></div>
</form></div></body></html>`
}

func sampleMyTagsHTML() string {
	return `<!DOCTYPE html><html><body>
<div id="nb">Logged in as TestAccount</div>
<form id="tagset_form" action="" method="post">
<div><input type="text" name="tagset_name" id="tagset_name" value="Tagset" /></div>
<div><select onchange="change_tagset(this.value)"><option value="1" selected="selected">Tagset (1)</option></select></div>
</form>
<form id="usertag_form" action="" method="post">
<div id="usertag_100">
<div><a href="https://exhentai.org/tag/language:english"><div id="tagpreview_100" class="gt" title="language:english">english</div></a></div>
<div><label class="lc"><input type="checkbox" id="tagwatch_100" checked="checked" /><span></span> Watched</label></div>
<div><input type="text" id="tagweight_100" value="90" /></div>
</div>
</form>
<script type="text/javascript">
var apiuid = 12345;
var apikey = "testapikey0123456789";
</script>
</body></html>`
}

func sampleHTMLForType(typ PageType) string {
	switch typ {
	case pageGalleryDetail:
		return sampleGalleryDetailHTML()
	case pageGalleryPages:
		return sampleGalleryPagesHTML()
	case pageListing:
		return sampleListingHTML()
	case pageSearch:
		return sampleSearchHTML()
	case pageImage:
		return sampleImageHTML()
	case pageTorrents:
		return sampleTorrentsHTML()
	case pageMyTags:
		return sampleMyTagsHTML()
	}
	return ""
}
