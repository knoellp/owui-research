package core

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
func (f Format) Kind() Kind {
	switch f {
	case FormatJSON, FormatNDJSON:
		return KindJSON
	case FormatXML:
		return KindXML
	case FormatHTML:
		return KindWeb
	case FormatCSV, FormatTSV:
		return KindCSV
	case FormatPDF, FormatOffice:
		return KindDocument
	case FormatBinary:
		return KindBinary
	}
	return KindText
}
