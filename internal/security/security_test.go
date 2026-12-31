package security

import (
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/knoellp/owui-research/internal/core"
)

func codeOf(err error) core.Code {
	var e *core.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 0x80 >> (i % 8)
	}
	a, _ := netip.AddrFromSlice(b)
	return a
}

func TestEveryBlockedRange(t *testing.T) {
	g := NewGuard(false, nil, nil)
	ranges := append(prefixes(
		"::/128", "::1/128", "::/96", "64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "100:0:0:1::/64",
		"5f00::/16", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
	), blocked...)
	for _, p := range ranges {
		for _, a := range []netip.Addr{p.Addr(), lastAddr(p)} {
			if codeOf(g.CheckAddr(a)) != core.CodeBlockedTarget {
				t.Errorf("%s (%s) is not blocked", a, p)
			}
			if a.Is4() {
				mapped := netip.AddrFrom16(a.As16())
				if codeOf(g.CheckAddr(mapped)) != core.CodeBlockedTarget {
					t.Errorf("%s is not blocked", mapped)
				}
			}
		}
	}
	if g.CheckAddr(netip.Addr{}) == nil {
		t.Error("the zero address is not blocked")
	}
}

func TestPublicAddresses(t *testing.T) {
	g := NewGuard(false, nil, nil)
	for _, s := range []string{
		"1.1.1.1", "9.255.255.255", "11.0.0.0", "100.63.255.255", "100.128.0.0", "126.255.255.255", "128.0.0.0",
		"172.15.255.255", "172.32.0.0", "192.167.255.255", "192.169.0.0", "223.255.255.255",
		"2001:200::1", "2606:4700::1111", "2a00::1",
	} {
		if err := g.CheckAddr(netip.MustParseAddr(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestParse(t *testing.T) {
	const blocked, bad = core.CodeBlockedTarget, core.CodeInvalidURL
	tests := []struct {
		raw  string
		want string // normalized URL, or
		code core.Code
	}{
		{"https://Example.ORG/a?b=c#frag", "https://example.org/a?b=c", ""},
		{"HTTP://example.org:8080", "http://example.org:8080", ""},
		{"https://bücher.example/", "https://xn--bcher-kva.example/", ""},
		{"https://under_score.example.org/", "https://under_score.example.org/", ""},
		{"https://example.org./", "https://example.org./", ""},
		{"https://[2606:4700::1111]/", "https://[2606:4700::1111]/", ""},
		{"https://[2606:4700:0:0::1111]:444/", "https://[2606:4700::1111]:444/", ""},
		{"https://1.1.1.1/", "https://1.1.1.1/", ""},

		{"", "", bad},
		{"example.org", "", bad},
		{"//example.org/", "", bad},
		{"file:///etc/passwd", "", bad},
		{"gopher://example.org/", "", bad},
		{"javascript:alert(1)", "", bad},
		{"https://", "", bad},
		{"https://:443/", "", bad},
		{"https://./", "", bad},
		{"https://user:pass@example.org/", "", bad},
		{"https://user@example.org/", "", bad},
		{"https://example.org:0/", "", bad},
		{"https://example.org:65536/", "", bad},
		{"https://exa mple.org/", "", bad},
		{"https://example.org\n/", "", bad},
		{"https://exa%2fmple.org/", "", bad},
		{"https://[2606:4700::1111%25eth0]/", "", bad},
		{"https://example.org/" + strings.Repeat("a", maxURLLength), "", bad},
		{"https://example.org/" + strings.Repeat("ü", maxURLLength/3), "", bad}, // too long once encoded

		{"http://127.0.0.1/", "", blocked},
		{"http://169.254.169.254/latest/meta-data/", "", blocked},
		{"http://[::1]/", "", blocked},
		{"http://[::ffff:127.0.0.1]/", "", blocked},
		{"http://[::ffff:7f00:1]/", "", blocked},
		{"http://[64:ff9b::7f00:1]/", "", blocked},
		{"http://localhost/", "", blocked},
		{"http://LOCALHOST./", "", blocked},
		{"http://a.localhost/", "", blocked},

		{"http://127.1/", "", bad},
		{"http://2130706433/", "", bad},
		{"http://0177.0.0.1/", "", bad},
		{"http://0x7f.0.0.1/", "", bad},
		{"http://0x7f000001/", "", bad},
		{"http://0x/", "", bad},
		{"http://127.0.0.1./", "", bad},
		{"http://example.123/", "", bad},
		{"http://１２７.１/", "", bad},
		{"http://127。1/", "", bad},
	}
	g := NewGuard(false, nil, nil)
	for _, tt := range tests {
		name := tt.raw
		if len(name) > 60 {
			name = name[:60]
		}
		t.Run(name, func(t *testing.T) {
			u, err := g.Parse(tt.raw)
			if tt.code != "" {
				if codeOf(err) != tt.code {
					t.Fatalf("got %v (%v), want code %s", u, err, tt.code)
				}
				if strings.Contains(err.Error(), "pass") {
					t.Errorf("error leaks the credentials: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if u.String() != tt.want {
				t.Errorf("got %s, want %s", u, tt.want)
			}
		})
	}
}

func TestAllowPrivateAndExtraRanges(t *testing.T) {
	g := NewGuard(true, prefixes("10.1.0.0/16"), nil)
	for _, raw := range []string{"http://localhost/", "http://127.0.0.1/", "http://10.2.0.1/"} {
		if _, err := g.Parse(raw); err != nil {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if _, err := g.Parse("http://10.1.2.3/"); codeOf(err) != core.CodeBlockedTarget {
		t.Errorf("extra range not blocked: %v", err)
	}
	if _, err := NewGuard(false, prefixes("1.1.1.0/24"), nil).Parse("http://1.1.1.1/"); err == nil {
		t.Error("extra range not blocked without allowPrivate")
	}
}

func TestControl(t *testing.T) {
	g := NewGuard(false, nil, nil)
	for addr, ok := range map[string]bool{
		"1.1.1.1:443": true, "[2606:4700::1111]:443": true,
		"127.0.0.1:80": false, "[fe80::1%eth0]:80": false, "nonsense": false,
	} {
		if err := g.Control("tcp", addr, nil); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"https://example.org/", "http://127.1/", "http://[::1]/", "http://a@b/", "http://１２７.0.0.1/", "http://%31/", "http://[::ffff:a00:1]:1/",
	} {
		f.Add(s)
	}
	g := NewGuard(false, nil, nil)
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := g.Parse(raw)
		if err != nil {
			if codeOf(err) == "" {
				t.Fatalf("error without a code: %v", err)
			}
			return
		}
		if addr, err := netip.ParseAddr(u.Hostname()); err == nil && g.CheckAddr(addr) != nil {
			t.Fatalf("%q reaches %s", raw, addr)
		}
		again, err := g.Parse(u.String())
		if err != nil || again.Host != u.Host {
			t.Fatalf("%q is not stable: %v, %v", raw, again, err)
		}
	})
}
