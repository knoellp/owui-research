// Package core holds the types shared by all packages.
package core

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"time"
)

// Kind is the kind of a source.
type Kind string

// Source kinds.
const (
	KindWeb      Kind = "web"
	KindJSON     Kind = "json"
	KindXML      Kind = "xml"
	KindCSV      Kind = "csv"
	KindText     Kind = "text"
	KindDocument Kind = "document"
	KindArticle  Kind = "article" // scholarly publication as Markdown
	KindRepo     Kind = "repo"    // overview of a repository; its files are in a snapshot
	KindHubItem  Kind = "hubitem" // issue, release, model card and the like as Markdown
	KindBinary   Kind = "binary"  // recognised, but never stored or returned
)

// Code is a stable error code. Codes are part of the public API.
type Code string

// Error codes.
const (
	CodeBlockedTarget    Code = "blocked_target"
	CodeInvalidURL       Code = "invalid_url"
	CodeDNS              Code = "dns_error"
	CodeConnect          Code = "connect_error"
	CodeTLS              Code = "tls_error"
	CodeTimeout          Code = "timeout"
	CodeHTTP4xx          Code = "http_4xx"
	CodeRateLimited      Code = "rate_limited"
	CodeUpstream5xx      Code = "upstream_5xx"
	CodeTooLarge         Code = "too_large"
	CodeUnsupportedType  Code = "unsupported_type"
	CodeEmptyContent     Code = "empty_content"
	CodeJSRequired       Code = "js_required"
	CodeLoginRequired    Code = "login_required"
	CodeAccessRestricted Code = "access_restricted"
	CodeBackend          Code = "backend_error"
	CodeNotFound         Code = "not_found"
	CodeInvalidArgument  Code = "invalid_argument"
	CodeInternal         Code = "internal"
)

// Error is a failure with a stable code. Message is shown to the model and
// must not contain secrets, so it never includes a URL with its query.
type Error struct {
	Code       Code
	Message    string
	HTTPStatus int           // upstream status, if there was a response
	RetryAfter time.Duration // zero if the upstream named none
	Err        error         // cause, for errors.Is and errors.As only
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Message }
func (e *Error) Unwrap() error { return e.Err }

// AsError maps any error to an *Error. It is the only place where foreign
// errors get a code.
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	if e, ok := errors.AsType[*url.Error](err); ok {
		err = e.Err // the outer error prints the full URL
	}
	if e, ok := errors.AsType[*net.DNSError](err); ok {
		msg := "cannot resolve " + e.Name
		switch {
		case e.IsNotFound:
			msg += ": no such host"
		case e.IsTimeout:
			msg += ": the resolver did not answer in time"
		}
		return &Error{Code: CodeDNS, Message: msg, Err: err}
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Code: CodeTimeout, Message: "the request was cancelled", Err: err}
	}
	if e, ok := errors.AsType[net.Error](err); errors.Is(err, context.DeadlineExceeded) || (ok && e.Timeout()) {
		return &Error{Code: CodeTimeout, Message: "no complete response in time", Err: err}
	}
	if reason, ok := tlsReason(err); ok {
		return &Error{Code: CodeTLS, Message: reason, Err: err}
	}
	if _, ok := errors.AsType[*net.OpError](err); ok {
		return &Error{Code: CodeConnect, Message: "connection failed", Err: err}
	}
	return &Error{Code: CodeInternal, Message: "unexpected error", Err: err}
}

func tlsReason(err error) (string, bool) {
	if e, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return "certificate not accepted: " + e.Err.Error(), true
	}
	if e, ok := errors.AsType[x509.HostnameError](err); ok {
		return "certificate not accepted: " + e.Error(), true
	}
	if _, ok := errors.AsType[tls.RecordHeaderError](err); ok {
		return "the server does not speak TLS on this port", true
	}
	if e, ok := errors.AsType[tls.AlertError](err); ok {
		return "TLS handshake failed: " + e.Error(), true
	}
	return "", false
}
