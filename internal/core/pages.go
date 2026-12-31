package core

import (
	"fmt"
	"regexp"
	"strconv"
)

var pageMarker = regexp.MustCompile(`(?m)^<!-- page ([0-9]{1,6}) -->$`)

// PageMarker returns the line that starts a page of a converted document.
func PageMarker(n int) string { return fmt.Sprintf("<!-- page %d -->", n) }

// Page is one page of a converted document.
type Page struct {
	No         int
	Start, End int // byte offsets, the marker included
	Text       int // offset after the marker
}

// Pages finds the pages in the content of a document.
func Pages(body []byte) []Page {
	var out []Page
	for _, m := range pageMarker.FindAllSubmatchIndex(body, -1) {
		n, err := strconv.Atoi(string(body[m[2]:m[3]]))
		if err != nil {
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].End = m[0]
		}
		out = append(out, Page{No: n, Start: m[0], End: len(body), Text: m[1]})
	}
	return out
}
