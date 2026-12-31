package shape

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// kid is one child of a container. Only children that are too large for one
// part keep their own node.
type kid struct {
	start, end int32
	node       int32 // index into tree.nodes, or -1
	counted    bool  // false for text, comments and white space in XML
}

// node is a container. The bytes start:open and close:end enclose its
// children. For a JSON object member start is the position of the key.
type node struct {
	start, open, close, end int
	object                  bool
	kids                    []kid
}

type tree struct {
	nodes []node
	noun  string // what a counted child is called
	sep   bool   // children are separated by one byte (a comma)
	name  func(parent *node, i int) string
}

// emit writes the children of n, packed into as few parts as possible.
func (s *splitter) emit(t *tree, n *node, pre, suf []byte, path string, depth int) {
	room := s.budget - utf8.RuneCount(pre) - utf8.RuneCount(suf)
	if room < s.budget/2 || depth > maxDepth || len(n.kids) == 0 {
		s.hard(n.start, n.end, "one oversized value"+in(path))
		return
	}
	total := 0
	for _, k := range n.kids {
		if k.counted {
			total++
		}
	}
	noun := t.noun
	if n.object {
		noun = "keys"
	}
	seen := 0
	for i := 0; i < len(n.kids); {
		used, j, first := 0, i, seen
		for ; j < len(n.kids); j++ {
			c := s.runes(int(n.kids[j].start), int(n.kids[j].end))
			if t.sep && j > i {
				c++
			}
			if used+c > room {
				break
			}
			used += c
			if n.kids[j].counted {
				seen++
			}
		}
		if j == i {
			k := n.kids[i]
			if k.counted {
				seen++
			}
			child := path + "/" + t.name(n, i)
			if k.node < 0 {
				s.hard(int(k.start), int(k.end), "one oversized value"+in(child))
			} else {
				c := &t.nodes[k.node]
				s.emit(t, c, join(pre, s.body[c.start:c.open]), join(s.body[c.close:c.end], suf), child, depth+1)
			}
			i++
			continue
		}
		shown := fmt.Sprintf("%s %d-%d of %d%s", noun, first+1, seen, total, in(path))
		if seen == first {
			shown = "text between " + noun + in(path)
		}
		s.add(pre, int(n.kids[i].start), int(n.kids[j-1].end), suf, shown)
		i = j
	}
}

func join(a, b []byte) []byte { return append(append(make([]byte, 0, len(a)+len(b)), a...), b...) }

// in formats a path for the header. Names come from fetched content, so they
// are quoted and limited.
func in(path string) string {
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return ""
	}
	if r := []rune(path); len(r) > 120 {
		path = "..." + string(r[len(r)-120:])
	}
	return fmt.Sprintf(" in %q", path)
}

// json splits a compact, valid document. The largest array on the way down
// from the root is paged and everything around it is repeated in every part.
// If the surroundings are too large, the document is split from the root.
func (s *splitter) json() bool {
	if len(s.body) > maxTreeBytes {
		return false
	}
	t, root := s.jsonTree()
	if root < 0 {
		return false
	}
	n := &t.nodes[root]
	pre, suf, path := s.body[:n.open], s.body[n.close:], ""
	for n.object {
		best := -1
		for i, k := range n.kids {
			if best < 0 || k.end-k.start > n.kids[best].end-n.kids[best].start {
				best = i
			}
		}
		if best < 0 || n.kids[best].node < 0 {
			break
		}
		path += "/" + t.name(n, best)
		n = &t.nodes[n.kids[best].node]
		pre, suf = s.body[:n.open], s.body[n.close:]
	}
	if !n.object && utf8.RuneCount(pre)+utf8.RuneCount(suf) <= s.budget/2 {
		s.emit(t, n, pre, suf, path, 0)
		return true
	}
	n = &t.nodes[root]
	s.emit(t, n, s.body[:n.open], s.body[n.close:], "", 0)
	return true
}

