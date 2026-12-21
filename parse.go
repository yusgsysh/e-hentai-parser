package ehentai

import (
	"strconv"
	"strings"
)

// ParseStars decodes the 0-5 rating from a background-position style without
// compiling a regular expression or allocating.
func ParseStars(stars string) float64 {
	const prefix = "background-position:"
	for len(stars) > 0 {
		i := strings.Index(stars, prefix)
		if i < 0 {
			return 0
		}
		rest := stars[i+len(prefix):]
		x, n, ok := parseSignedInt(rest)
		if !ok {
			stars = rest
			continue
		}
		rest = rest[n:]
		if !strings.HasPrefix(rest, "px ") {
			stars = rest
			continue
		}
		y, n, ok := parseNegativeInt(rest[3:])
		if !ok {
			stars = rest
			continue
		}
		if !strings.HasPrefix(rest[3+n:], "px") {
			stars = rest
			continue
		}
		rating := 5.0 + float64(x/16)
		switch y {
		case -1:
		case -21:
			rating -= 0.5
		default:
			rating -= float64(y+1) / 20.0
		}
		return rating
	}
	return 0
}

// parseSignedInt parses an optionally negative decimal integer at the start
// of s and returns the value and the number of bytes consumed. Overflowing
// inputs are rejected so fuzzed inputs cannot wrap into bogus ratings.
func parseSignedInt(s string) (int, int, bool) {
	neg := false
	i := 0
	if i < len(s) && s[i] == '-' {
		neg = true
		i++
	}
	start := i
	v := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		d := int(s[i] - '0')
		if v > (int(^uint(0)>>1)-d)/10 {
			return 0, 0, false
		}
		v = v*10 + d
		i++
	}
	if i == start {
		return 0, 0, false
	}
	if neg {
		v = -v
	}
	return v, i, true
}

func parseNegativeInt(s string) (int, int, bool) {
	if len(s) < 2 || s[0] != '-' {
		return 0, 0, false
	}
	v, n, ok := parseSignedInt(s[1:])
	if !ok || v < 0 {
		return 0, 0, false
	}
	return -v, n + 1, true
}

// ParseGalleryURL extracts the host and the /g/<id>/<token>/ parts from an
// absolute gallery URL. Query strings and fragments are ignored; relative or
// malformed URLs return empty strings.
func ParseGalleryURL(raw string) (domain, gId, gToken string) {
	raw = strings.TrimSpace(raw)
	sep := strings.Index(raw, "://")
	if sep <= 0 {
		return "", "", ""
	}
	scheme := raw[:sep]
	if !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
		return "", "", ""
	}
	rest := raw[sep+3:]
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return "", "", ""
	}
	host := rest[:slash]
	if host == "" || strings.ContainsAny(host, "@ \t\r\n") {
		return "", "", ""
	}
	path := rest[slash:]
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	// Walk path segments looking for a literal /g/<id>/<token>/ sequence.
	segments := 0
	var id, token string
	for len(path) > 0 {
		path = strings.TrimPrefix(path, "/")
		if path == "" {
			break
		}
		next := strings.IndexByte(path, '/')
		seg := path
		if next >= 0 {
			seg, path = path[:next], path[next:]
		} else {
			path = ""
		}
		switch segments {
		case 0:
			if seg != "g" {
				return "", "", ""
			}
		case 1:
			if seg == "" {
				return "", "", ""
			}
			id = seg
		case 2:
			if seg == "" {
				return "", "", ""
			}
			token = seg
			return host, id, token
		}
		segments++
	}
	return "", "", ""
}

// BuildCategoryFilter returns the f_cats value selecting the given categories.
// Unknown names are ignored; when nothing matches it returns "".
func BuildCategoryFilter(categories []string) string {
	var cat uint
	for _, c := range categories {
		cat |= categoryBit(c)
	}
	if cat == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(1023^cat), 10)
}

func categoryBit(c string) uint {
	c = strings.TrimSpace(c)
	var buf [12]byte
	n := 0
	for i := 0; i < len(c); i++ {
		ch := c[i]
		if ch == '-' || ch == '_' {
			continue
		}
		if n >= len(buf) {
			return 0
		}
		if 'a' <= ch && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		buf[n] = ch
		n++
	}
	switch string(buf[:n]) {
	case "MISC":
		return 1 << 0
	case "DOUJINSHI":
		return 1 << 1
	case "MANGA":
		return 1 << 2
	case "ARTISTCG":
		return 1 << 3
	case "GAMECG":
		return 1 << 4
	case "IMAGESET":
		return 1 << 5
	case "COSPLAY":
		return 1 << 6
	case "ASIANPORN":
		return 1 << 7
	case "NONH":
		return 1 << 8
	case "WESTERN":
		return 1 << 9
	}
	return 0
}
