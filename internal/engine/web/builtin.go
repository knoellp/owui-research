package web

import (
	"bytes"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"codeberg.org/readeck/go-readability/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/knoellp/owui-research/internal/core"
)

// articleShare is the part of the page text the article extraction has to
// keep. Below that the page is probably not an article, for example an index
// or a reference page, and the cleaned page is used instead.
const articleShare = 0.5

func newConverter() *converter.Converter {
	return converter.NewConverter(converter.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(commonmark.WithListEndComment(false)),
		strikethrough.NewStrikethroughPlugin(),
		table.NewTablePlugin(
			table.WithHeaderPromotion(true),
			table.WithSpanCellBehavior(table.SpanBehaviorMirror),
			table.WithNewlineBehavior(table.NewlineBehaviorPreserve),
			table.WithCellPaddingBehavior(table.CellPaddingBehaviorMinimal),
		),
	))
}

// builtin extracts the main content without a browser.
func builtin(body []byte, page *url.URL) (*Page, *core.Error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, &core.Error{Code: core.CodeUnsupportedType, Message: "the HTML cannot be parsed", Err: err}
	}
	if problem := assess(doc); problem != nil {
		return nil, problem
	}
	resolveLinks(doc, page)
	clean(doc)

	var title, author, published string
	var article *html.Node
	parser := readability.NewParser()
	parser.KeepClasses = true                                  // they name the language of code blocks
	if a, err := parser.ParseDocument(doc, page); err == nil { // works on a copy
		title, author, article = oneLine(a.Title()), oneLine(a.Byline()), a.Node
		if t, err := a.PublishedTime(); err == nil {
			published = t.Format("2006-01-02")
		}
	}
	if title == "" {
		title = titleOf(doc)
	}
	title = heading(doc, title)
	content := mainNode(doc)
	if article != nil && float64(measure(article).plain) >= articleShare*float64(measure(content).plain) {
		content = article
	}
	simplify(content)

	md, err := newConverter().ConvertNode(content)
	if err != nil {
		return nil, &core.Error{Code: core.CodeUnsupportedType, Message: "the HTML cannot be converted", Err: err}
	}
	md = bytes.TrimSpace(md)
	if len(md) == 0 {
		return nil, &core.Error{Code: core.CodeEmptyContent, Message: "the page has no readable content"}
	}

	var out bytes.Buffer
	if title != "" && !startsWithTitle(md, title) {
		out.WriteString("# " + title + "\n\n")
	}
	if author != "" && utf8.RuneCountInString(author) <= 200 {
		out.WriteString("Author: " + author + "\n\n")
	}
	if published != "" {
		out.WriteString("Published: " + published + "\n\n")
	}
	out.Write(md)
	out.WriteByte('\n')
	return &Page{Title: title, Markdown: out.Bytes()}, nil
}

func startsWithTitle(md []byte, title string) bool {
	first, _, _ := strings.Cut(string(md), "\n")
	return strings.HasPrefix(first, "# ") && strings.EqualFold(strings.TrimSpace(first[2:]), title)
}

// heading prefers the only h1 of a page if the title just adds a site name.
func heading(doc *html.Node, title string) string {
	var all []string
	walk(doc, func(n *html.Node) bool {
		if n.DataAtom == atom.H1 {
			var b strings.Builder
			walk(n, func(c *html.Node) bool {
				if c.Type == html.TextNode {
					b.WriteString(c.Data)
				}
				return true
			})
			all = append(all, oneLine(b.String()))
		}
		return true
	})
	if len(all) == 1 && utf8.RuneCountInString(all[0]) > 3 && strings.HasPrefix(title, all[0]) {
		return all[0]
	}
	return title
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// walk visits n and its descendants until f returns false for a node.
func walk(n *html.Node, f func(*html.Node) bool) {
	if !f(n) {
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, f)
	}
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, name string) bool {
	for _, a := range n.Attr {
		if a.Key == name {
			return true
		}
	}
	return false
}

func titleOf(doc *html.Node) string {
	var title string
	walk(doc, func(n *html.Node) bool {
		if n.DataAtom == atom.Svg {
			return false // has its own title element
		}
		if n.DataAtom == atom.Title && title == "" && n.FirstChild != nil {
			title = oneLine(n.FirstChild.Data)
		}
		return title == ""
	})
	return title
}

// invisible elements never contain readable text.
func invisible(n *html.Node) bool {
	switch n.DataAtom {
	case atom.Head, atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Iframe, atom.Svg, atom.Object, atom.Canvas:
		return true
	}
	return n.Type == html.ElementNode && hasAttr(n, "hidden")
}

type size struct {
	plain int // characters outside links
	links int
}

func measure(n *html.Node) (s size) {
	var visit func(*html.Node, bool)
	visit = func(n *html.Node, link bool) {
		if invisible(n) {
			return
		}
		if n.Type == html.TextNode {
			c := utf8.RuneCountInString(oneLine(n.Data))
			if link {
				s.links += c
			} else {
				s.plain += c
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c, link || n.DataAtom == atom.A)
		}
	}
	visit(n, false)
	return s
}

