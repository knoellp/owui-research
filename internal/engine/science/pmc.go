package science

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
)

// PMC opens articles of PubMed Central.
type PMC struct{ PubMed *PubMed }

var pmcPath = regexp.MustCompile(`^(?:/pmc)?/articles/(?:PMC)?([1-9][0-9]{0,9})(?:/.*)?$`)

func pmcURL(number string) string { return "https://pmc.ncbi.nlm.nih.gov/articles/PMC" + number + "/" }

// Match implements engine.Opener.
func (*PMC) Match(u *url.URL) (string, bool) {
	if m := pmcPath.FindStringSubmatch(u.Path); m != nil {
		switch u.Hostname() {
		case "pmc.ncbi.nlm.nih.gov", "www.ncbi.nlm.nih.gov", "ncbi.nlm.nih.gov", "europepmc.org", "www.europepmc.org":
			// A PDF or a figure is something else.
			if !strings.Contains(u.Path, "/pdf") && !strings.Contains(u.Path, "/bin/") && !strings.Contains(u.Path, "/figure/") {
				return pmcURL(m[1]), true
			}
		}
	}
	return "", false
}

// Open implements engine.Opener.
func (p *PMC) Open(ctx context.Context, address string) (*engine.Document, error) {
	number := strings.Trim(strings.TrimPrefix(address, "https://pmc.ncbi.nlm.nih.gov/articles/PMC"), "/")
	body, err := p.PubMed.eutils(ctx, "pmc", "efetch", url.Values{"id": {number}, "retmode": {"xml"}})
	if err != nil {
		return nil, err
	}
	root, err := parseTree(body)
	if err != nil {
		return nil, unexpected(NCBIHost, err)
	}
	a := root.find("pmc-articleset", "article")
	if a.name == "" {
		return nil, notFound("PMC" + number)
	}
	return p.document(ctx, a, number), nil
}

// open licences allow the reuse of the text.
func openLicense(meta *node) (name string, ok bool) {
	meta.find("permissions").each("license", func(l *node) {
		text := l.inline()
		href := l.attr["href"]
		l.each("license_ref", func(r *node) { href += " " + r.inline() })
		l.each("ext-link", func(r *node) { href += " " + r.attr["href"] })
		lower := strings.ToLower(href + " " + text)
		if strings.Contains(lower, "creativecommons.org") || strings.Contains(lower, "public domain") || l.attr["license-type"] == "open-access" {
			ok = true
		}
		if name == "" {
			name = strings.TrimSpace(short(text, 300) + " " + l.attr["href"])
		}
	})
	return name, ok
}

var relatedNames = map[string]string{
	"retraction-forward": "Retracted in", "retracted-article": "Retraction of",
	"correction-forward": "Corrected in", "corrected-article": "Correction of",
	"concern-forward": "Expression of concern in", "object-of-concern": "Expression of concern for",
	"republished-article": "Republished from", "republication": "Republished in",
	"preprint": "Preprint",
}

