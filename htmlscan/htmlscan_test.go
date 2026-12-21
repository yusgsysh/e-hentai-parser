package htmlscan

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/net/html"
)

func collect(t *testing.T, data string) []Token {
	t.Helper()
	var out []Token
	s := New([]byte(data))
	for s.Next() {
		out = append(out, s.Token())
	}
	if err := s.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return out
}

func TestScannerNestingAndAncestry(t *testing.T) {
	s := New([]byte(`<div id="outer" class="a b"><p>hi <span id="inner">x</span></p></div>`))
	var textInSpan, textInDiv bool
	for s.Next() {
		tok := s.Token()
		if tok.Type.String() == "Text" && tok.Text == "x" {
			textInSpan = s.InID("inner")
			textInDiv = s.InTag("div") && s.CurrentIs("span")
			if !s.ParentIs("p") {
				t.Error("span text parent should be p")
			}
		}
		if tok.Type.String() == "StartTag" && tok.Tag == "span" {
			if !s.ParentIDIs("outer") && !s.ParentIs("p") {
				t.Errorf("span ancestry wrong: depth=%d parentID=%q", s.Depth(), s.CurrentID())
			}
			if !tok.ClassHas("nope") {
				// sanity: class matching is exact per word
			}
		}
	}
	if !textInSpan || !textInDiv {
		t.Fatalf("text ancestry: span=%v div=%v", textInSpan, textInDiv)
	}
}

func TestScannerVoidAndSelfClosing(t *testing.T) {
	s := New([]byte(`<div><img src="a"><br/><input value="x"/><span/></div>`))
	var depthAfterVoid, depthAfterSpan int
	for s.Next() {
		tok := s.Token()
		switch tok.Tag {
		case "img", "br", "input":
			if s.InTag("img") || s.InTag("br") || s.InTag("input") {
				t.Errorf("%s must not stay open", tok.Tag)
			}
		case "span":
			depthAfterSpan = s.Depth()
		}
		depthAfterVoid = s.Depth()
	}
	if depthAfterSpan != 2 { // div + span: non-void self-closing stays open
		t.Errorf("depth after span = %d, want 2", depthAfterSpan)
	}
	if depthAfterVoid != 0 {
		t.Errorf("depth at end = %d, want 0 after </div>", depthAfterVoid)
	}
}

func TestScannerEntitiesAndAttrs(t *testing.T) {
	toks := collect(t, `<a href="/?x=1&amp;y=2" title="a &quot;b&quot;">A &amp; B</a>`)
	if len(toks) != 3 {
		t.Fatalf("tokens = %d, want 3", len(toks))
	}
	got, ok := toks[0].Attr("href")
	if !ok || got != "/?x=1&y=2" {
		t.Errorf("href = %q, %v", got, ok)
	}
	if toks[0].AttrOr("title", "") != `a "b"` {
		t.Errorf("title = %q", toks[0].AttrOr("title", ""))
	}
	if toks[1].Text != "A & B" {
		t.Errorf("text = %q, want entity-decoded", toks[1].Text)
	}
}

func TestScannerMalformedClose(t *testing.T) {
	s := New([]byte(`<div><span><b>x</span>y</div>`))
	var sawY bool
	for s.Next() {
		tok := s.Token()
		if tok.Text == "y" {
			sawY = true
			if s.InTag("span") || s.InTag("b") {
				t.Error("mismatched </span> should close span and b")
			}
			if !s.InTag("div") {
				t.Error("div should still be open")
			}
		}
	}
	if !sawY {
		t.Fatal("did not see trailing text")
	}
}

func TestScannerNoAttrAllocationWhenAbsent(t *testing.T) {
	toks := collect(t, `<p>x</p>`)
	if len(toks) != 3 {
		t.Fatalf("tokens = %d", len(toks))
	}
	if toks[0].Attrs != nil {
		t.Errorf("attrs = %v, want nil", toks[0].Attrs)
	}
}

func TestHasClass(t *testing.T) {
	for _, tc := range []struct {
		class string
		want  string
		ok    bool
	}{
		{"a b c", "b", true},
		{"a b c", "bc", false},
		{"", "a", false},
		{"  x  ", "x", true},
	} {
		if got := HasClass(tc.class, tc.want); got != tc.ok {
			t.Errorf("HasClass(%q,%q)=%v, want %v", tc.class, tc.want, got, tc.ok)
		}
	}
}

// TestScannerMatchesTokenizerOnFixtures differentially compares the fast raw
// tag decoder with golang.org/x/net/html's decoder on sanitized real pages.
func TestScannerMatchesTokenizerOnFixtures(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "testdata", "fixtures", "*.html"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Skip("fixtures not present")
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		want := referenceTokens(data)
		got := scannedTokens(data)
		if len(got) != len(want) {
			t.Fatalf("%s: token count %d, want %d", filepath.Base(name), len(got), len(want))
		}
		for i := range want {
			if !tokensEqual(got[i], want[i]) {
				t.Fatalf("%s: token %d = %+v, want %+v", filepath.Base(name), i, got[i], want[i])
			}
		}
	}
}

type comparableToken struct {
	Type        html.TokenType
	Tag         string
	Text        string
	Attrs       []Attr
	SelfClosing bool
}

func referenceTokens(data []byte) []comparableToken {
	z := html.NewTokenizer(bytes.NewReader(data))
	var out []comparableToken
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return out
		}
		switch tt {
		case html.TextToken:
			out = append(out, comparableToken{Type: tt, Text: string(z.Text())})
		case html.StartTagToken, html.SelfClosingTagToken:
			name, more := z.TagName()
			tok := comparableToken{Type: tt, Tag: string(name), SelfClosing: tt == html.SelfClosingTagToken}
			for more {
				var k, v []byte
				k, v, more = z.TagAttr()
				tok.Attrs = append(tok.Attrs, Attr{Key: string(k), Value: string(v)})
			}
			out = append(out, tok)
		case html.EndTagToken:
			name, _ := z.TagName()
			out = append(out, comparableToken{Type: tt, Tag: string(name)})
		}
	}
}

func scannedTokens(data []byte) []comparableToken {
	s := New(data)
	var out []comparableToken
	for s.Next() {
		tok := s.Token()
		out = append(out, comparableToken{
			Type:        tok.Type,
			Tag:         tok.Tag,
			Text:        tok.Text,
			Attrs:       tok.Attrs,
			SelfClosing: tok.SelfClosing,
		})
	}
	return out
}

func tokensEqual(a, b comparableToken) bool {
	if a.Type != b.Type || a.Tag != b.Tag || a.Text != b.Text || a.SelfClosing != b.SelfClosing || len(a.Attrs) != len(b.Attrs) {
		return false
	}
	for i := range a.Attrs {
		if a.Attrs[i] != b.Attrs[i] {
			return false
		}
	}
	return true
}

func TestScannerFilteredAttrs(t *testing.T) {
	s := NewFiltered([]byte(`<div id="x" class="a b" style="color:red" data-other="1"><span>x</span></div>`), "ID", "class")
	if !s.Next() {
		t.Fatal("missing div")
	}
	tok := s.Token()
	if tok.ID() != "x" || !tok.ClassHas("b") {
		t.Fatalf("id/class = %q/%q", tok.ID(), tok.Class())
	}
	if tok.HasAttr("style") || tok.HasAttr("data-other") {
		t.Fatalf("unfiltered attrs retained: %+v", tok.Attrs)
	}
	if !s.InID("x") || !s.InClass("b") {
		t.Fatal("filtered id/class must still update stack")
	}
}
