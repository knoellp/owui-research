package core

import "regexp"

// Principal is the caller as far as Open WebUI tells us.
type Principal struct {
	UserID, ChatID, ModelID string
}

// Locator addresses a unit inside a source. Start and End are counted from 1
// and inclusive.
type Locator struct {
	Path    string `json:"path,omitempty"`    // file, JSON pointer or XML path
	Section string `json:"section,omitempty"` // heading
	Unit    string `json:"unit,omitempty"`    // lines, records or pages
	Start   int    `json:"start,omitempty"`
	End     int    `json:"end,omitempty"`
}

// Slice is a part of a source.
type Slice struct {
	Text    string
	Locator Locator
	Total   int // number of units
	More    bool
	Note    string // what the reader of the text has to know
	CiteURL string
}

// FindQuery searches a source.
type FindQuery struct {
	Pattern  *regexp.Regexp
	PathGlob string
	Context  int // lines around a match
	Max      int
}

// Match is one place where a query matched.
type Match struct {
	Locator Locator
	Record  int // position in the main list, if the match is inside
	Text    string
	Before  string
	After   string
	CiteURL string
}

// Units of a locator.
const (
	UnitLines   = "lines"
	UnitRecords = "records"
	UnitPages   = "pages"
)

// Invalid returns an error for a wrong tool argument.
func Invalid(msg string) *Error { return &Error{Code: CodeInvalidArgument, Message: msg} }
