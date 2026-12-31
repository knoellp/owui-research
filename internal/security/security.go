// Package security decides which targets the service may contact.
package security

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/net/idna"

	"github.com/knoellp/owui-research/internal/core"
)

const maxURLLength = 8192

// globalV6 is the only IPv6 range IANA has allocated for global unicast.
var globalV6 = netip.MustParsePrefix("2000::/3")

// blocked lists the ranges that are not globally routable unicast, from the
// IANA special-purpose address registries plus multicast. IPv6 ranges outside
// 2000::/3 need no entry. The few globally reachable anycast addresses inside
// 192.0.0.0/24 and 2001::/23 are infrastructure, not web servers, and stay
// blocked.
var blocked = prefixes(
	"0.0.0.0/8",       // this network
	"10.0.0.0/8",      // private
	"100.64.0.0/10",   // shared address space (CGNAT)
	"127.0.0.0/8",     // loopback
	"169.254.0.0/16",  // link-local, cloud metadata
	"172.16.0.0/12",   // private
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // documentation
	"192.88.99.0/24",  // 6to4 relay anycast, deprecated
	"192.168.0.0/16",  // private
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // documentation
	"203.0.113.0/24",  // documentation
	"224.0.0.0/4",     // multicast
	"240.0.0.0/4",     // reserved, broadcast
	"2001::/23",       // IETF protocol assignments, Teredo
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4, can carry any IPv4 address
	"3fff::/20",       // documentation
)

func prefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(cidrs))
	for i, c := range cidrs {
		out[i] = netip.MustParsePrefix(c)
	}
	return out
}

// Guard checks outbound targets.
type Guard struct {
	allowPrivate bool
	extra        []netip.Prefix
	resolver     *net.Resolver
}

// NewGuard returns a guard. allowPrivate turns off the built-in ranges and is
// meant for tests and local development; extra ranges are always blocked. A
// nil resolver means the system resolver.
func NewGuard(allowPrivate bool, extra []netip.Prefix, resolver *net.Resolver) *Guard {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	return &Guard{allowPrivate: allowPrivate, extra: extra, resolver: resolver}
}

func invalid(msg string) error {
	return &core.Error{Code: core.CodeInvalidURL, Message: msg}
}

func refuse(msg string) error {
	return &core.Error{Code: core.CodeBlockedTarget, Message: msg}
}

// Parse validates the form of a URL without any network access. The result
// has a lower-case ASCII host and no fragment.
func (g *Guard) Parse(raw string) (*url.URL, error) {
	if len(raw) > maxURLLength {
		return nil, invalid("the URL is too long")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, invalid("the URL cannot be parsed")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, invalid("only http and https URLs are supported")
	}
	if u.User != nil {
		return nil, invalid("credentials in the URL are not supported")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return nil, invalid("the port is not valid")
		}
	}
	host, err := normalizeHost(u.Hostname())
	if err != nil {
		return nil, err
	}
	if err := g.checkHostForm(host); err != nil {
		return nil, err
	}
	port := u.Port()
	switch {
	case port != "":
		u.Host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		u.Host = "[" + host + "]"
	default:
		u.Host = host
	}
	u.Fragment, u.RawFragment = "", ""
	if len(u.String()) > maxURLLength { // percent-encoding made it longer
		return nil, invalid("the URL is too long")
	}
	return u, nil
}

// normalizeHost must run before any check, because IDNA maps look-alikes such
// as full-width digits to ASCII.
func normalizeHost(host string) (string, error) {
	if host == "" {
		return "", invalid("the URL has no host")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return "", invalid("IPv6 zones are not supported")
		}
		return addr.String(), nil
	}
	if strings.ContainsFunc(host, func(r rune) bool { return r > 0x7f }) {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", invalid("the host name is not valid")
		}
		host = ascii
	}
	host = strings.ToLower(host)
	valid := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
	}
	if strings.Trim(host, ".") == "" || strings.ContainsFunc(host, func(r rune) bool { return !valid(r) }) {
		return "", invalid("the host name is not valid")
	}
	return host, nil
}

func (g *Guard) checkHostForm(host string) error {
	if addr, err := netip.ParseAddr(host); err == nil {
		return g.CheckAddr(addr)
	}
	name := strings.TrimSuffix(host, ".")
	if numericHost(name) {
		// Octal, hex, short and integer forms mean different addresses to
		// different parsers.
		return invalid("ambiguous numeric host; use a hostname or a plain IP address")
	}
	if !g.allowPrivate && (name == "localhost" || strings.HasSuffix(name, ".localhost")) {
		return refuse("localhost is not a public address")
	}
	return nil
}

// numericHost reports whether the last label is a number. The WHATWG URL
// standard reads every such host as an IPv4 address.
func numericHost(name string) bool {
	last := name[strings.LastIndexByte(name, '.')+1:]
	if hex, ok := strings.CutPrefix(last, "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") == ""
	}
	return last != "" && strings.Trim(last, "0123456789") == ""
}

// Resolve checks every address of the host of a parsed URL. One address that
// is not allowed is enough to refuse the target.
func (g *Guard) Resolve(ctx context.Context, u *url.URL) error {
	host := u.Hostname()
	if _, err := netip.ParseAddr(host); err == nil {
		return nil // checked by Parse
	}
	addrs, err := g.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return err
	}
	if len(addrs) == 0 {
		return &net.DNSError{Name: host, Err: "no addresses", IsNotFound: true}
	}
	for _, a := range addrs {
		if err := g.CheckAddr(a); err != nil {
			return err
		}
	}
	return nil
}

// CheckAddr refuses every address that is not globally routable unicast.
func (g *Guard) CheckAddr(addr netip.Addr) error {
	addr = addr.Unmap().WithZone("")
	for _, p := range g.extra {
		if p.Contains(addr) {
			return refuse("the target address is blocked by configuration")
		}
	}
	if g.allowPrivate {
		return nil
	}
	if !addr.IsValid() || (addr.Is6() && !globalV6.Contains(addr)) {
		return refuse("the target is not a public address")
	}
	for _, p := range blocked {
		if p.Contains(addr) {
			return refuse("the target is not a public address")
		}
	}
	return nil
}

// Control is a net.Dialer.Control function. It sees the address the socket
// really connects to, so a DNS answer that changed after Resolve cannot get
// past it.
func (g *Guard) Control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return errors.Join(refuse("the target address cannot be checked"), err)
	}
	return g.CheckAddr(ap.Addr())
}
