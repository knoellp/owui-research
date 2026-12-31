package engine

import (
	"bytes"
	"context"
	"net/url"
	"path"
	"strings"

	"github.com/knoellp/owui-research/internal/core"
	"github.com/knoellp/owui-research/internal/engine/docling"
)

// Converter turns PDF and Office documents into Markdown.
type Converter interface {
	Convert(ctx context.Context, ext string, body []byte) (*docling.Document, *core.Error)
}

var extensions = map[string]string{
	"application/msword": ".doc", "application/vnd.ms-excel": ".xls", "application/vnd.ms-powerpoint": ".ppt", "application/epub+zip": ".epub",
}

// officeParts are names inside the archive that tell the formats apart.
var officeParts = []struct{ part, ext, mediaType string }{
	{"word/document.xml", ".docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
	{"xl/workbook.xml", ".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
	{"ppt/presentation.xml", ".pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
	{"mimetypeapplication/vnd.oasis.opendocument.text", ".odt", "application/vnd.oasis.opendocument.text"},
	{"mimetypeapplication/vnd.oasis.opendocument.spreadsheet", ".ods", "application/vnd.oasis.opendocument.spreadsheet"},
	{"mimetypeapplication/vnd.oasis.opendocument.presentation", ".odp", "application/vnd.oasis.opendocument.presentation"},
	{"mimetypeapplication/epub+zip", ".epub", "application/epub+zip"},
}

// DocumentType returns the file name extension and the media type of a PDF or
// Office document. The content decides; the declared type and the name only
// help with the old binary formats.
func DocumentType(format core.Format, body []byte, declared, name string) (ext, mediaType string) {
	if format == core.FormatPDF {
		return ".pdf", "application/pdf"
	}
	for _, p := range officeParts {
		if bytes.Contains(body, []byte(p.part)) {
			return p.ext, p.mediaType
		}
	}
	for mt, e := range extensions {
		if mt == declared || strings.EqualFold(path.Ext(name), e) {
			return e, mt
		}
	}
	return ".docx", "application/octet-stream"
}

// convert replaces the bytes of a document by its text.
func (e *Engine) convert(ctx context.Context, doc *Document) *core.Error {
	src := &doc.Source
	if e.Documents == nil {
		return supported(src.Format)
	}
	name := src.FinalURL
	if u, err := url.Parse(name); err == nil {
		name = path.Base(u.Path)
	}
	ext, mediaType := DocumentType(src.Format, doc.Body, src.MediaType, name)
	out, err := e.Documents.Convert(ctx, ext, doc.Body)
	if err != nil {
		return err
	}
	doc.Body = out.Markdown
	src.Kind, src.Format, src.MediaType, src.Mismatch = core.KindDocument, core.FormatMarkdown, mediaType, false
	if out.Title != "" {
		src.Title = out.Title
	}
	if src.Title == "" && name != "/" && name != "." {
		src.Title = name
	}
	if src.Format = core.FormatMarkdown; ext == ".pdf" && src.LineAnchor == "" {
		src.PageAnchor = "#page=%d"
	}
	src.LineAnchor = "" // lines of the text are not lines of the file
	return nil
}
