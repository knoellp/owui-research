package reader

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/knoellp/owui-research/internal/core"
)

// rowSpans splits CSV into rows, with the header row first. Quotes may span
// lines; if they are unbalanced, every line is a row.
func rowSpans(b []byte, quotes bool) []span {
	if !quotes || bytes.Count(b, []byte(`"`))%2 != 0 {
		return lineSpans(b)
	}
	var out []span
	start, quoted := 0, false
	for i, c := range b {
		switch {
		case c == '"':
			quoted = !quoted
		case c == '\n' && !quoted:
			out = append(out, span{start, i + 1})
			start = i + 1
		}
	}
	if start < len(b) {
		out = append(out, span{start, len(b)})
	}
	return out
}

func readRows(body []byte, quotes bool, loc core.Locator, budget int) (*core.Slice, error) {
	rows := rowSpans(body, quotes)
	head := body[rows[0].start:rows[0].end]
	loc.Unit = core.UnitRecords
	data := rows[1:]
	if len(data) == 0 {
		return &core.Slice{Text: string(head), Locator: loc, Note: "there is only a header row"}, nil
	}
	room := max(budget-utf8.RuneCount(head), budget/4)
	from, to, err := take(loc, len(data), room, func(i int) int { return utf8.RuneCount(body[data[i].start:data[i].end]) })
	if err != nil {
		return nil, err
	}
	out := &core.Slice{Total: len(data), Note: "the first line is the header row"}
	if to == from {
		out.Text = clip(string(body[data[from].start:data[from].end]), budget)
		out.Note = fmt.Sprintf(tooLongNote, "record", from+1)
		to = from + 1
	} else {
		out.Text = clip(string(head), budget-room) + string(body[data[from].start:data[to-1].end])
		if utf8.RuneCount(head) <= budget-room {
			out.Text = string(head) + string(body[data[from].start:data[to-1].end])
		}
	}
	out.More = to < len(data)
	loc.Start, loc.End = from+1, to
	out.Locator = loc
	return out, nil
}

func findRows(body []byte, quotes bool, q core.FindQuery, c *collector) {
	for i, r := range rowSpans(body, quotes) {
		at := q.Pattern.FindIndex(body[r.start:r.end])
		if at == nil {
			continue
		}
		m := core.Match{Locator: core.Locator{Unit: core.UnitRecords, Start: i, End: i}, Text: around(body[r.start:r.end], at[0], at[1])}
		if i == 0 {
			m.Locator = core.Locator{Unit: core.UnitLines, Start: 1, End: 1} // the header row
		}
		c.add(m)
	}
}

func overviewRows(body []byte, quotes bool) string {
	rows := rowSpans(body, quotes)
	var b strings.Builder
	fmt.Fprintf(&b, "%d records\n\nHeader row and first records:\n\n", len(rows)-1)
	for _, r := range rows[:min(len(rows), 11)] {
		b.WriteString(clip(string(body[r.start:r.end]), 1500))
	}
	return b.String()
}