func (p *PMC) document(ctx context.Context, a *node, number string) *engine.Document {
	meta := a.find("front", "article-meta")
	id := "PMC" + number
	ids := map[string]string{"pmcid": id}
	for _, n := range meta.all("article-id") {
		if t := n.attr["pub-id-type"]; t == "pmid" || t == "doi" {
			ids[t] = n.inline()
		}
	}
	var marks []string
	if ids["pmid"] != "" {
		// PubMed knows of retractions earlier than the full text.
		if hits, err := p.PubMed.summaries(ctx, []string{ids["pmid"]}); err == nil && len(hits) == 1 {
			marks = hits[0].Flags
		}
	}
	var related []string
	for _, r := range meta.all("related-article") {
		kind := r.attr["related-article-type"]
		name := relatedNames[kind]
		if name == "" {
			continue
		}
		target := r.attr["href"]
		if r.attr["ext-link-type"] == "doi" {
			target = "https://doi.org/" + target
		}
		related = append(related, "- "+name+": "+strings.TrimSpace(r.inline()+" "+target))
		if kind == "retraction-forward" {
			marks = appendNew(marks, "retracted")
		}
	}
	title := meta.find("title-group", "article-title").inline()
	if title == "" {
		title = id
	}
	license, open := openLicense(meta)
	body := a.find("body")
	full := open && len(body.kids) > 0

	var w jats
	fmt.Fprintf(&w.b, "# %s\n\n", title)
	for _, m := range marks {
		if m == "retracted" {
			w.b.WriteString("**This publication was retracted.**\n\n")
		}
	}
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&w.b, "- %s: %s\n", name, value)
		}
	}
	line("Authors", jatsAuthors(meta))
	line("Published in", jatsJournal(a.find("front", "journal-meta"), meta))
	line("PMID", ids["pmid"])
	if doi := ids["doi"]; doi != "" {
		line("DOI", doi+" (https://doi.org/"+doi+")")
	}
	line("PMCID", id)
	line("Article type", a.attr["article-type"])
	line("Flags", strings.Join(marks, ", "))
	line("License", license)
	if full {
		line("Content level", LevelFullText)
	} else {
		why := "The license does not allow the reuse of the text."
		if len(body.kids) == 0 {
			why = "PubMed Central does not provide the full text for automated access."
		}
		line("Content level", LevelAbstract+". This is not the full text. "+why+" It can be read at "+pmcURL(number))
	}
	for _, s := range meta.all("abstract") {
		title := titled(s)
		if title == "" {
			title = "Abstract"
		}
		w.heading(2, title)
		w.kids(s, 3)
	}
	if len(related) > 0 {
		w.heading(2, "Corrections and retractions")
		w.para(strings.Join(related, "\n"))
	}
	for _, k := range meta.all("kwd-group") {
		var words []string
		for _, n := range k.all("kwd") {
			words = append(words, n.inline())
		}
		if len(words) > 0 {
			w.heading(2, "Keywords")
			w.para(strings.Join(words, "; "))
		}
	}
	if full {
		w.kids(body, 2)
		if floats := a.find("floats-group"); len(floats.kids) > 0 {
			w.heading(2, "Figures and tables")
			w.kids(floats, 3)
		}
		w.kids(a.find("back"), 2)
	}
	return &engine.Document{Body: []byte(w.b.String()), Source: core.Source{
		Kind: core.KindArticle, Format: core.FormatMarkdown, Title: title, IDs: ids, CiteURL: pmcURL(number),
	}}
}

func appendNew(list []string, s string) []string {
	for _, have := range list {
		if have == s {
			return list
		}
	}
	return append(list, s)
}

func jatsAuthors(meta *node) string {
	var list []author
	for _, g := range meta.all("contrib-group") {
		for _, c := range g.all("contrib") {
			if t := c.attr["contrib-type"]; t != "" && t != "author" {
				continue
			}
			n := c.find("name")
			if n.name == "" {
				n = c.find("name-alternatives", "name")
			}
			if n.name != "" {
				list = append(list, author{Last: n.find("surname").inline(), Initials: n.find("given-names").inline()})
			} else if s := c.find("collab"); s.name != "" {
				// A group may contain its members.
				own := &node{}
				for _, k := range s.kids {
					if k.name != "contrib-group" {
						own.kids = append(own.kids, k)
					}
				}
				list = append(list, author{Collective: mixed(own.inline())})
			}
		}
	}
	return names(list)
}

func jatsJournal(journal, meta *node) string {
	title := journal.find("journal-title-group", "journal-title").inline()
	if title == "" {
		title = journal.find("journal-title").inline()
	}
	year := ""
	for _, d := range meta.all("pub-date") {
		if y := d.find("year").inline(); y != "" && (year == "" || y < year) {
			year = y
		}
	}
	s := title + ". " + year
	if v := meta.find("volume").inline(); v != "" {
		s += ";" + v
	}
	if v := meta.find("issue").inline(); v != "" {
		s += "(" + v + ")"
	}
	page := meta.find("elocation-id").inline()
	if first := meta.find("fpage").inline(); first != "" {
		page = first
		if last := meta.find("lpage").inline(); last != "" && last != first {
			page += "-" + last
		}
	}
	if page != "" {
		s += ":" + page
	}
	return strings.Trim(s, ". ")
}
