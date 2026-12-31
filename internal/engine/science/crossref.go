package science

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
)

const (
	// CrossrefHost serves the REST API of Crossref.
	CrossrefHost = "api.crossref.org"
	// CrossrefRate is the number of searches per second without registration.
	CrossrefRate = 1

	crossrefMaxHits = 10000
)

// Crossref searches the metadata of all Crossref members.
type Crossref struct {
	Fetch    Fetcher
	Email    string // optional
	PageSize int
}

// Name implements Searcher.
func (*Crossref) Name() string { return "crossref" }

type crossrefDate struct {
	Parts [][]int `json:"date-parts"`
}

func (d crossrefDate) year() int {
	if len(d.Parts) > 0 && len(d.Parts[0]) > 0 {
		return d.Parts[0][0]
	}
	return 0
}

type crossrefUpdate struct {
	DOI     string       `json:"DOI"`
	Type    string       `json:"type"`
	Label   string       `json:"label"`
	Updated crossrefDate `json:"updated"`
}

type crossrefWork struct {
	DOI     string   `json:"DOI"`
	Title   []string `json:"title"`
	Type    string   `json:"type"`
	Subtype string   `json:"subtype"`
	Journal []string `json:"container-title"`
	Authors []struct {
		Given  string `json:"given"`
		Family string `json:"family"`
		Name   string `json:"name"`
	} `json:"author"`
	Published crossrefDate     `json:"published"`
	Issued    crossrefDate     `json:"issued"`
	Volume    string           `json:"volume"`
	Issue     string           `json:"issue"`
	Page      string           `json:"page"`
	Publisher string           `json:"publisher"`
	Abstract  string           `json:"abstract"`
	Cited     int              `json:"is-referenced-by-count"`
	UpdatedBy []crossrefUpdate `json:"updated-by"`
	UpdateTo  []crossrefUpdate `json:"update-to"`
	License   []struct {
		URL string `json:"URL"`
	} `json:"license"`
	Resource struct {
		Primary struct {
			URL string `json:"URL"`
		} `json:"primary"`
	} `json:"resource"`
}

func (w *crossrefWork) title() string {
	if len(w.Title) == 0 {
		return ""
	}
	return plain(w.Title[0])
}

func (w *crossrefWork) year() int {
	if y := w.Published.year(); y > 0 {
		return y
	}
	return w.Issued.year()
}

func (w *crossrefWork) flags() []string {
	var out []string
	if strings.HasPrefix(strings.ToUpper(w.title()), "RETRACTED") {
		out = append(out, "retracted")
	}
	for _, u := range w.UpdatedBy {
		switch u.Type {
		case "retraction", "withdrawal", "removal", "partial_retraction":
			out = appendNew(out, "retracted")
		case "correction", "corrigendum", "erratum":
			out = appendNew(out, "corrected")
		case "expression_of_concern":
			out = appendNew(out, "expression_of_concern")
		}
	}
	if slices.ContainsFunc(w.UpdateTo, func(u crossrefUpdate) bool { return u.Type == "retraction" }) {
		out = append(out, "retraction_notice")
	}
	if w.Type == "posted-content" {
		out = append(out, "preprint")
	}
	return out
}

func (c *Crossref) get(ctx context.Context, path string, params url.Values, out any) error {
	if c.Email != "" {
		params.Set("mailto", c.Email)
	}
	resp, err := c.Fetch.Get(ctx, "https://"+CrossrefHost+path+"?"+params.Encode())
	if err != nil {
		return err
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return unexpected(CrossrefHost, err)
	}
	return nil
}

func noTypes(q Query, source, supported string) error {
	if len(q.Types) == 0 {
		return nil
	}
	return core.Invalid("source " + source + " cannot filter by these types" + supported + "; use pubmed or europepmc")
}

