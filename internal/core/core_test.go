package core

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
)

func TestAsError(t *testing.T) {
	own := &Error{Code: CodeBlockedTarget, Message: "no"}
	tests := []struct {
		name string
		err  error
		want Code
	}{
		{"own error inside others", &url.Error{Err: &net.OpError{Err: own}}, CodeBlockedTarget},
		{"dns", &net.OpError{Err: &net.DNSError{Name: "x.test", IsNotFound: true}}, CodeDNS},
		{"dns timeout", &net.DNSError{Name: "x.test", IsTimeout: true}, CodeDNS},
		{"deadline", fmt.Errorf("x: %w", context.DeadlineExceeded), CodeTimeout},
		{"cancelled", context.Canceled, CodeTimeout},
		{"tls", &tls.CertificateVerificationError{Err: errors.New("expired")}, CodeTLS},
		{"no tls", tls.RecordHeaderError{Msg: "x"}, CodeTLS},
		{"refused", &net.OpError{Err: errors.New("refused")}, CodeConnect},
		{"other", errors.New("boom"), CodeInternal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AsError(tt.err)
			if got.Code != tt.want {
				t.Errorf("code %q, want %q", got.Code, tt.want)
			}
		})
	}
	if AsError(nil) != nil {
		t.Error("nil must stay nil")
	}
}

func TestAsErrorHidesURL(t *testing.T) {
	err := AsError(&url.Error{Op: "Get", URL: "https://x.test/?api_key=hunter2", Err: errors.New("boom")})
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("message leaks the query: %v", err)
	}
}
