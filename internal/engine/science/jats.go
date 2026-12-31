package science

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

const maxDepth = 200

// node is an element or, without a name, text.
type node struct {
	name, text string
	attr       map[string]string
	kids       []*node
}

func parseTree(b []byte) (*node, error) {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Entity = xml.HTMLEntity
	root := &node{}
	stack := []*node{root}
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		top := stack[len(stack)-1]
		switch tok := tok.(type) {
		case xml.StartElement:
			if len(stack) > maxDepth {
				return nil, errors.New("nested too deeply")
			}
			n := &node{name: tok.Name.Local, attr: map[string]string{}}
			for _, a := range tok.Attr {
				n.attr[a.Name.Local] = a.Value
			}
			top.kids = append(top.kids, n)
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			top.kids = append(top.kids, &node{text: string(tok)})
		}
	}
}

// find follows a path of element names and returns the first match, or an
// empty node.
func (n *node) find(path ...string) *node {
	for _, name := range path {
		i := slices.IndexFunc(n.kids, func(k *node) bool { return k.name == name })
		if i < 0 {
			return &node{}
		}
		n = n.kids[i]
	}
	return n
}

func (n *node) all(name string) []*node {
	var out []*node
	for _, k := range n.kids {
		if k.name == name {
			out = append(out, k)
		}
	}
	return out
}

// each calls f for all elements with a name, at any depth.
func (n *node) each(name string, f func(*node)) {
	for _, k := range n.kids {
		if k.name == name {
			f(k)
		}
		k.each(name, f)
	}
}

// inline returns the text of a node on one line.
func (n *node) inline() string {
	var b strings.Builder
	n.write(&b)
	return strings.Join(strings.Fields(b.String()), " ")
}

func (n *node) write(b *strings.Builder) {
	switch n.name {
	case "":
		if len(n.kids) == 0 {
			b.WriteString(n.text)
			return
		}
	case "graphic", "inline-graphic", "media", "object-id", "annotation":
		return
	case "sup":
		b.WriteByte('^')
	case "break":
		b.WriteByte(' ')
	case "tex-math":
		b.WriteString(texMath(n))
		return
	case "alternatives":
		// Several forms of the same formula.
		for _, name := range []string{"tex-math", "math", "textual-form"} {
			if k := n.find(name); k.name != "" {
				k.write(b)
				return
			}
		}
	}
	for _, k := range n.kids {
		k.write(b)
	}
	switch n.name {
	case "ext-link", "uri":
		if href := n.attr["href"]; strings.HasPrefix(href, "http") && !strings.Contains(b.String(), href) {
			b.WriteString(" (" + href + ")")
		}
	case "td", "th", "p", "title", "label", "surname", "source", "year", "article-title", "person-group":
		b.WriteByte(' ')
	}
}

// texMath removes the LaTeX document that surrounds the formula.
func texMath(n *node) string {
	var b strings.Builder
	for _, k := range n.kids {
		b.WriteString(k.text)
	}
	s := b.String()
	if _, inner, ok := strings.Cut(s, `\begin{document}`); ok {
		s, _, _ = strings.Cut(inner, `\end{document}`)
	}
	return " " + strings.TrimSpace(s) + " "
}

// jats writes the body of an article as Markdown.
type jats struct{ b strings.Builder }

func (w *jats) para(s string) {
	if s != "" {
		w.b.WriteString("\n" + s + "\n")
	}
}

func (w *jats) heading(level int, s string) {
	if s != "" {
		w.para(strings.Repeat("#", min(level, 6)) + " " + s)
	}
}

func titled(n *node) string {
	return strings.TrimSpace(n.find("label").inline() + " " + n.find("title").inline())
}

// blocks are elements that end a paragraph they are in.
var blocks = []string{
	"p", "sec", "list", "def-list", "table-wrap", "table-wrap-group", "fig", "fig-group", "disp-formula", "disp-formula-group", "disp-quote", "boxed-text",
	"preformat", "code", "statement", "verse-group", "ack", "app", "app-group", "fn-group", "glossary", "notes", "ref-list", "supplementary-material",
}

func (w *jats) kids(n *node, level int) {
	inline := &node{}
	flush := func() {
		w.para(inline.inline())
		inline = &node{}
	}
	for _, k := range n.kids {
		switch {
		case slices.Contains(blocks, k.name):
			flush()
			w.block(k, level)
		case k.name == "title" || k.name == "label" || k.name == "sec-meta":
		default:
			inline.kids = append(inline.kids, k)
		}
	}
	flush()
}

