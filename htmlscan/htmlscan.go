// Package htmlscan provides a small streaming HTML token scanner on top of
// golang.org/x/net/html.Tokenizer. It keeps an open-element stack so parsers
// can ask ancestry questions (InTag/InID/ParentIs) without building a DOM.
package htmlscan

import (
	"bytes"
	"io"

	"golang.org/x/net/html"
)

// voidElements are HTML elements that never have an end tag.
var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "link": true, "meta": true,
	"param": true, "source": true, "track": true, "wbr": true,
}

// Common tag and attribute names are shared so scanning them does not allocate
// a fresh string for every token. Unknown names are still copied and kept in
// the per-scanner cache.
var commonTags = map[string]string{
	"a": "a", "b": "b", "body": "body", "br": "br", "button": "button",
	"div": "div", "em": "em", "form": "form", "h1": "h1", "h2": "h2",
	"h3": "h3", "head": "head", "html": "html", "i": "i", "iframe": "iframe",
	"img": "img", "input": "input", "label": "label", "li": "li",
	"link": "link", "meta": "meta", "option": "option", "p": "p",
	"script": "script", "select": "select", "small": "small", "span": "span",
	"strong": "strong", "style": "style", "table": "table", "tbody": "tbody",
	"td": "td", "textarea": "textarea", "th": "th", "thead": "thead",
	"title": "title", "tr": "tr", "ul": "ul",
}

var commonAttrs = map[string]string{
	"action": "action", "alt": "alt", "border": "border", "cellpadding": "cellpadding",
	"cellspacing": "cellspacing", "checked": "checked", "class": "class",
	"colspan": "colspan", "data-src": "data-src", "disabled": "disabled",
	"for": "for", "height": "height", "href": "href", "id": "id",
	"lang": "lang", "method": "method", "name": "name", "onchange": "onchange",
	"onclick": "onclick", "rel": "rel", "rowspan": "rowspan", "selected": "selected",
	"src": "src", "style": "style", "target": "target", "title": "title",
	"type": "type", "value": "value", "width": "width",
}

// Attr is one decoded attribute.
type Attr struct {
	Key   string
	Value string
}

// Token is one token emitted by Scanner.Next. For start and self-closing tags
// Tag and Attrs are set; for text tokens Text is set; for end tags Tag is set.
type Token struct {
	Type        html.TokenType
	Tag         string
	Text        string
	Attrs       []Attr
	SelfClosing bool
}

// Attr returns the value of key and whether it was present.
func (t Token) Attr(key string) (string, bool) {
	for _, a := range t.Attrs {
		if a.Key == key {
			return a.Value, true
		}
	}
	return "", false
}

// AttrOr returns the value of key, or def when absent.
func (t Token) AttrOr(key, def string) string {
	if v, ok := t.Attr(key); ok {
		return v
	}
	return def
}

// HasAttr reports whether key is present.
func (t Token) HasAttr(key string) bool {
	_, ok := t.Attr(key)
	return ok
}

// ID returns the element's id attribute.
func (t Token) ID() string {
	v, _ := t.Attr("id")
	return v
}

// Class returns the element's class attribute.
func (t Token) Class() string {
	v, _ := t.Attr("class")
	return v
}

// ClassHas reports whether the class attribute contains want as a whole word.
func (t Token) ClassHas(want string) bool { return HasClass(t.Class(), want) }

