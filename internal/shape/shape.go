// Package shape splits large bodies into parts at structural boundaries.
//
// Parts are cut from the original bytes; nothing is decoded and encoded again.
// Every unit of the body (array element, object member, XML node, row, line)
// is in exactly one part.
package shape

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/knoellp/owui-research/internal/core"
)

const (
	maxDepth     = 32
	maxTreeBytes = 1 << 30 // offsets are 32 bits wide
)

// part is a slice of the body between an envelope that makes it valid.
type part struct {
	pre, suf   []byte
	start, end int
	shown      string
}

// Parts is a split body.
type Parts struct {
	body  []byte
	chars int
	parts []part
}

// Len returns the number of parts, at least 1.
func (p *Parts) Len() int { return len(p.parts) }

// Chars returns the length of the whole body in characters.
func (p *Parts) Chars() int { return p.chars }

// Text returns part i, counted from 0.
func (p *Parts) Text(i int) string {
	x := p.parts[i]
	var b strings.Builder
	b.Grow(len(x.pre) + x.end - x.start + len(x.suf))
	b.Write(x.pre)
	b.Write(p.body[x.start:x.end])
	b.Write(x.suf)
	return b.String()
}

// Shown says what part i contains. It is empty for a complete body.
func (p *Parts) Shown(i int) string { return p.parts[i].shown }

// Split divides body into parts of at most budget characters. JSON is
// compacted first; everything else is unchanged.
func Split(format core.Format, body []byte, budget int) *Parts {
	if format == core.FormatJSON {
		var buf bytes.Buffer
		if json.Compact(&buf, body) == nil {
			body = buf.Bytes()
		}
	}
	p := &Parts{body: body, chars: utf8.RuneCount(body)}
	if p.chars <= budget {
		p.parts = []part{{end: len(body)}}
		return p
	}
	s := &splitter{body: body, budget: budget}
	ok := false
	switch format {
	case core.FormatJSON:
		ok = s.json()
	case core.FormatXML:
		ok = s.xml()
	case core.FormatCSV:
		ok = s.rows(true)
	case core.FormatTSV:
		ok = s.rows(false)
	case core.FormatNDJSON:
		s.lines("records", false)
		ok = true
	}
	if !ok {
		s.parts = nil
		s.lines("lines", true)
	}
	p.parts = s.parts
	return p
}

type splitter struct {
	body   []byte
	budget int
	parts  []part
}

func (s *splitter) add(pre []byte, start, end int, suf []byte, shown string) {
	s.parts = append(s.parts, part{pre: pre, suf: suf, start: start, end: end, shown: shown})
}

func (s *splitter) runes(start, end int) int { return utf8.RuneCount(s.body[start:end]) }

// hard cuts a unit that has no usable inner structure by characters.
func (s *splitter) hard(start, end int, what string) {
	total, from := s.runes(start, end), 0
	if total <= s.budget {
		s.add(nil, start, end, nil, what+", complete but without its surroundings and not valid on its own")
		return
	}
	for start < end {
		n, pos := 0, start
		for pos < end && n < s.budget {
			_, size := utf8.DecodeRune(s.body[pos:end])
			pos += size
			n++
		}
		s.add(nil, start, pos, nil, fmt.Sprintf(
			"characters %d-%d of %d of %s, cut by length and not valid on its own", from+1, from+n, total, what))
		start, from = pos, from+n
	}
}

// lines packs whole lines. With paragraphs set, a part ends at a blank line
// if there is one in its second half.
func (s *splitter) lines(noun string, paragraphs bool) {
	type line struct{ start, end int }
	var ls []line
	for pos := 0; pos < len(s.body); {
		end := len(s.body)
		if i := bytes.IndexByte(s.body[pos:], '\n'); i >= 0 {
			end = pos + i + 1
		}
		ls = append(ls, line{pos, end})
		pos = end
	}
	for i := 0; i < len(ls); {
		used, j, blank := 0, i, -1
		for ; j < len(ls); j++ {
			n := s.runes(ls[j].start, ls[j].end)
			if used+n > s.budget {
				break
			}
			used += n
			if used > s.budget/2 && len(bytes.TrimSpace(s.body[ls[j].start:ls[j].end])) == 0 {
				blank = j + 1
			}
		}
		if j == i {
			s.hard(ls[i].start, ls[i].end, fmt.Sprintf("%s %d", strings.TrimSuffix(noun, "s"), i+1))
			i++
			continue
		}
		if paragraphs && blank > 0 && j < len(ls) {
			j = blank
		}
		s.add(nil, ls[i].start, ls[j-1].end, nil, fmt.Sprintf("%s %d-%d of %d", noun, i+1, j, len(ls)))
		i = j
	}
}

// rows packs CSV or TSV rows and repeats the header row.
func (s *splitter) rows(quotes bool) bool {
	var ends []int
	quoted := false
	for i, c := range s.body {
		switch {
		case quotes && c == '"':
			quoted = !quoted // an escaped quote toggles twice
		case c == '\n' && !quoted:
			ends = append(ends, i+1)
		}
	}
	if quoted || len(ends) == 0 {
		return false
	}
	if ends[len(ends)-1] != len(s.body) {
		ends = append(ends, len(s.body))
	}
	header := s.body[:ends[0]]
	room := s.budget - utf8.RuneCount(header)
	if room < s.budget/2 {
		return false
	}
	total := len(ends) - 1
	for i := 1; i < len(ends); {
		used, j := 0, i
		for ; j < len(ends); j++ {
			n := s.runes(ends[j-1], ends[j])
			if used+n > room {
				break
			}
			used += n
		}
		if j == i {
			s.hard(ends[i-1], ends[i], fmt.Sprintf("row %d", i))
			i++
			continue
		}
		s.add(header, ends[i-1], ends[j-1], nil,
			fmt.Sprintf("rows %d-%d of %d, header row repeated", i, j-1, total))
		i = j
	}
	return true
}
