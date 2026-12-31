package science

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// mixed is text with inline markup such as <i>, reduced to text. Superscripts
// get a ^, because 10<sup>3</sup> must not become 103.
type mixed string

// UnmarshalXML implements xml.Unmarshaler.
func (m *mixed) UnmarshalXML(d *xml.Decoder, _ xml.StartElement) error {
	var b strings.Builder
	for depth := 1; depth > 0; {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		if err != nil {
			return err
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			depth++
			if tok.Name.Local == "sup" {
				b.WriteByte('^')
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			b.Write(tok)
		}
	}
	*m = mixed(strings.Join(strings.Fields(b.String()), " "))
	return nil
}

type abstractText struct {
	Label string
	Text  mixed
}

// UnmarshalXML implements xml.Unmarshaler.
func (a *abstractText) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	for _, at := range start.Attr {
		if at.Name.Local == "Label" {
			a.Label = at.Value
		}
	}
	return a.Text.UnmarshalXML(d, start)
}

type author struct {
	Last       string `xml:"LastName"`
	Initials   string `xml:"Initials"`
	Collective mixed  `xml:"CollectiveName"`
}

type articleID struct {
	Type  string `xml:"IdType,attr"`
	Value string `xml:",chardata"`
}

type notice struct {
	Type   string `xml:"RefType,attr"`
	Source mixed  `xml:"RefSource"`
	PMID   string `xml:"PMID"`
}

type article struct {
	Title      mixed `xml:"MedlineCitation>Article>ArticleTitle"`
	Vernacular mixed `xml:"MedlineCitation>Article>VernacularTitle"`
	Journal    struct {
		Title  string `xml:"Title"`
		Volume string `xml:"JournalIssue>Volume"`
		Issue  string `xml:"JournalIssue>Issue"`
		Date   struct {
			Year    string `xml:"Year"`
			Month   string `xml:"Month"`
			Day     string `xml:"Day"`
			Medline string `xml:"MedlineDate"`
		} `xml:"JournalIssue>PubDate"`
	} `xml:"MedlineCitation>Article>Journal"`
	Pages     string         `xml:"MedlineCitation>Article>Pagination>MedlinePgn"`
	Abstract  []abstractText `xml:"MedlineCitation>Article>Abstract>AbstractText"`
	Authors   []author       `xml:"MedlineCitation>Article>AuthorList>Author"`
	Languages []string       `xml:"MedlineCitation>Article>Language"`
	Types     []string       `xml:"MedlineCitation>Article>PublicationTypeList>PublicationType"`
	Trials    []string       `xml:"MedlineCitation>Article>DataBankList>DataBank>AccessionNumberList>AccessionNumber"`
	Mesh      []struct {
		Descriptor struct {
			Name  string `xml:",chardata"`
			Major string `xml:"MajorTopicYN,attr"`
		} `xml:"DescriptorName"`
		Qualifiers []struct {
			Name  string `xml:",chardata"`
			Major string `xml:"MajorTopicYN,attr"`
		} `xml:"QualifierName"`
	} `xml:"MedlineCitation>MeshHeadingList>MeshHeading"`
	Keywords []mixed     `xml:"MedlineCitation>KeywordList>Keyword"`
	Notices  []notice    `xml:"MedlineCitation>CommentsCorrectionsList>CommentsCorrections"`
	IDs      []articleID `xml:"PubmedData>ArticleIdList>ArticleId"`
}

// book is a chapter or book, such as a StatPearls article.
type book struct {
	Title     mixed          `xml:"BookDocument>ArticleTitle"`
	BookTitle mixed          `xml:"BookDocument>Book>BookTitle"`
	Year      string         `xml:"BookDocument>Book>PubDate>Year"`
	Abstract  []abstractText `xml:"BookDocument>Abstract>AbstractText"`
	Authors   []author       `xml:"BookDocument>AuthorList>Author"`
	Types     []string       `xml:"BookDocument>PublicationType"`
	IDs       []articleID    `xml:"BookDocument>ArticleIdList>ArticleId"`
}

type articleSet struct {
	Articles []article `xml:"PubmedArticle"`
	Books    []book    `xml:"PubmedBookArticle"`
}

func (b book) article() article {
	a := article{Title: b.Title, Abstract: b.Abstract, Authors: b.Authors, Types: b.Types, IDs: b.IDs}
	if a.Title == "" {
		a.Title = b.BookTitle
	}
	a.Journal.Title, a.Journal.Date.Year = string(b.BookTitle), b.Year
	return a
}

var noticeNames = map[string]string{
	"RetractionIn": "Retracted in", "RetractionOf": "Retraction of",
	"ExpressionOfConcernIn": "Expression of concern in", "ExpressionOfConcernFor": "Expression of concern for",
	"ErratumIn": "Erratum in", "ErratumFor": "Erratum for",
	"RetractedandRepublishedIn": "Retracted and republished in", "RetractedandRepublishedFrom": "Retracted and republished from",
	"UpdateIn": "Updated in", "UpdateOf": "Update of",
}

