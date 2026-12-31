package reader

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/knoellp/owui-research/internal/core"
)

// element is one XML element; its tags are start:open and close:end.
type element struct {
	name                    string
	start, open, close, end int
	kids                    []element
}

func decoder(b []byte) *xml.Decoder {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	return d
}

// parse reads the document once. The root of the result stands for the whole
// document; elements below maxDepth are left out.
func parse(b []byte) element {
	d := decoder(b)
	stack := []element{{close: len(b), end: len(b)}}
	depth := 0
	for {
		start := int(d.InputOffset())
		tok, err := d.RawToken()
		if err != nil {
			break
		}
		end := int(d.InputOffset())
		switch tok := tok.(type) {
		case xml.StartElement:
			if depth++; depth <= maxDepth {
				stack = append(stack, element{name: tok.Name.Local, start: start, open: end})
			}
		case xml.EndElement:
			if depth <= maxDepth && len(stack) > 1 {
				e := stack[len(stack)-1]
				e.close, e.end = start, end
				stack = stack[:len(stack)-1]
				up := &stack[len(stack)-1]
				up.kids = append(up.kids, e)
			}
			depth--
		}
	}
	return stack[0]
}

var step = regexp.MustCompile(`^(.+?)(?:\[([1-9][0-9]*)\])?$`)

// descend finds the child that token names, such as item[3].
func descend(at element, token string) (child element, ok bool) {
	m := step.FindStringSubmatch(token)
	if m == nil {
		return element{}, false
	}
	n := 1
	if m[2] != "" {
		n, _ = strconv.Atoi(m[2])
	}
	for _, k := range at.kids {
		if k.name == m[1] {
			if n--; n == 0 {
				return k, true
			}
		}
	}
	return element{}, false
}

// resolveXML follows a path such as /rss/channel/item[3].
func resolveXML(at element, path string) (element, string, error) {
	done := ""
	for token := range strings.SplitSeq(strings.Trim(path, "/"), "/") {
		child, ok := descend(at, token)
		if !ok {
			return element{}, "", &core.Error{Code: core.CodeNotFound,
				Message: fmt.Sprintf("path: no %q in %q; elements there: %s", token, "/"+strings.TrimPrefix(done, "/"), clip(countNames(at.kids), 800))}
		}
		at = child
		done += "/" + token
	}
	return at, done, nil
}

func countNames(es []element) string {
	count := map[string]int{}
	var order []string
	for _, e := range es {
		if count[e.name] == 0 {
			order = append(order, e.name)
		}
		count[e.name]++
	}
	var out []string
	for _, n := range order {
		out = append(out, fmt.Sprintf("%s (%d)", n, count[n]))
	}
	return strings.Join(out, ", ")
}

// mainList descends to the element whose children are the records: the first
// one with a repeated child element that makes up most of it.
func mainList(at element, path string) (element, string) {
	for {
		size, count := map[string]int{}, map[string]int{}
		largest := element{}
		for _, k := range at.kids {
			size[k.name] += k.end - k.start
			count[k.name]++
			if k.end-k.start > largest.end-largest.start {
				largest = k
			}
		}
		for name, n := range count {
			if n > 1 && size[name]*2 > at.close-at.open {
				return at, path
			}
		}
		if len(largest.kids) == 0 {
			return at, path
		}
		n := 0
		for _, k := range at.kids {
			if k.name == largest.name {
				n++
			}
			if k.start == largest.start {
				break
			}
		}
		path += "/" + indexed(largest.name, n)
		at = largest
	}
}

func indexed(name string, n int) string {
	if n > 1 {
		return fmt.Sprintf("%s[%d]", name, n)
	}
	return name
}

