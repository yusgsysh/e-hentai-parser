package ehentai

import (
	"bytes"
	"net/url"
	"regexp"

	"golang.org/x/net/html"

	"github.com/yusgsysh/e-hentai-parser/htmlscan"
)

var nlReg = regexp.MustCompile(`nl\('(.+?)'\)`)

// ParsePageImage extracts the full-size image src and the nl fallback onclick
// from a page document. It reports false when the document has no #img src or
// cannot be tokenized.
func ParsePageImage(data []byte) (imgURL, onclick string, ok bool) {
	imgURL, onclick, ok, err := parsePageImageDocument(data)
	if err != nil {
		return "", "", false
	}
	return imgURL, onclick, ok
}

// ParsePageImageWithError is ParsePageImage with explicit error reporting for
// empty input and tokenizer failures.
func ParsePageImageWithError(data []byte) (imgURL, onclick string, ok bool, err error) {
	return parsePageImageDocument(data)
}

func parsePageImageDocument(data []byte) (imgURL, onclick string, ok bool, err error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return "", "", false, parseErr("page image", ErrEmptyInput)
	}
	s := htmlscan.NewFiltered(data, "id", "src", "onclick")
	imgSeen, loadfailSeen := false, false
	for s.Next() {
		tok := s.Token()
		if tok.Type != html.StartTagToken && tok.Type != html.SelfClosingTagToken {
			continue
		}
		switch tok.ID() {
		case "img":
			if !imgSeen {
				imgSeen = true
				imgURL, _ = tok.Attr("src")
			}
		case "loadfail":
			if !loadfailSeen {
				loadfailSeen = true
				onclick, _ = tok.Attr("onclick")
			}
		}
		if imgSeen && loadfailSeen {
			break
		}
	}
	if scanErr := s.Err(); scanErr != nil {
		return "", "", false, parseErr("page image", scanErr)
	}
	if imgURL == "" {
		return "", "", false, nil
	}
	return imgURL, onclick, true, nil
}

// BuildNlFallbackURL builds the retry URL for a page whose full-size image
// failed to load by copying the nl() token from the fail anchor's onclick.
func BuildNlFallbackURL(pageURL, onclick string) string {
	if onclick == "" {
		return ""
	}
	matches := nlReg.FindStringSubmatch(onclick)
	if len(matches) == 0 {
		return ""
	}
	u, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	nl := matches[1]
	escaped := url.QueryEscape(nl)
	if u.RawQuery != "" {
		u.RawQuery += "&nl=" + escaped
	} else {
		u.RawQuery = "nl=" + escaped
	}
	return u.String()
}
