package fetch

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html/charset"

	"github.com/knoellp/owui-research/internal/core"
)

// Format is the concrete format of a body.
type Format string

// Formats. JSON, NDJSON and XML are only reported for well-formed content.
const (
	FormatJSON     Format = "json"
	FormatNDJSON   Format = "ndjson"
	FormatXML      Format = "xml"
	FormatHTML     Format = "html"
	FormatCSV      Format = "csv"
	FormatTSV      Format = "tsv"
	FormatMarkdown Format = "markdown"
	FormatText     Format = "text"
	FormatPDF      Format = "pdf"
	FormatOffice   Format = "office"
	FormatBinary   Format = "binary"
)

// Kind returns the source kind of the format.
func (f Format) Kind() core.Kind {
	switch f {
	case FormatJSON, FormatNDJSON:
		return core.KindJSON
	case FormatXML:
		return core.KindXML
	case FormatHTML:
		return core.KindWeb
	case FormatCSV, FormatTSV:
		return core.KindCSV
	case FormatPDF, FormatOffice:
		return core.KindDocument
	case FormatBinary:
		return core.KindBinary
	}
	return core.KindText
}

// Class describes what a body is.
type Class struct {
	Format   Format
	Declared string // media type from the header, without parameters
	Mismatch bool   // the header names a specific format that the content is not
	Charset  string // original charset of a text format
	Lossy    bool   // some bytes were not valid in that charset
}

const (
	sniffSize   = 8 << 10
	maxXMLDepth = 1000
	// asciiSpace is the white space of JSON and XML. bytes.TrimSpace removes
	// more, which would hide that a body is invalid.
	asciiSpace = " \t\r\n"
)

// classify determines the format and converts text to UTF-8. Content wins over
// the declared type; the file name only decides between plain text formats.
func classify(body []byte, contentType, name string) (Class, []byte) {
	declared, params := parseMediaType(contentType)
	c := Class{Declared: declared}
	want := declaredFormat(declared)

	text, cs, lossy := toUTF8(body, declared, params["charset"])
	if looksBinary(text) {
		c.Format = binaryFormat(body)
		c.Mismatch = want != "" && want != c.Format
		return c, body
	}
	c.Charset, c.Lossy = cs, lossy
	c.Format = textFormat(text, want, declared, name)
	c.Mismatch = want != "" && want != c.Format
	return c, text
}

func parseMediaType(contentType string) (string, map[string]string) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		mt, _, _ = strings.Cut(contentType, ";")
		mt = strings.ToLower(strings.TrimSpace(mt))
	}
	return mt, params
}

// declaredFormat returns "" for types that say nothing specific.
func declaredFormat(mt string) Format {
	switch mt {
	case "", "text/plain", "application/octet-stream", "binary/octet-stream", "application/unknown":
		return ""
	case "application/json", "text/json", "application/x-json":
		return FormatJSON
	case "application/x-ndjson", "application/ndjson", "application/jsonl", "application/x-jsonlines", "application/json-seq":
		return FormatNDJSON
	case "text/html", "application/xhtml+xml":
		return FormatHTML
	case "text/xml", "application/xml":
		return FormatXML
	case "text/csv", "application/csv", "text/x-csv":
		return FormatCSV
	case "text/tab-separated-values":
		return FormatTSV
	case "text/markdown", "text/x-markdown":
		return FormatMarkdown
	case "application/pdf", "application/x-pdf":
		return FormatPDF
	case "application/msword", "application/vnd.ms-excel", "application/vnd.ms-powerpoint", "application/epub+zip":
		return FormatOffice
	}
	family, _, _ := strings.Cut(mt, "/")
	switch {
	case strings.HasSuffix(mt, "+json"):
		return FormatJSON
	case strings.HasSuffix(mt, "+xml"):
		return FormatXML
	case strings.HasPrefix(mt, "application/vnd.openxmlformats-officedocument."),
		strings.HasPrefix(mt, "application/vnd.oasis.opendocument."):
		return FormatOffice
	case family == "image", family == "audio", family == "video", family == "font", mt == "application/zip", mt == "application/gzip":
		return FormatBinary
	}
	return "" // scripts, YAML and unknown types
}

