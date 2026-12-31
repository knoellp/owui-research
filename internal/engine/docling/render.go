package docling

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
)

// document is the part of a DoclingDocument that is used. Its Markdown export
// has no page numbers and skips empty pages, so only this format tells on
// which page something is.
type document struct {
	Name       string              `json:"name"`
	Body       item                `json:"body"`
	Texts      []item              `json:"texts"`
	Tables     []item              `json:"tables"`
	Pictures   []item              `json:"pictures"`
	Groups     []item              `json:"groups"`
	KeyValues  []item              `json:"key_value_items"`
	Forms      []item              `json:"form_items"`
	Regions    []item              `json:"field_regions"`
	FieldItems []item              `json:"field_items"`
	Pages      map[string]struct{} `json:"pages"`
}

type ref struct {
	Ref string `json:"$ref"`
}

type item struct {
	Children []ref  `json:"children"`
	Layer    string `json:"content_layer"`
	Label    string `json:"label"`
	Prov     []struct {
		Page int `json:"page_no"`
	} `json:"prov"`
	Text       string `json:"text"`
	Orig       string `json:"orig"`
	Link       string `json:"hyperlink"`
	Level      int    `json:"level"`
	Enumerated bool   `json:"enumerated"`
	Marker     string `json:"marker"`
	Captions   []ref  `json:"captions"`
	Footnotes  []ref  `json:"footnotes"`
	Data       struct {
		Rows  int    `json:"num_rows"`
		Cols  int    `json:"num_cols"`
		Cells []cell `json:"table_cells"`
	} `json:"data"`
	Graph struct {
		Cells []struct {
			Text string `json:"text"`
		} `json:"cells"`
	} `json:"graph"`
}

type cell struct {
	Text     string `json:"text"`
	Row      int    `json:"start_row_offset_idx"`
	RowEnd   int    `json:"end_row_offset_idx"`
	Col      int    `json:"start_col_offset_idx"`
	ColEnd   int    `json:"end_col_offset_idx"`
	IsHeader bool   `json:"column_header"`
}

const (
	maxDepth = 50
	maxPages = 100_000
	maxCells = 200_000
)

type renderer struct {
	doc    *document
	b      strings.Builder
	seen   map[string]bool
	page   int // the last page with a marker
	pages  int
	list   bool // the last block is a list item
	title  string
	titled bool // the title is marked as such
	text   bool // there is any content
}

// render returns nil if the document has no text.
func (d *document) render() *Document {
	r := &renderer{doc: d, seen: map[string]bool{}}
	for no := range d.Pages {
		if n, err := strconv.Atoi(no); err == nil && n <= maxPages {
			r.pages = max(r.pages, n)
		}
	}
	r.children(&d.Body, 0, 0)
	if !r.text {
		return nil
	}
	if r.page == 0 {
		r.pages = 0 // page numbers without content on them are of no use
	}
	r.turn(r.pages)
	return &Document{Title: r.title, Markdown: []byte(strings.TrimLeft(r.b.String(), "\n")), Pages: r.pages}
}

func (r *renderer) find(name string) *item {
	kind, no, _ := strings.Cut(strings.TrimPrefix(name, "#/"), "/")
	i, err := strconv.Atoi(no)
	if err != nil || r.seen[name] {
		return nil
	}
	list := map[string][]item{
		"texts": r.doc.Texts, "tables": r.doc.Tables, "pictures": r.doc.Pictures, "groups": r.doc.Groups,
		"key_value_items": r.doc.KeyValues, "form_items": r.doc.Forms, "field_regions": r.doc.Regions, "field_items": r.doc.FieldItems,
	}[kind]
	if i < 0 || i >= len(list) {
		return nil
	}
	r.seen[name] = true
	return &list[i]
}

func (r *renderer) children(it *item, depth, indent int) {
	if depth > maxDepth {
		return
	}
	for _, c := range it.Children {
		if child := r.find(c.Ref); child != nil {
			r.item(child, depth+1, indent)
		}
	}
}

// turn writes the markers up to a page, those of empty pages included.
func (r *renderer) turn(page int) {
	for r.page < min(page, r.pages) {
		r.page++
		r.b.WriteString("\n" + core.PageMarker(r.page) + "\n")
		r.list = false
	}
}

func (r *renderer) block(s string) {
	if s == "" {
		return
	}
	r.b.WriteString("\n" + s + "\n")
	r.list, r.text = false, true
}

var lineStart = regexp.MustCompile(`^(#{1,6}\s|` + "```" + `|~~~)`)