// Search implements Searcher.
func (c *Crossref) Search(ctx context.Context, q Query) (*Results, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	if err := noTypes(q, "crossref", ""); err != nil {
		return nil, err
	}
	offset := (q.Page - 1) * c.PageSize
	if offset+c.PageSize > crossrefMaxHits {
		return nil, core.Invalid(fmt.Sprintf("Crossref returns only the first %d hits; narrow the search", crossrefMaxHits))
	}
	params := url.Values{"query": {q.Text}, "rows": {strconv.Itoa(c.PageSize)}, "offset": {strconv.Itoa(offset)}}
	var filter []string
	if q.YearFrom > 0 {
		filter = append(filter, fmt.Sprintf("from-pub-date:%d", q.YearFrom))
	}
	if q.YearTo > 0 {
		filter = append(filter, fmt.Sprintf("until-pub-date:%d", q.YearTo))
	}
	if len(filter) > 0 {
		params.Set("filter", strings.Join(filter, ","))
	}
	if q.Sort == SortDate {
		params.Set("sort", "published")
		params.Set("order", "desc")
	}
	var r struct {
		Message struct {
			Total int            `json:"total-results"`
			Items []crossrefWork `json:"items"`
		} `json:"message"`
	}
	if err := c.get(ctx, "/works", params, &r); err != nil {
		return nil, err
	}
	out := &Results{Total: r.Message.Total, ExecutedQuery: q.Text, Hits: []Hit{},
		Note: "Crossref matches any of the words and knows no operators; the first hits fit best"}
	for _, w := range r.Message.Items {
		h := Hit{
			DOI: w.DOI, Title: w.title(), Year: w.year(), PubTypes: []string{w.Type}, Flags: w.flags(), CitedBy: w.Cited,
			OpenURL: doiURL(w.DOI), ContentLevel: LevelHit,
		}
		if len(w.Journal) > 0 {
			h.Journal = plain(w.Journal[0])
		}
		if len(w.Authors) > 0 {
			a := w.Authors[0]
			h.FirstAuthor = strings.TrimSpace(a.Family + " " + a.Given + a.Name)
		}
		out.Hits = append(out.Hits, h)
	}
	return out, nil
}

// document returns a work as Markdown.
func (c *Crossref) document(ctx context.Context, doi string) (*engine.Document, error) {
	var r struct {
		Message crossrefWork `json:"message"`
	}
	if err := c.get(ctx, "/works/"+url.PathEscape(doi), url.Values{}, &r); err != nil {
		if e := core.AsError(err); e.HTTPStatus == http.StatusNotFound {
			return nil, notFound("DOI " + doi + " at Crossref")
		}
		return nil, err
	}
	w := r.Message
	var b strings.Builder
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&b, "- %s: %s\n", name, value)
		}
	}
	title := w.title()
	if title == "" {
		title = doi
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	marks := w.flags()
	if slices.Contains(marks, "retracted") {
		b.WriteString("**This publication was retracted.**\n\n")
	}
	var authors []author
	for _, a := range w.Authors {
		authors = append(authors, author{Last: a.Family, Initials: a.Given, Collective: mixed(a.Name)})
	}
	journal := ""
	if len(w.Journal) > 0 {
		journal = plain(w.Journal[0])
	}
	where := strings.Trim(fmt.Sprintf("%s. %d;%s(%s):%s", journal, w.year(), w.Volume, w.Issue, w.Page), ". ;:()")
	line("Authors", names(authors))
	line("Published in", strings.NewReplacer("()", "", ";:", ":").Replace(where))
	line("Publisher", w.Publisher)
	line("DOI", doi+" ("+doiURL(doi)+")")
	line("Type", w.Type)
	line("Flags", strings.Join(marks, ", "))
	line("Cited by", strconv.Itoa(w.Cited)+" works, as counted by Crossref")
	for _, l := range w.License {
		line("License", l.URL)
	}
	level := LevelAbstract + ". This is not the full text."
	if w.Abstract == "" {
		level = LevelHit + ". Crossref has no abstract."
	}
	if page := w.Resource.Primary.URL; page != "" {
		level += " Page of the publisher: " + page
	}
	line("Content level", level)
	if w.Abstract != "" {
		b.WriteString("\n## Abstract\n")
		if root, err := parseTree([]byte(w.Abstract)); err == nil {
			var j jats
			for _, k := range root.kids {
				if k.name == "title" && !strings.EqualFold(k.inline(), "abstract") {
					j.heading(3, k.inline())
				} else if k.name != "title" && k.name != "" {
					j.block(k, 3)
				} else if k.name == "" {
					j.para(k.inline())
				}
			}
			b.WriteString(j.b.String())
		} else {
			b.WriteString("\n" + plain(w.Abstract) + "\n")
		}
	}
	if notices := append(slices.Clone(w.UpdatedBy), w.UpdateTo...); len(notices) > 0 {
		b.WriteString("\n## Corrections and retractions\n\n")
		for i, n := range notices {
			direction := "in"
			if i >= len(w.UpdatedBy) {
				direction = "of"
			}
			fmt.Fprintf(&b, "- %s %s: %s", n.Label, direction, doiURL(n.DOI))
			if y := n.Updated.year(); y > 0 {
				fmt.Fprintf(&b, " (%d)", y)
			}
			b.WriteByte('\n')
		}
	}
	return &engine.Document{Body: []byte(b.String()), Source: core.Source{
		Kind: core.KindArticle, Format: core.FormatMarkdown, Title: title, IDs: map[string]string{"doi": doi}, CiteURL: doiURL(doi),
	}}, nil
}