func (a *article) journal() string {
	j := a.Journal
	date := strings.TrimSpace(strings.Join([]string{j.Date.Year, j.Date.Month, j.Date.Day}, " "))
	if date == "" {
		date = j.Date.Medline
	}
	s := j.Title + ". " + date
	if j.Volume != "" {
		s += ";" + j.Volume
	}
	if j.Issue != "" {
		s += "(" + j.Issue + ")"
	}
	if a.Pages != "" {
		s += ":" + a.Pages
	}
	return strings.Trim(s, ". ")
}

func (a *article) markdown(pmid string) (text string, ids map[string]string) {
	ids = map[string]string{"pmid": pmid}
	for _, id := range a.IDs {
		switch v := strings.TrimSpace(id.Value); id.Type {
		case "doi":
			ids["doi"] = v
		case "pmc":
			ids["pmcid"] = v
		}
	}
	var refs []string
	for _, n := range a.Notices {
		refs = append(refs, n.Type)
	}

	var b strings.Builder
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&b, "- %s: %s\n", name, value)
		}
	}
	title := string(a.Title)
	if title == "" {
		title = "PMID " + pmid
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	marks := flags(a.Types, refs)
	for _, f := range marks {
		if f == "retracted" {
			b.WriteString("**This publication was retracted.**\n\n")
		}
	}
	line("Original title", string(a.Vernacular))
	line("Authors", names(a.Authors))
	line("Published in", a.journal())
	line("PMID", pmid)
	if doi := ids["doi"]; doi != "" {
		line("DOI", doi+" (https://doi.org/"+doi+")")
	}
	line("PMCID", ids["pmcid"])
	line("Publication types", strings.Join(a.Types, "; "))
	line("Flags", strings.Join(marks, ", "))
	line("Language", strings.Join(a.Languages, ", "))
	line("Trial registration", strings.Join(a.Trials, ", "))
	level := LevelAbstract + ". This is not the full text."
	if len(a.Abstract) == 0 {
		level = LevelHit + ". PubMed has no abstract."
	}
	if id := ids["pmcid"]; id != "" {
		level += " Free full text: https://pmc.ncbi.nlm.nih.gov/articles/" + id + "/"
	} else {
		level += " PubMed Central has no free full text."
	}
	line("Content level", level)

	if len(a.Abstract) > 0 {
		b.WriteString("\n## Abstract\n")
		for _, s := range a.Abstract {
			if s.Label != "" && !strings.EqualFold(s.Label, "UNLABELLED") {
				fmt.Fprintf(&b, "\n### %s\n", heading(s.Label))
			}
			fmt.Fprintf(&b, "\n%s\n", s.Text)
		}
	}
	first := true
	for _, n := range a.Notices {
		name := noticeNames[n.Type]
		if name == "" {
			continue // comments
		}
		if first {
			b.WriteString("\n## Corrections and retractions\n\n")
			first = false
		}
		fmt.Fprintf(&b, "- %s: %s", name, n.Source)
		if n.PMID != "" {
			b.WriteString(" " + pubmedURL(n.PMID))
		}
		b.WriteByte('\n')
	}
	if len(a.Mesh) > 0 {
		b.WriteString("\n## MeSH terms\n\nMajor topics are marked with *.\n\n")
		for _, m := range a.Mesh {
			b.WriteString("- " + m.Descriptor.Name + star(m.Descriptor.Major))
			for _, q := range m.Qualifiers {
				b.WriteString(" / " + q.Name + star(q.Major))
			}
			b.WriteByte('\n')
		}
	}
	if len(a.Keywords) > 0 {
		var words []string
		for _, k := range a.Keywords {
			words = append(words, string(k))
		}
		fmt.Fprintf(&b, "\n## Keywords\n\n%s\n", strings.Join(words, "; "))
	}
	return b.String(), ids
}

func star(major string) string {
	if major == "Y" {
		return "*"
	}
	return ""
}

func names(list []author) string {
	var out []string
	for i, a := range list {
		if i == maxAuthors {
			out = append(out, fmt.Sprintf("and %d more", len(list)-i))
			break
		}
		if a.Collective != "" {
			out = append(out, string(a.Collective))
		} else {
			out = append(out, strings.TrimSpace(a.Last+" "+a.Initials))
		}
	}
	return strings.Join(out, ", ")
}

// heading turns METHODS AND FINDINGS into Methods and findings.
func heading(label string) string {
	if label != strings.ToUpper(label) || label == "" {
		return label
	}
	r := []rune(strings.ToLower(label))
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}