func (s *splitter) jsonTree() (*tree, int) {
	b := s.body
	t := &tree{noun: "items", sep: true}
	t.name = func(p *node, i int) string {
		if !p.object {
			return fmt.Sprint(i)
		}
		k := p.kids[i]
		var name string
		_ = json.Unmarshal(b[k.start:stringEnd(b, int(k.start))], &name)
		return name
	}
	type frame struct {
		node
		value int // start of the current child
	}
	var stack []frame
	root := -1
	// done registers a finished value in its parent.
	done := func(start, end int, idx int32) {
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			top.kids = append(top.kids, kid{start: int32(start), end: int32(end), node: idx, counted: true}) // #nosec G115 -- see maxTreeBytes
		}
	}
	for i := 0; i < len(b); {
		switch c := b[i]; c {
		case '{', '[':
			start := i
			if len(stack) > 0 {
				start = stack[len(stack)-1].value
			}
			stack = append(stack, frame{node: node{start: start, open: i + 1, object: c == '{'}, value: i + 1})
			i++
		case '}', ']':
			n := stack[len(stack)-1].node
			stack = stack[:len(stack)-1]
			n.close, n.end = i, i+1
			idx := int32(-1)
			if n.end-n.start > s.budget {
				idx = int32(len(t.nodes)) // #nosec G115 -- see maxTreeBytes
				t.nodes = append(t.nodes, n)
			}
			done(n.start, n.end, idx)
			if len(stack) == 0 {
				root = int(idx)
			}
			i++
		case ',':
			i++
			stack[len(stack)-1].value = i
		case ':':
			i++
		default:
			end := i
			if c == '"' {
				end = stringEnd(b, i)
				if end < len(b) && b[end] == ':' { // a key; the member starts here
					i = end
					continue
				}
			} else {
				for end < len(b) && !bytes.ContainsRune([]byte(",]}"), rune(b[end])) {
					end++
				}
			}
			if len(stack) > 0 {
				done(stack[len(stack)-1].value, end, -1)
			}
			i = end
		}
	}
	return t, root
}

// stringEnd returns the position after the JSON string that starts at i.
func stringEnd(b []byte, i int) int {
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

// xml splits at child nodes. The tags around them, and everything before the
// root element, are repeated in every part.
func (s *splitter) xml() bool {
	if len(s.body) > maxTreeBytes {
		return false
	}
	t, root := s.xmlTree()
	if root < 0 {
		return false
	}
	n := &t.nodes[root]
	s.emit(t, n, s.body[:n.open], s.body[n.close:], "", 0)
	return true
}

func (s *splitter) xmlTree() (*tree, int) {
	names := map[int32]string{}
	t := &tree{noun: "elements"}
	t.name = func(p *node, i int) string {
		if name := names[p.kids[i].node]; name != "" && p.kids[i].node >= 0 {
			return name
		}
		return "text"
	}
	d := xml.NewDecoder(bytes.NewReader(s.body))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	type frame struct {
		node
		name string
		text int // start of pending text, or -1
	}
	var stack []frame
	root := -1
	flush := func(f *frame, end int) {
		if f.text >= 0 && f.text < end {
			f.kids = append(f.kids, kid{start: int32(f.text), end: int32(end), node: -1}) // #nosec G115 -- see maxTreeBytes
		}
		f.text = -1
	}
	for {
		start := int(d.InputOffset())
		tok, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return t, root
		}
		if err != nil {
			return t, -1
		}
		end := int(d.InputOffset())
		switch tok := tok.(type) {
		case xml.StartElement:
			if len(stack) > 0 {
				flush(&stack[len(stack)-1], start)
			}
			stack = append(stack, frame{node: node{start: start, open: end}, name: tok.Name.Local, text: -1})
		case xml.EndElement:
			f := &stack[len(stack)-1]
			flush(f, start)
			f.close, f.end = start, end
			idx := int32(-1)
			if end-f.start > s.budget {
				idx = int32(len(t.nodes)) // #nosec G115 -- see maxTreeBytes
				t.nodes = append(t.nodes, f.node)
				names[idx] = f.name
			}
			k := kid{start: int32(f.start), end: int32(end), node: idx, counted: true} // #nosec G115 -- see maxTreeBytes
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				root = int(idx)
			} else {
				p := &stack[len(stack)-1]
				p.kids = append(p.kids, k)
			}
		default:
			if len(stack) > 0 && stack[len(stack)-1].text < 0 {
				stack[len(stack)-1].text = start
			}
		}
	}
}
