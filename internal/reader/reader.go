// Package reader makes stored sources navigable: overview, reading by unit,
// and searching.
package reader

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/knoellp/owui-research/internal/core"
)

// Limits are the character budgets for one read.
type Limits struct {
	Default int // without an explicit end
	Max     int
}

func (l Limits) budget(loc core.Locator) int {
	if loc.End > 0 {
		return max(l.Default, l.Max)
	}
	return l.Default
}

const snippetChars = 400

// maxDepth limits how deep JSON and XML are taken apart, because every level
// is scanned again. Anything deeper is treated as text.
const maxDepth = 64

func checkDepth(path string) error {
	if strings.Count(path, "/") > maxDepth {
		return core.Invalid(fmt.Sprintf("path is deeper than %d levels", maxDepth))
	}
	return nil
}

// Read returns the addressed part of a source, as much as fits.
func Read(src *core.Source, body []byte, loc core.Locator, limits Limits) (*core.Slice, error) {
	if loc.Start < 0 || loc.End < 0 || (loc.End > 0 && loc.End < loc.Start) {
		return nil, core.Invalid("start and end count from 1, and end must not be smaller than start")
	}
	if loc.Unit == core.UnitPages {
		out, err := readPages(body, loc, limits.budget(loc))
		if err != nil {
			return nil, err
		}
		out.CiteURL = citeURL(src, body, out.Locator)
		return out, nil
	}
	if loc.Section != "" && src.Format != core.FormatMarkdown {
		return nil, core.Invalid("this source has no sections")
	}
	if err := checkDepth(loc.Path); err != nil {
		return nil, err
	}
	budget := limits.budget(loc)
	var out *core.Slice
	var err error
	if loc.Unit == core.UnitLines {
		if loc.Path != "" {
			return nil, core.Invalid("path cannot be combined with unit=lines in this source")
		}
		out, err = readLines(body, loc, budget)
	} else {
		switch src.Format {
		case core.FormatJSON:
			out, err = readJSON(body, loc, budget)
		case core.FormatXML:
			out, err = readXML(body, loc, budget)
		default:
			if loc.Path != "" {
				return nil, core.Invalid("this source has no paths")
			}
			switch src.Format {
			case core.FormatCSV, core.FormatTSV:
				out, err = readRows(body, src.Format == core.FormatCSV, loc, budget)
			case core.FormatNDJSON:
				out, err = readLines(body, loc, budget)
				if out != nil {
					out.Locator.Unit = core.UnitRecords
				}
			default:
				if loc.Unit == core.UnitRecords {
					return nil, core.Invalid("this source has no records; use unit=lines")
				}
				out, err = readLines(body, loc, budget)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	out.CiteURL = citeURL(src, body, out.Locator)
	return out, nil
}

// readPages reads whole pages of a converted document.
func readPages(body []byte, loc core.Locator, budget int) (*core.Slice, error) {
	pages := core.Pages(body)
	if len(pages) == 0 {
		return nil, core.Invalid("this source has no pages")
	}
	if loc.Path != "" || loc.Section != "" {
		return nil, core.Invalid("unit=pages cannot be combined with path or section")
	}
	size := func(i int) int { return utf8.RuneCount(body[pages[i].Start:pages[i].End]) }
	from, to, err := take(loc, len(pages), budget, size)
	if err != nil {
		return nil, err
	}
	out := &core.Slice{Total: len(pages)}
	if to == from {
		out.Text = clip(string(body[pages[from].Start:pages[from].End]), budget)
		out.Note = fmt.Sprintf("page %d is longer than the limit and was cut; read the rest with unit=lines from line %d on",
			from+1, bytes.Count(body[:pages[from].Start], []byte("\n"))+strings.Count(out.Text, "\n")+1)
		to = from + 1
	} else {
		out.Text = string(body[pages[from].Start:pages[to-1].End])
	}
	last := len(pages)
	if loc.End > 0 {
		last = min(last, loc.End)
	}
	out.More = to < last
	loc.Start, loc.End = from+1, to
	out.Locator = loc
	return out, nil
}

// pageAt returns the page that a line is on, or 0.
func pageAt(body []byte, line int) int {
	page, lines, pos := 0, 1, 0
	for _, p := range core.Pages(body) {
		lines += bytes.Count(body[pos:p.Start], []byte("\n"))
		if pos = p.Start; lines > line {
			break
		}
		page = p.No
	}
	return page
}

func citeURL(src *core.Source, body []byte, loc core.Locator) string {
	if src.PageAnchor != "" {
		page := loc.Start
		if loc.Unit != core.UnitPages {
			page = pageAt(body, loc.Start)
		}
		if page > 0 {
			return src.CiteURL + fmt.Sprintf(src.PageAnchor, page)
		}
	}
	if src.LineAnchor == "" || loc.Unit != core.UnitLines {
		return src.CiteURL
	}
	return src.CiteURL + fmt.Sprintf(src.LineAnchor, loc.Start, loc.End)
}

// Find returns the first matches and the number of all matches.
func Find(src *core.Source, body []byte, q core.FindQuery) ([]core.Match, int, error) {
	if q.PathGlob != "" {
		return nil, 0, core.Invalid("path_glob only works for repositories")
	}
	c := &collector{max: q.Max, src: src, body: body}
	switch src.Format {
	case core.FormatJSON:
		findJSON(body, q, c)
	case core.FormatXML:
		findXML(body, q, c)
	case core.FormatCSV, core.FormatTSV:
		findRows(body, src.Format == core.FormatCSV, q, c)
	default:
		unit := core.UnitLines
		if src.Format == core.FormatNDJSON {
			unit = core.UnitRecords
		}
		FindLines(body, q, unit, func(m core.Match) { c.add(m) })
	}
	return c.matches, c.total, nil
}

type collector struct {
	max, total int
	src        *core.Source
	body       []byte
	matches    []core.Match
}

func (c *collector) full() bool { return len(c.matches) >= c.max }

func (c *collector) add(m core.Match) {
	c.total++
	if !c.full() {
		m.CiteURL = citeURL(c.src, c.body, m.Locator)
		c.matches = append(c.matches, m)
	}
}

// Overview describes the structure of a large source in at most budget
// characters.
func Overview(src *core.Source, body []byte, budget int) string {
	var s string
	switch src.Format {
	case core.FormatJSON:
		s = overviewJSON(body)
	case core.FormatXML:
		s = overviewXML(body)
	case core.FormatCSV, core.FormatTSV:
		s = overviewRows(body, src.Format == core.FormatCSV)
	default:
		return overviewText(body, src.Format == core.FormatMarkdown, budget)
	}
	return clip(s, budget)
}

// clip shortens s to n characters.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	const mark = " [...]"
	r := []rune(s)
	return string(r[:max(0, n-len(mark))]) + mark
}

// around returns the text around b[from:to], shortened to about
// snippetChars, on one line.
func around(b []byte, from, to int) string {
	const side = snippetChars / 2
	start, end := max(0, from-side), min(len(b), max(to, from)+side)
	if end > from+snippetChars {
		end = min(len(b), from+snippetChars)
	}
	for start > 0 && !utf8.RuneStart(b[start]) {
		start--
	}
	for end < len(b) && !utf8.RuneStart(b[end]) {
		end++
	}
	s := string(b[start:end])
	if start > 0 {
		s = "[...] " + s
	}
	if end < len(b) {
		s += " [...]"
	}
	return strings.TrimRight(s, "\r\n")
}

// take selects units from loc.Start on, until loc.End or the budget. size
// returns the characters of unit i (from 0), including a separator.
func take(loc core.Locator, n, budget int, size func(int) int) (from, to int, err error) {
	from = max(loc.Start, 1) - 1
	if from >= n {
		return 0, 0, core.Invalid(fmt.Sprintf("start=%d is out of range; there are %d %s", loc.Start, n, loc.Unit))
	}
	last := n
	if loc.End > 0 {
		last = min(loc.End, n)
	}
	used := 0
	for to = from; to < last; to++ {
		if used += size(to); used > budget {
			break
		}
	}
	return from, to, nil
}

const tooLongNote = "%s %d is longer than the limit and was cut; read all of it with fetch_url and #research-part=N"

type span struct{ start, end int }

func lineSpans(b []byte) []span {
	var out []span
	for pos := 0; pos < len(b); {
		end := len(b)
		if i := bytes.IndexByte(b[pos:], '\n'); i >= 0 {
			end = pos + i + 1
		}
		out = append(out, span{pos, end})
		pos = end
	}
	return out
}

func readLines(body []byte, loc core.Locator, budget int) (*core.Slice, error) {
	lines := lineSpans(body)
	total, last := len(lines), len(lines)
	if loc.Section != "" {
		h, end, err := findSection(body, lines, loc.Section)
		if err != nil {
			return nil, err
		}
		loc.Section, last = h.text, end
		if loc.Start == 0 {
			loc.Start = h.line
		}
		if loc.Start < h.line || loc.Start > end {
			return nil, core.Invalid(fmt.Sprintf("the section covers lines %d-%d", h.line, end))
		}
		if loc.End == 0 || loc.End > end {
			loc.End = end
		}
	}
	loc.Unit = core.UnitLines
	from, to, err := take(loc, len(lines), budget, func(i int) int { return utf8.RuneCount(body[lines[i].start:lines[i].end]) })
	if err != nil {
		return nil, err
	}
	out := &core.Slice{Total: total}
	if to == from {
		out.Text = clip(string(body[lines[from].start:lines[from].end]), budget)
		out.Note = fmt.Sprintf(tooLongNote, "line", from+1)
		to = from + 1
	} else {
		out.Text = string(body[lines[from].start:lines[to-1].end])
	}
	out.More = to < last
	loc.Start, loc.End = from+1, to
	out.Locator = loc
	return out, nil
}

// FindLines reports every line that matches.
func FindLines(body []byte, q core.FindQuery, unit string, report func(core.Match)) {
	lines := lineSpans(body)
	text := func(i int) string {
		return clip(strings.TrimRight(string(body[lines[i].start:lines[i].end]), "\r\n"), snippetChars)
	}
	for i, l := range lines {
		at := q.Pattern.FindIndex(bytes.TrimRight(body[l.start:l.end], "\r\n"))
		if at == nil {
			continue
		}
		m := core.Match{Locator: core.Locator{Unit: unit, Start: i + 1, End: i + 1}, Text: around(body[l.start:l.end], at[0], at[1])}
		var before, after []string
		for j := max(0, i-q.Context); j < i; j++ {
			before = append(before, text(j))
		}
		for j := i + 1; j <= i+q.Context && j < len(lines); j++ {
			after = append(after, text(j))
		}
		m.Before, m.After = strings.Join(before, "\n"), strings.Join(after, "\n")
		report(m)
	}
}

type heading struct {
	level, line int // the line counts from 1
	text        string
}

var (
	atx     = regexp.MustCompile(`^ {0,3}(#{1,6})[ \t]+(.*?)[ \t#]*$`)
	mdLink  = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	mdStyle = strings.NewReplacer("**", "", "__", "", "`", "", "\\", "")
)

func headings(body []byte, lines []span) []heading {
	var out []heading
	fence := ""
	for i, l := range lines {
		s := strings.TrimRight(string(body[l.start:l.end]), "\r\n")
		t := strings.TrimLeft(s, " ")
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = t[:3]
			continue
		}
		if m := atx.FindStringSubmatch(s); m != nil {
			text := strings.TrimSpace(mdStyle.Replace(mdLink.ReplaceAllString(m[2], "$1")))
			if text != "" {
				out = append(out, heading{level: len(m[1]), line: i + 1, text: text})
			}
		}
	}
	return out
}

// findSection returns the heading and the last line of its section,
// subsections included.
func findSection(body []byte, lines []span, name string) (heading, int, error) {
	hs := headings(body, lines)
	want := strings.ToLower(strings.TrimSpace(strings.TrimLeft(name, "# ")))
	found := -1
	for i, h := range hs {
		if strings.ToLower(h.text) == want {
			found = i
			break
		}
		if found < 0 && want != "" && strings.Contains(strings.ToLower(h.text), want) {
			found = i
		}
	}
	if found < 0 {
		var names []string
		for _, h := range hs[:min(len(hs), 40)] {
			names = append(names, h.text)
		}
		return heading{}, 0, &core.Error{Code: core.CodeNotFound, Message: "no such section; sections: " + clip(strings.Join(names, " | "), 2000)}
	}
	for _, h := range hs[found+1:] {
		if h.level <= hs[found].level {
			return hs[found], h.line - 1, nil
		}
	}
	return hs[found], len(lines), nil
}

func overviewText(body []byte, markdown bool, budget int) string {
	lines := lineSpans(body)
	var b strings.Builder
	fmt.Fprintf(&b, "%d lines, %d characters", len(lines), utf8.RuneCount(body))
	if n := len(core.Pages(body)); n > 0 {
		fmt.Fprintf(&b, ", %d pages (read_source with unit=pages)", n)
	}
	b.WriteByte('\n')
	if markdown {
		if hs := headings(body, lines); len(hs) > 0 {
			b.WriteString("\nSections (line: heading):\n")
			for i, h := range hs {
				line := fmt.Sprintf("%s%d: %s\n", strings.Repeat("  ", h.level-1), h.line, clip(h.text, 120))
				if utf8.RuneCountInString(b.String())+len(line) > budget/2 {
					fmt.Fprintf(&b, "[%d more]\n", len(hs)-i)
					break
				}
				b.WriteString(line)
			}
		}
	}
	b.WriteString("\nBeginning:\n\n")
	room := budget - utf8.RuneCountInString(b.String())
	used, n := 0, 0
	for _, l := range lines {
		if used += utf8.RuneCount(body[l.start:l.end]); used > room {
			break
		}
		n++
	}
	if n == 0 {
		b.WriteString(clip(string(body[:lines[0].end]), room))
	} else {
		b.Write(body[:lines[n-1].end])
	}
	return b.String()
}
