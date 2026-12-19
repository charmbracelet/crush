package common

import "strings"

// NextURL finds the first bare http(s) URL in s at or after from. It returns
// the URL's byte range and its link target, which drops trailing prose
// punctuation the visible text keeps.
func NextURL(s string, from int) (start, end int, target string, ok bool) {
	start = schemeAt(s, from)
	if start < 0 {
		return 0, 0, "", false
	}
	end = start
	for end < len(s) && !strings.ContainsRune(" \t\n\r\"<>\x1b", rune(s[end])) {
		end++
	}
	return start, end, strings.TrimRight(s[start:end], ".,;:)]}\"'"), true
}

// schemeAt returns the index of the first "http://" or "https://" in s at
// or after from, or -1.
func schemeAt(s string, from int) int {
	http := strings.Index(s[from:], "http://")
	https := strings.Index(s[from:], "https://")
	switch {
	case http < 0 && https < 0:
		return -1
	case http < 0:
		return from + https
	case https < 0:
		return from + http
	default:
		return from + min(http, https)
	}
}
