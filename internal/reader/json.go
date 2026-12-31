package reader

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/knoellp/owui-research/internal/core"
)

// member is an array element or object member of a compact JSON document.
type member struct {
	start      int // of the key, or of the value in an array
	value, end int
}

func compact(body []byte) []byte {
	var b bytes.Buffer
	if json.Compact(&b, body) != nil {
		return body
	}
	return b.Bytes()
}

// skip returns the end of the value at i in a valid, compact document.
func skip(b []byte, i int) int {
	depth := 0
	for i < len(b) {
		switch b[i] {
		case '"':
			i = skipString(b, i)
		case '{', '[':
			depth++
			i++
		case '}', ']':
			depth--
			i++
		case ',', ':':
			i++
		default:
			for i < len(b) && b[i] != ',' && b[i] != ']' && b[i] != '}' {
				i++
			}
		}
		if depth == 0 {
			return i
		}
	}
	return i
}

func skipString(b []byte, i int) int {
	for i++; i < len(b); i++ {
		switch b[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(b)
}

func isContainer(b []byte, i int) bool { return b[i] == '{' || b[i] == '[' }

// members lists the direct children of the container at i.
func members(b []byte, i int) []member {
	object := b[i] == '{'
	var out []member
	for i++; i < len(b) && b[i] != '}' && b[i] != ']'; {
		if b[i] == ',' {
			i++
		}
		m := member{start: i, value: i}
		if object {
			m.value = skipString(b, i) + 1
		}
		m.end = skip(b, m.value)
		out = append(out, m)
		i = m.end
	}
	return out
}

func keyOf(b []byte, m member) string {
	var s string
	_ = json.Unmarshal(b[m.start:m.value-1], &s)
	return s
}

var (
	pointerEscape   = strings.NewReplacer("~", "~0", "/", "~1")
	pointerUnescape = strings.NewReplacer("~1", "/", "~0", "~")
)

// resolve follows a JSON pointer (RFC 6901). The leading slash may be missing.
func resolve(b []byte, pointer string) (span, error) {
	at := span{0, len(b)}
	pointer = strings.TrimPrefix(pointer, "/")
	if pointer == "" {
		return at, nil
	}
	done := ""
	for token := range strings.SplitSeq(pointer, "/") {
		token = pointerUnescape.Replace(token)
		found := false
		if isContainer(b, at.start) {
			ms := members(b, at.start)
			if b[at.start] == '[' {
				if n, err := strconv.Atoi(token); err == nil && n >= 0 && n < len(ms) {
					at, found = span{ms[n].value, ms[n].end}, true
				}
			} else {
				for _, m := range ms {
					if keyOf(b, m) == token {
						at, found = span{m.value, m.end}, true
						break
					}
				}
			}
		}
		if !found {
			return span{}, &core.Error{Code: core.CodeNotFound,
				Message: fmt.Sprintf("path: no %q in %q, which is %s", token, "/"+done, describe(b, at))}
		}
		done = strings.TrimPrefix(done+"/"+pointerEscape.Replace(token), "/")
	}
	return at, nil
}

// describe names type and size of a value, and the keys of an object.
func describe(b []byte, at span) string {
	switch b[at.start] {
	case '[':
		return fmt.Sprintf("an array of %d (positions from 0)", len(members(b, at.start)))
	case '{':
		var keys []string
		for _, m := range members(b, at.start) {
			keys = append(keys, keyOf(b, m))
		}
		return "an object with the keys " + clip(strings.Join(keys, ", "), 800)
	case '"':
		return "a string"
	}
	return "a single value"
}

// mainArray follows the largest child from a value down to the first array.
func mainArray(b []byte, at span, path string) (span, string, bool) {
	for depth := 0; depth < maxDepth && isContainer(b, at.start); depth++ {
		if b[at.start] == '[' {
			return at, path, true
		}
		best := member{}
		for _, m := range members(b, at.start) {
			if m.end-m.start > best.end-best.start {
				best = m
			}
		}
		if best.end == 0 {
			break
		}
		path += "/" + pointerEscape.Replace(keyOf(b, best))
		at = span{best.value, best.end}
	}
	return span{}, "", false
}

func readJSON(body []byte, loc core.Locator, budget int) (*core.Slice, error) {
	b := compact(body)
	at, err := resolve(b, loc.Path)
	if err != nil {
		return nil, err
	}
	if loc.Path != "" && !strings.HasPrefix(loc.Path, "/") {
		loc.Path = "/" + loc.Path
	}
	size := utf8.RuneCount(b[at.start:at.end])
	if !isContainer(b, at.start) {
		out := &core.Slice{Text: string(b[at.start:at.end]), Locator: core.Locator{Path: loc.Path}, Total: 1}
		if size > budget {
			out.Text = clip(out.Text, budget)
			out.Note = fmt.Sprintf("the value has %d characters and was cut; read all of it with fetch_url and #research-part=N", size)
		}
		return out, nil
	}
	if size <= budget && loc.Start == 0 && loc.End == 0 {
		return &core.Slice{Text: string(b[at.start:at.end]), Locator: core.Locator{Path: loc.Path}, Total: 1}, nil
	}
	if arr, path, ok := mainArray(b, at, strings.TrimSuffix(loc.Path, "/")); ok {
		at, loc.Path = arr, path
	}
	ms := members(b, at.start)
	if len(ms) == 0 {
		return &core.Slice{Text: string(b[at.start:at.end]), Locator: core.Locator{Path: loc.Path}}, nil
	}
	loc.Unit = core.UnitRecords
	from, to, err := take(loc, len(ms), budget-2, func(i int) int { return utf8.RuneCount(b[ms[i].start:ms[i].end]) + 1 })
	if err != nil {
		return nil, err
	}
	out := &core.Slice{Total: len(ms)}
	if to == from {
		m := ms[from]
		name := strconv.Itoa(from)
		if b[at.start] == '{' {
			name = pointerEscape.Replace(keyOf(b, m))
		}
		out.Text = clip(string(b[m.start:m.end]), budget)
		out.Note = fmt.Sprintf("record %d is larger than the limit and was cut; read parts of it with path=%q", from+1, loc.Path+"/"+name)
		to = from + 1
	} else {
		out.Text = string(b[at.start]) + string(b[ms[from].start:ms[to-1].end]) + string(b[at.end-1])
	}
	out.More = to < len(ms)
	loc.Start, loc.End = from+1, to
	out.Locator = loc
	return out, nil
}

func findJSON(body []byte, q core.FindQuery, c *collector) {
	b := compact(body)
	main, mainPath, hasMain := mainArray(b, span{0, len(b)}, "")
	var visit func(value, end int, path string, depth, record int)
	visit = func(value, end int, path string, depth, record int) {
		object := b[value] == '{'
		me := span{value, end}
		for i, m := range members(b, value) {
			name := strconv.Itoa(i)
			hit := false
			if object {
				name = keyOf(b, m)
				hit = q.Pattern.MatchString(name)
			}
			rec := record
			if hasMain && me == main && path == mainPath {
				rec = i + 1
			}
			child := path + "/" + pointerEscape.Replace(name)
			at := []int{0, 0}
			leaf := !isContainer(b, m.value) || depth+1 >= maxDepth
			if !hit && leaf {
				raw := b[m.value:m.end]
				if bytes.IndexByte(raw, '\\') >= 0 {
					var s string
					if json.Unmarshal(raw, &s) == nil && q.Pattern.MatchString(s) {
						hit = true
					}
				} else if at = q.Pattern.FindIndex(bytes.Trim(raw, `"`)); at != nil {
					hit = true
				}
			}
			if hit {
				match := core.Match{Locator: core.Locator{Path: child}, Record: rec}
				if object && end-value <= snippetChars {
					match.Text = string(b[value:end])
				} else {
					off := m.value - m.start + at[0]
					match.Text = around(b[m.start:m.end], off, off+at[1]-at[0])
				}
				c.add(match)
			}
			if !leaf {
				visit(m.value, m.end, child, depth+1, rec)
			}
		}
	}
	if !isContainer(b, 0) {
		if at := q.Pattern.FindIndex(b); at != nil {
			c.add(core.Match{Text: around(b, at[0], at[1])})
		}
		return
	}
	visit(0, len(b), "", 0, 0)
}

func overviewJSON(body []byte) string {
	b := compact(body)
	var s strings.Builder
	fmt.Fprintf(&s, "JSON, %d characters\n", utf8.RuneCount(b))
	if !isContainer(b, 0) {
		return s.String() + "\n" + clip(string(b), 2000)
	}
	main, mainPath, ok := mainArray(b, span{0, len(b)}, "")
	var list func(at span, path string, depth int)
	list = func(at span, path string, depth int) {
		if b[at.start] != '{' {
			return
		}
		ms := members(b, at.start)
		for i, m := range ms {
			if i == 60 {
				fmt.Fprintf(&s, "[%d more keys in %q]\n", len(ms)-i, path)
				break
			}
			p := path + "/" + pointerEscape.Replace(keyOf(b, m))
			switch b[m.value] {
			case '[':
				fmt.Fprintf(&s, "%s: array of %d, %d characters\n", clip(p, 200), len(members(b, m.value)), utf8.RuneCount(b[m.value:m.end]))
			case '{':
				fmt.Fprintf(&s, "%s: object, %d characters\n", clip(p, 200), utf8.RuneCount(b[m.value:m.end]))
				if depth < 2 {
					list(span{m.value, m.end}, p, depth+1)
				}
			default:
				fmt.Fprintf(&s, "%s: %s\n", clip(p, 200), clip(string(b[m.value:m.end]), 160))
			}
		}
	}
	if b[0] == '{' {
		s.WriteString("\nStructure:\n")
		list(span{0, len(b)}, "", 0)
	}
	if ok {
		ms := members(b, main.start)
		fmt.Fprintf(&s, "\nMain list: path %q with %d records\n", mainPath, len(ms))
		if len(ms) > 0 {
			fmt.Fprintf(&s, "\nRecord 1:\n%s\n", clip(string(b[ms[0].value:ms[0].end]), 3000))
		}
	}
	return s.String()
}
