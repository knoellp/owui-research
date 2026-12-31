package science

import (
	"strconv"
	"strings"
	"unicode"
)

// Dedupe removes hits that are the same publication: by DOI, PMID, PMCID, and
// title with year. The first one stays and takes over missing identifiers. A
// preprint and the publication it became stay apart.
func Dedupe(hits []Hit) []Hit {
	seen := map[string]int{}
	out := make([]Hit, 0, len(hits))
	for _, h := range hits {
		keys := keysOf(h)
		at := -1
		for _, k := range keys {
			if i, ok := seen[k]; ok {
				at = i
				break
			}
		}
		if at < 0 {
			at = len(out)
			out = append(out, h)
		} else {
			first := &out[at]
			for _, f := range []struct {
				to   *string
				from string
			}{{&first.DOI, h.DOI}, {&first.PMID, h.PMID}, {&first.PMCID, h.PMCID}, {&first.Journal, h.Journal}, {&first.FirstAuthor, h.FirstAuthor}} {
				if *f.to == "" {
					*f.to = f.from
				}
			}
			for _, flag := range h.Flags {
				first.Flags = appendNew(first.Flags, flag)
			}
			first.CitedBy = max(first.CitedBy, h.CitedBy)
			first.OpenAccess = first.OpenAccess || h.OpenAccess
		}
		for _, k := range append(keys, keysOf(out[at])...) {
			if _, ok := seen[k]; !ok {
				seen[k] = at
			}
		}
	}
	return out
}

func keysOf(h Hit) []string {
	var keys []string
	for prefix, id := range map[string]string{"doi:": h.DOI, "pmid:": h.PMID, "pmcid:": h.PMCID} {
		if id != "" {
			keys = append(keys, prefix+strings.ToLower(id))
		}
	}
	title := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, h.Title)
	// Short titles such as "Editorial" say nothing.
	if len(title) >= 20 && h.Year > 0 {
		kind := "title:"
		for _, f := range h.Flags {
			if f == "preprint" {
				kind = "preprint:"
			}
		}
		keys = append(keys, kind+strconv.Itoa(h.Year)+title)
	}
	return keys
}
