package ehentai

import (
	"bytes"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/yusgsysh/e-hentai-parser/htmlscan"
)

const ipBannedMarker = "This IP address has been temporarily banned"

type detailMeta struct {
	sawMarker bool
}

// ParseGalleryDetail tokenizes data once and extracts every field the details
// endpoint exposes. Text capture is scoped by the open-element stack; nested
// tags (the translated span, tag anchors) are handled by depth counters.
//
// ParseGalleryDetail keeps the original (detail, class) signature. A
// tokenizer error is reported through DetailParseError instead of DetailOK; use
// ParseGalleryDetailWithError when the error itself is needed.
func ParseGalleryDetail(galleryURL string, data []byte) (GalleryDetail, DetailClass) {
	detail, class, _, _ := parseGalleryDetailDocument(galleryURL, data)
	return detail, class
}

// ParseGalleryDetailWithError is ParseGalleryDetail with explicit error
// reporting for empty input and tokenizer failures.
func ParseGalleryDetailWithError(galleryURL string, data []byte) (GalleryDetail, DetailClass, error) {
	detail, class, _, err := parseGalleryDetailDocument(galleryURL, data)
	return detail, class, err
}

func parseGalleryDetailDocument(galleryURL string, data []byte) (GalleryDetail, DetailClass, detailMeta, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return GalleryDetail{}, DetailSadPanda, detailMeta{}, parseErr("gallery detail", ErrEmptyInput)
	}
	s := htmlscan.NewFiltered(data, "id", "class", "style", "onclick")

	var (
		title, titleJpn, category, uploader strings.Builder
		cover                               string

		gddCells     [7]string
		gddNoSpan    [7]string
		gddSpan      [7]string
		cellCount    int
		cellDepth    int
		cellFull     strings.Builder
		cellPlain    strings.Builder
		spanDepth    int
		gdcDivDiv    int
		gdnAnchor    int
		inTagList    bool
		tagListDep   int
		tagListTag   string
		tdIndex      int
		ns           strings.Builder
		anchorBuf    strings.Builder
		anchorDep    int
		torrentDep   int
		torrentBuf   strings.Builder
		ratingBuf    strings.Builder
		ratingCnt    strings.Builder
		spanBuf      strings.Builder
		tags         []TagItem
		torrentCount int
		headText     bool
		bodyText     bool
		ipBanned     bool
		meta         detailMeta
	)

	for s.Next() {
		tok := s.Token()
		switch tok.Type {
		case html.StartTagToken, html.SelfClosingTagToken:
			tag := tok.Tag
			id := tok.ID()
			class := tok.Class()
			style, _ := tok.Attr("style")
			onclick, _ := tok.Attr("onclick")
			switch id {
			case "gn", "gj", "gdd", "gdc", "gd1":
				meta.sawMarker = true
			}

			depth := s.Depth()
			switch {
			case tag == "div" && s.ParentIDIs("gd1"):
				if m := coverURLReg.FindStringSubmatch(style); len(m) > 1 {
					cover = m[1]
				}
			case tag == "div" && s.ParentIDIs("gdc"):
				gdcDivDiv = depth
			case tag == "a" && s.ParentIDIs("gdn") && gdnAnchor == 0:
				gdnAnchor = depth
			// Upstream omits <tbody>; a DOM parser inserts it, but the
			// tokenizer sees the raw source, so match the table instead.
			case tag == "td" && htmlscan.HasClass(class, "gdt2") && s.InID("gdd") && s.InTag("table"):
				if cellDepth == 0 {
					cellDepth = depth
					cellFull.Reset()
					cellPlain.Reset()
					spanBuf.Reset()
					spanDepth = 0
				}
			case tag == "span" && cellDepth != 0 && spanDepth == 0:
				spanDepth = depth
			case tag == "a" && onclick != "" && strings.Contains(onclick, "gallerytorrents.php") && torrentDep == 0:
				torrentDep = depth
				torrentBuf.Reset()
			case id == "taglist":
				inTagList = true
				tagListDep = depth
				tagListTag = tag
			case tag == "tr" && inTagList && s.InTag("table"):
				tdIndex = 0
				ns.Reset()
				anchorDep = 0
			case tag == "td" && inTagList && s.InTag("table"):
				tdIndex++
			case tag == "a" && inTagList && tdIndex >= 2 && anchorDep == 0:
				anchorDep = depth
				anchorBuf.Reset()
			}

			switch id {
			case "gn":
				title.Reset()
			case "gj":
				titleJpn.Reset()
			case "gdc":
				category.Reset()
			case "gdn":
				uploader.Reset()
			case "rating_count":
				ratingCnt.Reset()
			case "rating_label":
				ratingBuf.Reset()
			}

		case html.TextToken:
			text := tok.Text
			if strings.TrimSpace(text) != "" {
				if s.InTag("head") {
					headText = true
				}
				if s.InTag("body") {
					bodyText = true
				}
			}
			if s.InTag("body") && strings.Contains(text, ipBannedMarker) {
				ipBanned = true
			}
			if s.InID("gn") {
				title.WriteString(text)
			}
			if s.InID("gj") {
				titleJpn.WriteString(text)
			}
			if gdcDivDiv != 0 {
				category.WriteString(text)
			}
			if gdnAnchor != 0 {
				uploader.WriteString(text)
			}
			if s.InID("rating_count") {
				ratingCnt.WriteString(text)
			}
			if s.InID("rating_label") {
				ratingBuf.WriteString(text)
			}
			if cellDepth != 0 {
				cellFull.WriteString(text)
				if spanDepth == 0 {
					cellPlain.WriteString(text)
				} else {
					spanBuf.WriteString(text)
				}
			}
			if torrentDep != 0 {
				torrentBuf.WriteString(text)
			}
			if inTagList {
				if tdIndex == 1 {
					ns.WriteString(text)
				} else if tdIndex >= 2 && anchorDep != 0 {
					anchorBuf.WriteString(text)
				}
			}

		case html.EndTagToken:
			tag := tok.Tag
			closingDepth := s.Depth() + 1

			if cellDepth != 0 && tag == "td" && closingDepth == cellDepth {
				if cellCount < len(gddCells) {
					gddCells[cellCount] = cellFull.String()
					gddNoSpan[cellCount] = cellPlain.String()
					gddSpan[cellCount] = spanBuf.String()
					cellCount++
				}
				cellDepth = 0
				spanDepth = 0
			}
			if spanDepth != 0 && tag == "span" && closingDepth == spanDepth {
				spanDepth = 0
			}
			if torrentDep != 0 && tag == "a" && closingDepth == torrentDep {
				if m := torrentCountReg.FindStringSubmatch(torrentBuf.String()); len(m) == 2 {
					torrentCount, _ = strconv.Atoi(m[1])
				}
				torrentDep = 0
			}
			if anchorDep != 0 && tag == "a" && closingDepth == anchorDep {
				if tagName := anchorBuf.String(); tagName != "" {
					tags = append(tags, TagItem{
						Namespace: strings.TrimSuffix(ns.String(), ":"),
						Name:      tagName,
					})
				}
				anchorDep = 0
			}
			if gdcDivDiv != 0 && tag == "div" && closingDepth == gdcDivDiv {
				gdcDivDiv = 0
			}
			if gdnAnchor != 0 && tag == "a" && closingDepth == gdnAnchor {
				gdnAnchor = 0
			}
			if tag == "tr" && inTagList {
				tdIndex = 0
				ns.Reset()
			}
			if inTagList && tag == tagListTag && closingDepth == tagListDep {
				inTagList = false
				tagListDep = 0
				tagListTag = ""
			}
		}
	}
	if scanErr := s.Err(); scanErr != nil {
		return GalleryDetail{}, DetailParseError, meta, parseErr("gallery detail", scanErr)
	}

	posted := gddCells[0]
	parent, _ := strconv.Atoi(gddCells[1])
	visible := gddCells[2]
	language := strings.TrimSpace(gddNoSpan[3])
	translated := gddSpan[3]
	fileSize := gddCells[4]
	length := parseSuffixCount(gddCells[5], "page")
	favorited := parseSuffixCount(gddCells[6], "time")
	ratingCount, _ := strconv.Atoi(strings.TrimSpace(ratingCnt.String()))
	ratingStr := strings.TrimSpace(strings.TrimPrefix(ratingBuf.String(), "Average: "))
	rating, _ := strconv.ParseFloat(ratingStr, 64)

	domain := ""
	if strings.Contains(galleryURL, "exhentai.org") {
		domain = "exhentai.org"
	} else if strings.Contains(galleryURL, "e-hentai.org") {
		domain = "e-hentai.org"
	}
	gIDStr, gTokenStr := "", ""
	if d, gid, tok := ParseGalleryURL(galleryURL); d != "" {
		domain = d
		gIDStr = gid
		gTokenStr = tok
	}
	gID, _ := strconv.Atoi(gIDStr)

	class := DetailOK
	switch {
	case !headText && !bodyText:
		class = DetailSadPanda
	case ipBanned:
		class = DetailIPBanned
	}

	return GalleryDetail{
		Domain:       domain,
		GalleryID:    gID,
		Token:        gTokenStr,
		Cover:        cover,
		Title:        title.String(),
		TitleJpn:     titleJpn.String(),
		Cat:          category.String(),
		Uploader:     uploader.String(),
		Posted:       posted,
		Parent:       parent,
		Visible:      visible,
		Language:     language,
		Translated:   translated,
		FileSize:     fileSize,
		Length:       length,
		Favorited:    favorited,
		RatingCount:  ratingCount,
		Rating:       rating,
		TorrentCount: torrentCount,
		Tags:         tags,
	}, class, meta, nil
}

// parseSuffixCount reads a metadata value such as "24 pages" or "1 page".
// Upstream omits the plural suffix for a count of one.
func parseSuffixCount(raw, unit string) int {
	value := strings.TrimSpace(raw)
	value = strings.TrimSuffix(value, " "+unit+"s")
	value = strings.TrimSuffix(value, " "+unit)
	n, _ := strconv.Atoi(strings.TrimSpace(value))
	return n
}