// textFormat inspects decoded text.
func textFormat(text []byte, want Format, declared, name string) Format {
	hint := want
	if hint == "" {
		hint = extensionFormat(name)
	}
	t := bytes.Trim(text, asciiSpace)
	if len(t) > 0 {
		switch {
		case t[0] == '<':
			if f := markupFormat(t, hint, declared); f != "" {
				return f
			}
		case t[0] == '{' || t[0] == '[' || want == FormatJSON || want == FormatNDJSON:
			if json.Valid(t) {
				if want == FormatNDJSON {
					return FormatNDJSON // a single record
				}
				return FormatJSON
			}
			if isNDJSON(t) {
				return FormatNDJSON
			}
		}
	}
	switch hint {
	case FormatHTML: // fragments without a leading tag
		if want == FormatHTML {
			return FormatHTML
		}
	case FormatCSV, FormatTSV, FormatMarkdown:
		return hint
	}
	return FormatText
}

func extensionFormat(name string) Format {
	switch strings.ToLower(path.Ext(name)) {
	case ".csv":
		return FormatCSV
	case ".tsv", ".tab":
		return FormatTSV
	case ".md", ".markdown":
		return FormatMarkdown
	}
	return ""
}

// filename prefers the name in Content-Disposition over the URL path.
func filename(disposition string, u *url.URL) string {
	if _, params, err := mime.ParseMediaType(disposition); err == nil && params["filename"] != "" {
		return params["filename"]
	}
	return path.Base(u.Path)
}

func isNDJSON(t []byte) bool {
	n := 0
	for line := range bytes.Lines(t) {
		line = bytes.Trim(line, asciiSpace)
		if len(line) == 0 {
			continue
		}
		if !json.Valid(line) {
			return false
		}
		n++
	}
	return n > 1
}

// htmlTags mark an undeclared fragment as HTML.
var htmlTags = map[string]bool{
	"a": true, "article": true, "blockquote": true, "center": true, "div": true, "form": true, "h1": true, "h2": true,
	"h3": true, "header": true, "img": true, "link": true, "main": true, "meta": true, "nav": true, "ol": true, "p": true,
	"script": true, "section": true, "span": true, "style": true, "table": true, "title": true, "ul": true,
}

// markupFormat looks at the document type and the root element. It returns ""
// if the text is neither HTML nor well-formed XML.
func markupFormat(t []byte, hint Format, declared string) Format {
	root := rootName(t)
	switch {
	case root == "html" || root == "head" || root == "body":
		return FormatHTML
	case hint == FormatHTML && !bytes.HasPrefix(t, []byte("<?xml")):
		return FormatHTML
	case hint == FormatMarkdown:
		return "" // Markdown files often start with an HTML tag
	case root != "" && wellFormedXML(t) && (hint == FormatXML || !htmlTags[root]):
		return FormatXML
	case hint == "" && declared != "text/plain" && htmlTags[root]:
		return FormatHTML
	}
	return ""
}

// rootName returns the lower-case local name of the document type if it is
// html, otherwise of the first element.
func rootName(t []byte) string {
	for {
		t = bytes.TrimLeft(t, " \t\r\n\f")
		var end string
		switch {
		case bytes.HasPrefix(t, []byte("<?")):
			end = "?>"
		case bytes.HasPrefix(t, []byte("<!--")):
			end = "-->"
		case len(t) > 9 && bytes.EqualFold(t[:9], []byte("<!doctype")):
			if name := tagName(bytes.TrimLeft(t[9:], " \t\r\n\f")); name == "html" {
				return name
			}
			end = ">"
			if sub, gt := bytes.IndexByte(t, '['), bytes.IndexByte(t, '>'); sub >= 0 && sub < gt {
				end = "]>"
			}
		case bytes.HasPrefix(t, []byte("<")):
			return tagName(t[1:])
		default:
			return ""
		}
		i := bytes.Index(t, []byte(end))
		if i < 0 {
			return ""
		}
		t = t[i+len(end):]
	}
}

