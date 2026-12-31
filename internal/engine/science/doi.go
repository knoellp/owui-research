package science

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine"
)

// DOI opens doi.org addresses with the best content that is available: the
// full text in PMC, the abstract in PubMed, or the record at Crossref.
type DOI struct {
	PubMed   *PubMed
	PMC      *PMC
	Crossref *Crossref
}

var doiPath = regexp.MustCompile(`^/(10\.[0-9]{4,9}/[^\s"<>]+)$`)

func doiURL(doi string) string { return "https://doi.org/" + (&url.URL{Path: doi}).EscapedPath() }

// Match implements engine.Opener.
func (*DOI) Match(u *url.URL) (string, bool) {
	switch u.Hostname() {
	case "doi.org", "dx.doi.org", "www.doi.org":
	default:
		return "", false
	}
	m := doiPath.FindStringSubmatch(u.Path)
	if m == nil {
		return "", false
	}
	return doiURL(strings.ToLower(m[1])), true
}

// Open implements engine.Opener.
func (d *DOI) Open(ctx context.Context, address string) (*engine.Document, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	doi := strings.TrimPrefix(u.Path, "/")
	doc := d.fromPubMed(ctx, doi)
	if doc == nil {
		if doc, err = d.Crossref.document(ctx, doi); err != nil {
			if core.AsError(err).Code == core.CodeNotFound {
				return nil, engine.ErrGeneric // registered elsewhere, such as at DataCite
			}
			return nil, err
		}
	}
	doc.Source.CiteURL = address
	return doc, nil
}

// fromPubMed returns nil if PubMed does not have the article or does not
// answer; Crossref is asked then.
func (d *DOI) fromPubMed(ctx context.Context, doi string) *engine.Document {
	pmid, err := d.PubMed.byDOI(ctx, doi)
	if err != nil || pmid == "" {
		return nil
	}
	doc, err := d.PubMed.Open(ctx, pubmedURL(pmid))
	if err != nil || !strings.EqualFold(doc.Source.IDs["doi"], doi) {
		return nil
	}
	if id := strings.TrimPrefix(doc.Source.IDs["pmcid"], "PMC"); id != "" {
		full, err := d.PMC.Open(ctx, pmcURL(id))
		if err == nil && strings.Contains(string(full.Body), "- Content level: "+LevelFullText+"\n") {
			return full
		}
		if errors.Is(err, context.Canceled) {
			return nil
		}
	}
	return doc
}