// HasClass reports whether the space-separated class list contains want.
func HasClass(class, want string) bool {
	if want == "" {
		return false
	}
	for i := 0; i < len(class); {
		for i < len(class) && isSpace(class[i]) {
			i++
		}
		start := i
		for i < len(class) && !isSpace(class[i]) {
			i++
		}
		if class[start:i] == want {
			return true
		}
	}
	return false
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

type frame struct {
	tag   string
	id    string
	class string
}

// Scanner walks an HTML document once, maintaining the open-element stack.
type Scanner struct {
	z     *html.Tokenizer
	stack []frame
	tok   Token
	err   error
	names map[string]string
	// attrFilter, when non-nil, limits Token.Attrs to the selected keys. It
	// avoids decoding and retaining attributes a parser never reads.
	attrFilter []string
}

// New returns a scanner over data.
func New(data []byte) *Scanner {
	return &Scanner{z: html.NewTokenizer(bytes.NewReader(data))}
}

// NewReader returns a scanner over r.
func NewReader(r io.Reader) *Scanner {
	return &Scanner{z: html.NewTokenizer(r)}
}

// NewFiltered returns a scanner over data that only retains the named
// attributes in Token.Attrs. Attribute matching is case-insensitive. Unlike
// New, passing no keys retains no attributes (useful for tag/text-only scans).
func NewFiltered(data []byte, attrs ...string) *Scanner {
	s := New(data)
	s.attrFilter = make([]string, len(attrs))
	for i, a := range attrs {
		b := []byte(a)
		for j, c := range b {
			if 'A' <= c && c <= 'Z' {
				b[j] = c + 'a' - 'A'
			}
		}
		s.attrFilter[i] = string(b)
	}
	return s
}

func (s *Scanner) wantsAttr(b []byte) bool {
	if s.attrFilter == nil {
		return true
	}
	for _, want := range s.attrFilter {
		if len(want) != len(b) {
			continue
		}
		match := true
		for i := 0; i < len(b); i++ {
			c := b[i]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != want[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// Err returns the tokenizer error that ended iteration, or nil at EOF.
func (s *Scanner) Err() error {
	if s.err == io.EOF {
		return nil
	}
	return s.err
}

// Token returns the token most recently returned by Next.
func (s *Scanner) Token() Token { return s.tok }

// intern returns a canonical string for a lower-case name. Lower-case names
// avoid an allocation once cached; mixed-case names are normalized first.
func (s *Scanner) intern(b []byte, common map[string]string) string {
	upper := false
	for _, c := range b {
		if 'A' <= c && c <= 'Z' {
			upper = true
			break
		}
	}
	if !upper {
		if v, ok := common[string(b)]; ok {
			return v
		}
		if s.names != nil {
			if v, ok := s.names[string(b)]; ok {
				return v
			}
		}
		v := string(b)
		if s.names == nil {
			s.names = make(map[string]string)
		}
		s.names[v] = v
		return v
	}
	lower := make([]byte, len(b))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		lower[i] = c
	}
	if v, ok := common[string(lower)]; ok {
		return v
	}
	if s.names != nil {
		if v, ok := s.names[string(lower)]; ok {
			return v
		}
	}
	v := string(lower)
	if s.names == nil {
		s.names = make(map[string]string)
	}
	s.names[v] = v
	return v
}

// Next advances to the next start, end, self-closing or text token and reports
// whether one was available. Comments and doctypes are skipped.
//
// A start tag is pushed before Next returns, so for a start token the element
// itself is the innermost stack frame and ParentIs refers to its parent. A
// non-void element written as self-closing is also pushed: HTML parsers ignore
// the slash on non-void HTML elements, and doing the same keeps ancestry equal
// to the tree a DOM parser would build.
func (s *Scanner) Next() bool {
	for {
		tt := s.z.Next()
		switch tt {
		case html.ErrorToken:
			s.err = s.z.Err()
			return false
		case html.TextToken:
			raw := s.z.Raw()
			if bytes.IndexByte(raw, '&') < 0 && bytes.IndexByte(raw, '\r') < 0 && bytes.IndexByte(raw, 0) < 0 {
				s.tok = Token{Type: tt, Text: string(raw)}
			} else {
				s.tok = Token{Type: tt, Text: string(s.z.Text())}
			}
			return true
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			tag, attrs, ok := s.parseTag(s.z.Raw(), tt == html.EndTagToken)
			if !ok {
				tag, attrs = s.tagFallback(tt == html.EndTagToken)
			}
			s.tok = Token{
				Type:        tt,
				Tag:         tag,
				Attrs:       attrs,
				SelfClosing: tt == html.SelfClosingTagToken,
			}
			if tt == html.EndTagToken {
				s.pop(tag)
				return true
			}
			id, class := "", ""
			for _, a := range attrs {
				switch a.Key {
				case "id":
					id = a.Value
				case "class":
					class = a.Value
				}
			}
			if !voidElements[tag] {
				s.stack = append(s.stack, frame{tag: tag, id: id, class: class})
			}
			return true
		}
	}
}

// parseTag decodes a start or end tag directly from the tokenizer's raw bytes.
// It reports ok=false when the token needs the tokenizer's entity/newline/NUL
// decoding (handled by tagFallback) or when the raw form is unexpected.
func (s *Scanner) parseTag(raw []byte, end bool) (string, []Attr, bool) {
	if len(raw) < 2 || raw[0] != '<' {
		return "", nil, false
	}
	i := 1
	if end {
		if raw[i] != '/' {
			// Tokenizer can emit "</" fragments as a start-tag-shaped token only
			// in malformed input; let the tokenizer decide.
			return "", nil, false
		}
		i++
	}
	tagStart := i
	for i < len(raw) && !isSpace(raw[i]) && raw[i] != '/' && raw[i] != '>' {
		if raw[i] == 0 {
			return "", nil, false
		}
		i++
	}
	if i == tagStart {
		return "", nil, false
	}
	tag := s.intern(raw[tagStart:i], commonTags)
	if end {
		return tag, nil, true
	}

	var attrs []Attr
	for {
		for i < len(raw) && isSpace(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] == '>' {
			break
		}
		if raw[i] == '/' {
			i++
			continue
		}
		keyStart := i
		for i < len(raw) {
			c := raw[i]
			if c == '=' && i == keyStart {
				i++
				continue
			}
			if c == '=' || isSpace(c) || c == '/' || c == '>' {
				break
			}
			if c == 0 {
				return "", nil, false
			}
			i++
		}
		keyBytes := raw[keyStart:i]
		want := s.wantsAttr(keyBytes)
		valStart, valEnd := i, i
		for i < len(raw) && isSpace(raw[i]) {
			i++
		}
		if i < len(raw) && raw[i] == '/' {
			i++
		} else if i < len(raw) && raw[i] == '=' {
			i++
			for i < len(raw) && isSpace(raw[i]) {
				i++
			}
			if i < len(raw) && raw[i] != '>' {
				if q := raw[i]; q == '\'' || q == '"' {
					i++
					valStart = i
					for i < len(raw) && raw[i] != q {
						if want && (raw[i] == 0 || raw[i] == '\r' || raw[i] == '&') {
							return "", nil, false
						}
						i++
					}
					valEnd = i
					if i < len(raw) {
						i++
					}
				} else {
					valStart = i
					for i < len(raw) && !isSpace(raw[i]) && raw[i] != '>' {
						if want && (raw[i] == 0 || raw[i] == '\r' || raw[i] == '&') {
							return "", nil, false
						}
						i++
					}
					valEnd = i
				}
			}
		}
		valBytes := raw[valStart:valEnd]
		if len(keyBytes) > 0 && want {
			for _, c := range keyBytes {
				if c == 0 {
					return "", nil, false
				}
			}
			key := s.intern(keyBytes, commonAttrs)
			dup := false
			for _, a := range attrs {
				if a.Key == key {
					dup = true
					break
				}
			}
			if !dup {
				if attrs == nil {
					attrs = make([]Attr, 0, 2)
				}
				attrs = append(attrs, Attr{Key: key, Value: string(valBytes)})
			}
		}
	}
	return tag, attrs, true
}

func (s *Scanner) tagFallback(end bool) (string, []Attr) {
	name, hasAttr := s.z.TagName()
	tag := s.intern(name, commonTags)
	if end {
		return tag, nil
	}
	var attrs []Attr
	for hasAttr {
		var k, v []byte
		k, v, hasAttr = s.z.TagAttr()
		if len(k) == 0 || !s.wantsAttr(k) {
			continue
		}
		if attrs == nil {
			attrs = make([]Attr, 0, 2)
		}
		attrs = append(attrs, Attr{Key: s.intern(k, commonAttrs), Value: string(v)})
	}
	return tag, attrs
}

// pop removes tag and everything nested inside it, mirroring how a lenient
// parser recovers from mismatched end tags.
func (s *Scanner) pop(tag string) {
	for i := len(s.stack) - 1; i >= 0; i-- {
		if s.stack[i].tag == tag {
			s.stack = s.stack[:i]
			return
		}
	}
}

// InTag reports whether an element with the given tag is open.
func (s *Scanner) InTag(tag string) bool {
	for i := len(s.stack) - 1; i >= 0; i-- {
		if s.stack[i].tag == tag {
			return true
		}
	}
	return false
}

// InID reports whether an element with the given id is open.
func (s *Scanner) InID(id string) bool {
	for i := len(s.stack) - 1; i >= 0; i-- {
		if s.stack[i].id == id {
			return true
		}
	}
	return false
}

// InClass reports whether an open element has the given class.
func (s *Scanner) InClass(class string) bool {
	for i := len(s.stack) - 1; i >= 0; i-- {
		if HasClass(s.stack[i].class, class) {
			return true
		}
	}
	return false
}

// ParentIs reports whether the direct parent of the current element has tag.
func (s *Scanner) ParentIs(tag string) bool {
	i := len(s.stack) - 2
	return i >= 0 && s.stack[i].tag == tag
}

// ParentIDIs reports whether the direct parent of the current element has id.
func (s *Scanner) ParentIDIs(id string) bool {
	i := len(s.stack) - 2
	return i >= 0 && s.stack[i].id == id
}

// ParentClassHas reports whether the direct parent has the given class.
func (s *Scanner) ParentClassHas(class string) bool {
	i := len(s.stack) - 2
	return i >= 0 && HasClass(s.stack[i].class, class)
}

// Depth returns the number of open elements.
func (s *Scanner) Depth() int { return len(s.stack) }

// CurrentIs reports whether the innermost open element has tag.
func (s *Scanner) CurrentIs(tag string) bool {
	return len(s.stack) > 0 && s.stack[len(s.stack)-1].tag == tag
}

// CurrentID returns the innermost open element's id.
func (s *Scanner) CurrentID() string {
	if len(s.stack) == 0 {
		return ""
	}
	return s.stack[len(s.stack)-1].id
}