func (w *jats) block(n *node, level int) {
	switch n.name {
	case "sec", "app", "glossary", "boxed-text", "statement", "notes", "fn-group", "ack", "app-group":
		title := titled(n)
		if title == "" {
			title = map[string]string{"ack": "Acknowledgements", "fn-group": "Notes", "notes": "Notes", "app-group": "Appendices"}[n.name]
		}
		w.heading(level, title)
		if n.name == "fn-group" {
			for _, f := range n.all("fn") {
				w.para("- " + f.inline())
			}
			return
		}
		if title != "" {
			level++
		}
		w.kids(n, level)
	case "list":
		w.b.WriteByte('\n')
		w.list(n, "")
	case "def-list":
		w.b.WriteByte('\n')
		for _, i := range n.all("def-item") {
			fmt.Fprintf(&w.b, "- %s: %s\n", i.find("term").inline(), i.find("def").inline())
		}
	case "table-wrap":
		w.caption(n, "Table")
		n.each("table", w.table)
		w.para(n.find("table-wrap-foot").inline())
	case "fig":
		w.caption(n, "Figure")
	case "supplementary-material":
		w.caption(n, "Supplement")
	case "ref-list":
		w.references(n, level)
	case "preformat", "code":
		w.para("```\n" + n.raw() + "\n```")
	case "disp-quote":
		w.para("> " + n.inline())
	default: // p, groups and formulas
		w.kids(n, level)
	}
}

func (n *node) raw() string {
	var b strings.Builder
	b.WriteString(n.text)
	for _, k := range n.kids {
		b.WriteString(k.raw())
	}
	return b.String()
}

func (w *jats) caption(n *node, what string) {
	label := strings.TrimRight(n.find("label").inline(), ".: ")
	if label == "" {
		label = what
	}
	text := []string{"**" + label + ".**"}
	for _, k := range n.find("caption").kids {
		if s := k.inline(); s != "" {
			text = append(text, s)
		}
	}
	for _, p := range n.all("p") {
		text = append(text, p.inline())
	}
	w.para(strings.Join(text, " "))
}

func (w *jats) list(n *node, indent string) {
	for i, item := range n.all("list-item") {
		mark := "- "
		if n.attr["list-type"] == "order" {
			mark = strconv.Itoa(i+1) + ". "
		}
		text, nested := &node{}, []*node{}
		for _, k := range item.kids {
			switch k.name {
			case "list":
				nested = append(nested, k)
			case "p":
				own := &node{name: "p"}
				for _, pk := range k.kids {
					if pk.name == "list" {
						nested = append(nested, pk)
					} else {
						own.kids = append(own.kids, pk)
					}
				}
				text.kids = append(text.kids, own)
			case "label":
			default:
				text.kids = append(text.kids, k)
			}
		}
		w.b.WriteString(indent + mark + text.inline() + "\n")
		for _, l := range nested {
			w.list(l, indent+"  ")
		}
	}
}

const maxColumns = 60

// table writes all rows with the same number of columns. A cell that spans
// several rows or columns is repeated, so that every row can be read alone.
func (w *jats) table(t *node) {
	var rows [][]string
	carry := map[int]struct { // by column
		text string
		left int
	}{}
	head := 0
	var walk func(n *node, inHead bool)
	walk = func(n *node, inHead bool) {
		for _, k := range n.kids {
			switch k.name {
			case "thead":
				walk(k, true)
			case "tbody", "tfoot":
				walk(k, false)
			case "tr":
				var row []string
				fill := func() {
					for len(row) < maxColumns {
						c, ok := carry[len(row)]
						if !ok || c.left == 0 {
							return
						}
						c.left--
						carry[len(row)] = c
						row = append(row, c.text)
					}
				}
				for _, cell := range k.kids {
					if cell.name != "td" && cell.name != "th" {
						continue
					}
					fill()
					text := strings.ReplaceAll(cell.inline(), "|", `\|`)
					for range span(cell, "colspan") {
						if len(row) >= maxColumns {
							break
						}
						if down := span(cell, "rowspan"); down > 1 {
							carry[len(row)] = struct {
								text string
								left int
							}{text, down - 1}
						}
						row = append(row, text)
					}
				}
				fill()
				rows = append(rows, row)
				if inHead {
					head = len(rows)
				}
			}
		}
	}
	walk(t, false)
	width := 0
	for _, r := range rows {
		width = max(width, len(r))
	}
	if width == 0 {
		return
	}
	w.b.WriteByte('\n')
	line := func(cells []string) {
		w.b.WriteString("| " + strings.Join(append(slices.Clone(cells), make([]string, width-len(cells))...), " | ") + " |\n")
	}
	rule := func() { w.b.WriteString(strings.Repeat("| --- ", width) + "|\n") }
	if head == 0 {
		line(nil)
		rule()
	}
	for i, r := range rows {
		line(r)
		if i == 0 && head > 0 {
			rule()
		}
	}
}

func span(n *node, name string) int {
	i, err := strconv.Atoi(n.attr[name])
	if err != nil {
		return 1
	}
	return min(max(i, 1), 500)
}

func (w *jats) references(n *node, level int) {
	title := titled(n)
	if title == "" {
		title = "References"
	}
	w.heading(level, title)
	w.b.WriteByte('\n')
	for i, r := range n.all("ref") {
		label := strings.Trim(r.find("label").inline(), ".[] ")
		if label == "" {
			label = strconv.Itoa(i + 1)
		}
		var text []string
		for _, k := range r.kids {
			if k.name != "label" && k.name != "" {
				if s := k.inline(); s != "" {
					text = append(text, s)
				}
			}
		}
		fmt.Fprintf(&w.b, "- [%s] %s\n", label, strings.Join(text, " "))
	}
	for _, k := range n.all("ref-list") {
		w.references(k, level+1)
	}
}