func tagName(b []byte) string {
	if i := bytes.IndexAny(b, " \t\r\n\f/>["); i >= 0 {
		b = b[:i]
	}
	if len(b) > 256 {
		return ""
	}
	name := strings.ToLower(string(b))
	return name[strings.LastIndexByte(name, ':')+1:]
}

// wellFormedXML never loads a DTD and never resolves custom entities; the
// decoder has no support for either. A document that needs them is text.
func wellFormedXML(t []byte) bool {
	d := xml.NewDecoder(bytes.NewReader(t))
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil } // already UTF-8
	depth, seen := 0, false
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return seen
		}
		if err != nil {
			return false
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			if depth == 0 && seen {
				return false // more than one root
			}
			seen = true
			if depth++; depth > maxXMLDepth {
				return false
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.Trim(tok, asciiSpace)) > 0 {
				return false
			}
		}
	}
}

// looksBinary checks the beginning for NUL and an unusual share of control
// characters.
func looksBinary(b []byte) bool {
	b = b[:min(len(b), sniffSize)]
	control := 0
	for _, c := range b {
		switch {
		case c == 0:
			return true
		case c < 0x20 && c != '\t' && c != '\n' && c != '\r' && c != '\f' && c != 0x1b, c == 0x7f:
			control++
		}
	}
	return bytes.HasPrefix(b, []byte("%PDF-")) || control*50 > len(b)
}

func binaryFormat(b []byte) Format {
	head := b[:min(len(b), sniffSize)]
	switch {
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return FormatPDF
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		if bytes.Contains(head, []byte("[Content_Types].xml")) || bytes.Contains(head, []byte("mimetypeapplication/")) {
			return FormatOffice
		}
	case bytes.HasPrefix(head, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")): // legacy Office
		return FormatOffice
	}
	return FormatBinary
}

var xmlEncoding = regexp.MustCompile(`^\s*<\?xml[^>]*?\sencoding\s*=\s*["']([A-Za-z0-9._:-]+)["']`)

// toUTF8 converts text using, in this order: byte order mark, header, XML
// declaration, HTML meta element. Without any of them the text is UTF-8 if
// that is valid, otherwise Windows-1252.
func toUTF8(b []byte, declared, label string) (_ []byte, name string, lossy bool) {
	hasBOM := false
	for bom, l := range map[string]string{"\xef\xbb\xbf": "utf-8", "\xfe\xff": "utf-16be", "\xff\xfe": "utf-16le"} {
		if bytes.HasPrefix(b, []byte(bom)) {
			b, label, hasBOM = b[len(bom):], l, true
			break
		}
	}
	valid := utf8.Valid(b)
	if !hasBOM {
		if declaredFormat(declared) == FormatJSON && valid {
			label = "utf-8" // JSON has no charset parameter
		}
		if enc, _ := charset.Lookup(label); enc == nil {
			label = metaCharset(b, valid)
		}
	}
	enc, name := charset.Lookup(label)
	if name == "utf-8" {
		if valid {
			return b, name, false
		}
		return bytes.ToValidUTF8(b, []byte("\uFFFD")), name, true
	}
	out, err := enc.NewDecoder().Bytes(b)
	if err != nil {
		return bytes.ToValidUTF8(b, []byte("\uFFFD")), "utf-8", true
	}
	return out, name, bytes.Contains(out, []byte("\uFFFD"))
}

// metaCharset returns a label charset.Lookup knows.
func metaCharset(b []byte, valid bool) string {
	head := b[:min(len(b), 1024)]
	if m := xmlEncoding.FindSubmatch(head); m != nil {
		if enc, name := charset.Lookup(string(m[1])); enc != nil && !strings.HasPrefix(name, "utf-16") {
			return name // a readable declaration cannot be UTF-16
		}
	}
	// DetermineEncoding reads the meta element and falls back to
	// windows-1252. Valid UTF-8 is a better guess than that fallback.
	_, name, _ := charset.DetermineEncoding(head, "")
	if name == "windows-1252" && valid {
		return "utf-8"
	}
	return name
}