var bannerName = regexp.MustCompile(`(?i)(^|[-_ ])(cookie|consent|onetrust|cookiebot|gdpr)`)

// clean removes everything around the content.
func clean(doc *html.Node) {
	var remove []*html.Node
	var visit func(*html.Node, bool)
	visit = func(n *html.Node, content bool) {
		if n.Type == html.CommentNode {
			remove = append(remove, n)
			return
		}
		if n.DataAtom == atom.Head {
			return // holds the metadata
		}
		if n.Type == html.ElementNode && n.DataAtom != atom.Html && n.DataAtom != atom.Body {
			drop := invisible(n) || attr(n, "aria-hidden") == "true"
			switch n.DataAtom {
			case atom.Nav, atom.Button, atom.Input, atom.Select, atom.Textarea, atom.Dialog:
				drop = true
			case atom.Header, atom.Footer, atom.Aside:
				drop = drop || !content
			}
			switch attr(n, "role") {
			case "navigation", "banner", "contentinfo", "search", "dialog", "alertdialog":
				drop = true
			}
			if !content && (bannerName.MatchString(attr(n, "id")) || bannerName.MatchString(attr(n, "class"))) {
				drop = true
			}
			if drop {
				remove = append(remove, n)
				return
			}
		}
		content = content || n.DataAtom == atom.Main || n.DataAtom == atom.Article || attr(n, "role") == "main"
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c, content)
		}
	}
	visit(doc, false)
	for _, n := range remove {
		n.Parent.RemoveChild(n)
	}
}

// mainNode returns the main element if it holds a good part of the text.
func mainNode(doc *html.Node) *html.Node {
	body := doc
	var main *html.Node
	walk(doc, func(n *html.Node) bool {
		if n.DataAtom == atom.Body {
			body = n
		}
		if main == nil && (n.DataAtom == atom.Main || attr(n, "role") == "main") {
			main = n
		}
		return main == nil
	})
	if main != nil && measure(main).plain*2 >= measure(body).plain {
		return main
	}
	return body
}

// resolveLinks makes links absolute and removes those that lead nowhere.
func resolveLinks(doc *html.Node, page *url.URL) {
	base := page
	walk(doc, func(n *html.Node) bool {
		if n.DataAtom == atom.Base && base == page {
			if u, err := page.Parse(attr(n, "href")); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
				base = u
			}
		}
		return true
	})
	walk(doc, func(n *html.Node) bool {
		if n.Type != html.ElementNode {
			return true
		}
		kept := n.Attr[:0]
		for _, a := range n.Attr {
			if a.Key == "href" || a.Key == "src" {
				u, err := base.Parse(strings.TrimSpace(a.Val))
				if err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "mailto") {
					continue
				}
				a.Val = u.String()
			}
			if a.Key == "title" && n.DataAtom != atom.Abbr {
				continue // tooltips repeat the text
			}
			kept = append(kept, a)
		}
		n.Attr = kept
		return true
	})
}

// simplify removes images without a description, reduces images in links to
// their description, removes links without text or address, and marks
// superscripts.
func simplify(n *html.Node) {
	var images, links, raised []*html.Node
	walk(n, func(c *html.Node) bool {
		switch c.DataAtom {
		case atom.Img:
			images = append(images, c)
		case atom.A:
			links = append(links, c)
		case atom.Sup:
			raised = append(raised, c)
		}
		return true
	})
	for _, c := range images {
		if c.Parent == nil {
			continue
		}
		alt := oneLine(attr(c, "alt"))
		if alt != "" && attr(c, "src") != "" && !insideLink(c) {
			continue
		}
		if alt != "" {
			c.Parent.InsertBefore(&html.Node{Type: html.TextNode, Data: alt}, c)
		}
		c.Parent.RemoveChild(c)
	}
	for _, c := range raised {
		// Markdown has no superscript, and 10<sup>3</sup> must not become 103.
		text := ""
		walk(c, func(n *html.Node) bool {
			if n.Type == html.TextNode {
				text += n.Data
			}
			return true
		})
		if text = strings.TrimSpace(text); text != "" && !strings.HasPrefix(text, "[") {
			c.InsertBefore(&html.Node{Type: html.TextNode, Data: "^"}, c.FirstChild)
		}
	}
	for _, c := range links {
		if c.Parent == nil {
			continue
		}
		s := measure(c)
		switch {
		case s.plain+s.links == 0:
			c.Parent.RemoveChild(c)
		case attr(c, "href") == "":
			for c.FirstChild != nil {
				child := c.FirstChild
				c.RemoveChild(child)
				c.Parent.InsertBefore(child, c)
			}
			c.Parent.RemoveChild(c)
		}
	}
}

func insideLink(n *html.Node) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.DataAtom == atom.A {
			return true
		}
	}
	return false
}
