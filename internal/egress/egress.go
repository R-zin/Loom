// Package egress limits which upstreams Loom may connect to. Names are checked
// when a service is configured and on every request; addresses are checked when
// the socket connects, after DNS resolution, so a name that is later pointed at
// an internal address (DNS rebinding) is caught too.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// ErrBlocked wraps every refusal.
var ErrBlocked = errors.New("blocked by the egress policy")

// Policy says where requests may go. The zero value allows HTTPS to any public
// address.
type Policy struct {
	// AllowedHosts, if set, lists the only permitted hosts: exact names, or
	// "*.example.com" for any subdomain.
	AllowedHosts []string
	// AllowedCIDRs exempts ranges from the ban on non-public addresses.
	AllowedCIDRs []netip.Prefix
	// AllowHTTP permits unencrypted upstreams.
	AllowHTTP bool
}

var hostRE = regexp.MustCompile(`^(\*\.)?[a-z0-9_-]+(\.[a-z0-9_-]+)*$`)

// Parse reads comma-separated hosts and CIDRs.
func Parse(hosts, cidrs string, allowHTTP bool) (Policy, error) {
	p := Policy{AllowHTTP: allowHTTP}
	for h := range strings.SplitSeq(hosts, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h == "" {
			continue
		}
		if _, err := netip.ParseAddr(h); err != nil && !hostRE.MatchString(h) {
			return p, fmt.Errorf("invalid host pattern %q", h)
		}
		p.AllowedHosts = append(p.AllowedHosts, h)
	}
	for c := range strings.SplitSeq(cidrs, ",") {
		if c = strings.TrimSpace(c); c == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(c)
		if err != nil {
			return p, fmt.Errorf("invalid CIDR %q", c)
		}
		p.AllowedCIDRs = append(p.AllowedCIDRs, prefix.Masked())
	}
	return p, nil
}

// CheckURL applies the rules that need no DNS lookup.
func (p Policy) CheckURL(u *url.URL) error {
	if u.Scheme != "https" && (u.Scheme != "http" || !p.AllowHTTP) {
		return fmt.Errorf("%w: only https upstreams are allowed", ErrBlocked)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if len(p.AllowedHosts) > 0 && !p.hostAllowed(host) {
		return fmt.Errorf("%w: the host is not on the allowlist", ErrBlocked)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return p.CheckAddr(ip)
	}
	return nil
}

func (p Policy) hostAllowed(host string) bool {
	for _, pattern := range p.AllowedHosts {
		if suffix, wild := strings.CutPrefix(pattern, "*"); pattern == host || (wild && len(host) > len(suffix) && strings.HasSuffix(host, suffix)) {
			return true
		}
	}
	return false
}

func prefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// special lists non-public ranges that netip has no predicate for.
var special = prefixes(
	"0.0.0.0/8",        // "this" network
	"100.64.0.0/10",    // carrier-grade NAT; holds some clouds' metadata service
	"168.63.129.16/32", // Azure's host agent, on a public address
	"192.0.0.0/24",     // protocol assignments
	"192.0.2.0/24",     // documentation
	"192.88.99.0/24",   // 6to4 relays
	"198.18.0.0/15",    // benchmarking
	"198.51.100.0/24",  // documentation
	"203.0.113.0/24",   // documentation
	"240.0.0.0/4",      // reserved and broadcast
	"::/96",            // IPv4-compatible
	"64:ff9b::/96",     // NAT64: wraps any IPv4 address
	"64:ff9b:1::/48",   // local NAT64
	"100::/64",         // discard
	"2001::/23",        // protocol assignments, including Teredo
	"2001:db8::/32",    // documentation
	"2002::/16",        // 6to4: wraps any IPv4 address
	"fec0::/10",        // site-local
)

// CheckAddr refuses addresses that are not on the public internet, unless a
// CIDR exempts them.
func (p Policy) CheckAddr(ip netip.Addr) error {
	ip = ip.Unmap().WithZone("")
	for _, c := range p.AllowedCIDRs {
		if c.Contains(ip) {
			return nil
		}
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() { // the former covers loopback, link-local and multicast
		return fmt.Errorf("%w: the address is not public", ErrBlocked)
	}
	for _, s := range special {
		if s.Contains(ip) {
			return fmt.Errorf("%w: the address is not public", ErrBlocked)
		}
	}
	return nil
}

// control runs for every address the dialer tries, just before connecting.
func (p Policy) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: unexpected address", ErrBlocked)
	}
	return p.CheckAddr(ap.Addr())
}

// Transport returns a pooled transport that enforces p. It ignores proxy
// variables, since a proxy would connect on Loom's behalf and bypass the
// address check. RoundTrip never follows redirects.
func (p Policy) Transport() *Transport {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second, Control: p.control}
	return &Transport{policy: p, base: &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           1024,
		MaxIdleConnsPerHost:    256,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 256 << 10,
	}}
}

// Transport is an http.RoundTripper bound to a Policy.
type Transport struct {
	policy Policy
	base   *http.Transport
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := t.policy.CheckURL(r.URL); err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, err
	}
	return t.base.RoundTrip(r)
}

// CloseIdleConnections closes pooled connections.
func (t *Transport) CloseIdleConnections() { t.base.CloseIdleConnections() }