func readXML(b []byte, loc core.Locator, budget int) (*core.Slice, error) {
	at, path := parse(b), ""
	if strings.Trim(loc.Path, "/") != "" {
		var err error
		if at, path, err = resolveXML(at, loc.Path); err != nil {
			return nil, err
		}
	}
	size := utf8.RuneCount(b[at.start:at.end])
	if size <= budget && loc.Start == 0 && loc.End == 0 {
		return &core.Slice{Text: string(b[at.start:at.end]), Locator: core.Locator{Path: path}, Total: 1}, nil
	}
	at, path = mainList(at, path)
	kids := at.kids
	if len(kids) == 0 {
		return &core.Slice{
			Text: clip(string(b[at.start:at.end]), budget), Locator: core.Locator{Path: path}, Total: 1,
			Note: fmt.Sprintf("the element has %d characters and was cut; read all of it with fetch_url and #research-part=N", size),
		}, nil
	}
	loc.Path, loc.Unit = path, core.UnitRecords
	open, closing := string(b[at.start:at.open]), string(b[at.close:at.end])
	room := budget - utf8.RuneCountInString(open+closing)
	from, to, err := take(loc, len(kids), room, func(i int) int { return utf8.RuneCount(b[kids[i].start:kids[i].end]) })
	if err != nil {
		return nil, err
	}
	out := &core.Slice{Total: len(kids)}
	if to == from {
		k, n := kids[from], 0
		for _, o := range kids[:from+1] {
			if o.name == k.name {
				n++
			}
		}
		out.Text = clip(string(b[k.start:k.end]), budget)
		out.Note = fmt.Sprintf("record %d is larger than the limit and was cut; read parts of it with path=%q", from+1, path+"/"+indexed(k.name, n))
		to = from + 1
	} else {
		var s strings.Builder
		s.WriteString(open)
		for _, k := range kids[from:to] {
			s.Write(b[k.start:k.end])
		}
		s.WriteString(closing)
		out.Text = s.String()
	}
	out.More = to < len(kids)
	loc.Start, loc.End = from+1, to
	out.Locator = loc
	return out, nil
}

func findXML(b []byte, q core.FindQuery, c *collector) {
	_, mainPath := mainList(parse(b), "")
	type level struct {
		path   string
		counts map[string]int
		kids   int
		record int // position in the main list
	}
	stack := []level{{counts: map[string]int{}}}
	d := decoder(b)
	for {
		start := int(d.InputOffset())
		tok, err := d.RawToken()
		if err != nil {
			return
		}
		end := int(d.InputOffset())
		top := &stack[len(stack)-1]
		hit := func(at []int, path string, record int) {
			if at != nil {
				c.add(core.Match{Locator: core.Locator{Path: path}, Record: record, Text: around(b, start+at[0], start+at[1])})
			}
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			top.counts[tok.Name.Local]++
			top.kids++
			child := level{path: top.path + "/" + indexed(tok.Name.Local, top.counts[tok.Name.Local]), counts: map[string]int{}, record: top.record}
			if top.path == mainPath && mainPath != "" {
				child.record = top.kids
			}
			stack = append(stack, child)
			hit(q.Pattern.FindIndex(b[start:end]), child.path, child.record)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			raw := b[start:end]
			at := q.Pattern.FindIndex(raw)
			if at == nil && bytes.IndexByte(raw, '&') >= 0 && q.Pattern.Match(tok) {
				at = []int{0, 0} // matches only after decoding
			}
			hit(at, top.path, top.record)
		}
	}
}

func overviewXML(b []byte) string {
	var s strings.Builder
	fmt.Fprintf(&s, "XML, %d characters\n\nStructure:\n", utf8.RuneCount(b))
	node := parse(b)
	at, path := mainList(node, "")
	kids := at.kids
	walked := ""
	for token := range strings.SplitSeq(strings.Trim(path, "/"), "/") {
		child, ok := descend(node, token)
		if !ok {
			break
		}
		walked, node = walked+"/"+token, child
		fmt.Fprintf(&s, "%s: %s\n", clip(walked, 200), clip(countNames(child.kids), 1500))
	}
	fmt.Fprintf(&s, "\nMain list: path %q with %d records\n", path, len(kids))
	if len(kids) > 0 {
		fmt.Fprintf(&s, "\nContainer:\n%s\n\nRecord 1:\n%s\n", clip(string(b[at.start:at.open]), 1000), clip(string(b[kids[0].start:kids[0].end]), 3000))
	}
	return s.String()
}
