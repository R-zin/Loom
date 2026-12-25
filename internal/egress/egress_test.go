package egress

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func mustParse(t *testing.T, hosts, cidrs string, allowHTTP bool) Policy {
	t.Helper()
	p, err := Parse(hosts, cidrs, allowHTTP)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckAddr(t *testing.T) {
	var p Policy
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "2606:4700::1111", "::ffff:8.8.8.8"} {
		if err := p.CheckAddr(netip.MustParseAddr(ip)); err != nil {
			t.Errorf("%s: %v", ip, err)
		}
	}
	for _, ip := range []string{
		"127.0.0.1", "127.9.9.9", "0.0.0.0", "0.1.2.3", "10.0.0.1", "172.16.5.4", "192.168.1.1", "169.254.169.254", "100.100.100.200",
		"168.63.129.16", "224.0.0.1", "255.255.255.255", "198.18.0.1", "::1", "::", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "::127.0.0.1",
		"fe80::1", "fe80::1%eth0", "fc00::1", "fd00:ec2::254", "ff02::1", "64:ff9b::7f00:1", "2002:7f00:1::", "2001:0:1::", "fec0::1",
	} {
		if err := p.CheckAddr(netip.MustParseAddr(ip)); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s was allowed", ip)
		}
	}
	p = mustParse(t, "", "10.1.0.0/16, fd12::/32", false)
	for ip, ok := range map[string]bool{"10.1.2.3": true, "::ffff:10.1.2.3": true, "10.2.0.1": false, "fd12::1": true, "169.254.169.254": false} {
		if err := p.CheckAddr(netip.MustParseAddr(ip)); (err == nil) != ok {
			t.Errorf("%s: %v", ip, err)
		}
	}
}

func TestCheckURL(t *testing.T) {
	p := mustParse(t, "api.example.com, *.trusted.test, 8.8.8.8", "", false)
	for raw, ok := range map[string]bool{
		"https://api.example.com/x": true, "https://API.example.com./x": true, "https://a.trusted.test": true, "https://a.b.trusted.test:8443": true,
		"https://8.8.8.8":          true,
		"http://api.example.com":   false, // unencrypted
		"https://trusted.test":     false, // the wildcard means subdomains
		"https://eviltrusted.test": false, "https://api.example.com.evil.test": false, "https://other.example.com": false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.CheckURL(u); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
	if err := (Policy{}).CheckURL(&url.URL{Scheme: "https", Host: "[::1]:443"}); !errors.Is(err, ErrBlocked) {
		t.Error("a literal loopback address was allowed")
	}
	for _, bad := range [][2]string{{"http://x", ""}, {"a b", ""}, {"*", ""}, {"", "10.0.0.0"}, {"", "x/8"}} {
		if _, err := Parse(bad[0], bad[1], false); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// "localhost" passes every name check, as any rebinding host would; only the
// check at connect time can stop it.
func TestTransportChecksResolvedAddress(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	target := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	fetch := func(p Policy) error {
		tr := p.Transport()
		defer tr.CloseIdleConnections()
		req, err := http.NewRequestWithContext(t.Context(), "GET", target, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.RoundTrip(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}
	t.Setenv("HTTP_PROXY", srv.URL) // must be ignored
	if err := fetch(Policy{AllowHTTP: true}); !errors.Is(err, ErrBlocked) || hits != 0 {
		t.Fatalf("err = %v, hits = %d", err, hits)
	}
	if err := fetch(mustParse(t, "", "127.0.0.0/8,::1/128", true)); err != nil || hits != 1 {
		t.Fatalf("err = %v, hits = %d", err, hits)
	}
}
