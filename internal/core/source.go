package core

import "time"

// OwnerPublic marks a source that anyone who knows its id may read.
const OwnerPublic = "public"

// Source describes an immutable snapshot of something that was fetched.
type Source struct {
	ID         string    `json:"id"`
	Kind       Kind      `json:"kind"`
	Format     Format    `json:"format"`
	OriginURL  string    `json:"origin_url"` // normalized, without fragment
	FinalURL   string    `json:"final_url"`  // after redirects
	CiteURL    string    `json:"cite_url"`   // for humans
	Title      string    `json:"title,omitempty"`
	FetchedAt  time.Time `json:"fetched_at"`
	HTTPStatus int       `json:"http_status"`
	MediaType  string    `json:"media_type,omitempty"` // as declared by the server
	Mismatch   bool      `json:"mismatch,omitempty"`   // the content is something else
	Lossy      bool      `json:"lossy,omitempty"`      // some characters could not be decoded
	ETag       string    `json:"etag,omitempty"`
	SHA256     string    `json:"sha256"`
	SizeBytes  int64     `json:"size_bytes"`
	Pinned     bool      `json:"pinned,omitempty"` // content at a fixed version
	// LineAnchor is a format for the fragment that marks a range of lines at
	// CiteURL, such as "#L%d-L%d".
	LineAnchor string `json:"line_anchor,omitempty"`
	// PageAnchor is the same for a page, such as "#page=%d".
	PageAnchor string `json:"page_anchor,omitempty"`
	Owner      string `json:"owner"`
	// IDs holds identifiers such as doi, pmid, repo or commit.
	IDs map[string]string `json:"ids,omitempty"`
}