// inline returns text on one line that cannot be taken for a heading, a code
// fence or a page marker.
func inline(s string) string {
	s = strings.ReplaceAll(strings.Join(strings.Fields(s), " "), "<!--", "&lt;!--")
	if lineStart.MatchString(s) {
		return `\` + s
	}
	return s
}

func (it *item) content() string {
	s := it.Text
	if strings.TrimSpace(s) == "" {
		s = it.Orig
	}
	s = inline(s)
	if s != "" && strings.HasPrefix(it.Link, "http") && !strings.ContainsAny(it.Link, " ()<>\n") {
		return "[" + s + "](" + it.Link + ")"
	}
	return s
}

func (r *renderer) item(it *item, depth, indent int) {
	switch it.Layer {
	case "furniture", "background", "invisible":
		return // such as running headers and page numbers
	}
	if len(it.Prov) > 0 {
		r.turn(it.Prov[0].Page)
	}
	text := it.content()
	switch it.Label {
	case "title", "section_header", "field_heading":
		if text != "" {
			level := 1
			if it.Label != "title" {
				level = min(max(it.Level, 1)+1, 6)
			}
			// The title of a PDF is usually an ordinary heading.
			if r.title == "" || (level == 1 && !r.titled) {
				r.title, r.titled = strings.TrimPrefix(text, `\`), level == 1
			}
			r.block(strings.Repeat("#", level) + " " + strings.TrimPrefix(text, `\`))
		}
	case "list_item":
		mark := "-"
		if it.Enumerated && it.Marker != "" {
			mark = inline(it.Marker)
		}
		if text == "" {
			text = r.joined(it, depth) // the text is in the children
		}
		if text != "" {
			if !r.list {
				r.b.WriteByte('\n')
			}
			r.b.WriteString(strings.Repeat("  ", indent) + mark + " " + text + "\n")
			r.list, r.text = true, true
		}
		r.children(it, depth, indent+1)
		return
	case "list", "ordered_list":
		r.children(it, depth, indent)
		return
	case "inline":
		r.block(r.joined(it, depth))
		return
	case "code":
		if code := strings.ReplaceAll(it.Text, "```", "'''"); strings.TrimSpace(code) != "" {
			r.block("```\n" + strings.ReplaceAll(strings.Trim(code, "\r\n"), "<!-- page", "<!-- Page") + "\n```")
		}
	case "formula":
		if text != "" {
			r.block("$$" + text + "$$")
		}
	case "checkbox_selected":
		r.block("[x] " + text)
	case "checkbox_unselected":
		r.block("[ ] " + text)
	case "table", "document_index":
		r.block(r.caption(it, "Table"))
		r.table(it)
		r.block(r.notes(it))
		return // rich cells are children, and their text is in the table
	case "picture", "chart":
		// The text inside a picture is mostly noise, such as axis labels.
		if s := r.caption(it, "Figure"); s != "" {
			r.block(s)
		} else {
			r.b.WriteString("\n[Figure]\n")
			r.list = false
		}
		r.block(r.notes(it))
		return
	case "key_value_region", "form":
		for _, c := range it.Graph.Cells {
			if s := inline(c.Text); s != "" {
				r.block(s)
			}
		}
	default:
		r.block(text)
	}
	r.children(it, depth, indent)
}

// joined returns the text of all children on one line.
func (r *renderer) joined(it *item, depth int) string {
	if depth > maxDepth {
		return ""
	}
	var out []string
	for _, c := range it.Children {
		if len(r.doc.Groups) > 0 && strings.HasPrefix(c.Ref, "#/groups/") {
			if i, err := strconv.Atoi(c.Ref[len("#/groups/"):]); err != nil || i < 0 || i >= len(r.doc.Groups) || r.doc.Groups[i].Label != "inline" {
				continue // a nested list follows on its own lines
			}
		}
		child := r.find(c.Ref)
		if child == nil {
			continue
		}
		if len(child.Prov) > 0 && len(out) == 0 {
			r.turn(child.Prov[0].Page)
		}
		s := child.content()
		if s == "" {
			s = r.joined(child, depth+1)
		}
		if s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

func (r *renderer) refs(list []ref) string {
	var out []string
	for _, c := range list {
		if it := r.find(c.Ref); it != nil {
			if s := it.content(); s != "" {
				out = append(out, s)
			}
		}
	}
	return strings.Join(out, " ")
}

var numbered = regexp.MustCompile(`^(?i:table|figure|fig\.|tabelle|abbildung|abb\.) ?[0-9]`)

func (r *renderer) caption(it *item, what string) string {
	if s := r.refs(it.Captions); numbered.MatchString(s) {
		return "**" + s + "**"
	} else if s != "" {
		return "**" + what + ":** " + s
	}
	return ""
}

func (r *renderer) notes(it *item) string { return r.refs(it.Footnotes) }

// table repeats the text of a cell that spans several rows or columns, so that
// every row can be read alone.
func (r *renderer) table(it *item) {
	rows, cols := it.Data.Rows, it.Data.Cols
	if rows <= 0 || cols <= 0 || rows > maxCells || cols > maxCells/rows {
		return
	}
	grid := make([][]string, rows)
	for i := range grid {
		grid[i] = make([]string, cols)
	}
	header, any := false, false
	for _, c := range it.Data.Cells {
		text := strings.ReplaceAll(strings.TrimPrefix(inline(c.Text), `\`), "|", `\|`)
		any = any || text != ""
		header = header || (c.IsHeader && c.Row == 0)
		for y := max(c.Row, 0); y < min(max(c.RowEnd, c.Row+1), rows); y++ {
			for x := max(c.Col, 0); x < min(max(c.ColEnd, c.Col+1), cols); x++ {
				grid[y][x] = text
			}
		}
	}
	if !any {
		return
	}
	var b strings.Builder
	line := func(cells []string) { b.WriteString("| " + strings.Join(cells, " | ") + " |\n") }
	if !header {
		line(make([]string, cols))
		b.WriteString(strings.Repeat("| --- ", cols) + "|\n")
	}
	for i, row := range grid {
		line(row)
		if i == 0 && header {
			b.WriteString(strings.Repeat("| --- ", cols) + "|\n")
		}
	}
	r.block(strings.TrimSuffix(b.String(), "\n"))
}
