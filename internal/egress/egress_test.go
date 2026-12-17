package egress

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"testing"
)

func TestOrigins(t *testing.T) {
	for _, s := range []string{"https://api.example.com", "http://example.org:8080/", "https://1.1.1.1", "https://[2606:4700:4700::1111]"} {
		if _, err := Origin(s); err != nil {
			t.Errorf("rejected %s", s)
		}
	}
	for _, s := range []string{"", "ftp://example.org", "http://user:pass@example.org", "http://example.org?url=x", "http://example.org/foo", "http://example.org#foo", "http://foo", "http://localhost", "http://a.internal", "http://1.2.3.999", "http://example.org:0", "http://example.org:65536", "http://[::1]", "http://127.0.0.1", "http://169.254.169.254", "http://a.local", "https://example.org:", "http://2130706433"} {
		if _, err := Origin(s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}
func TestSpecialNetworks(t *testing.T) {
	for _, addr := range []string{"0.0.0.0", "0.1.1.1", "127.1.2.3", "10.1.2.3", "172.20.0.1", "192.168.0.1", "100.100.100.200", "168.63.129.16", "169.254.169.254", "192.0.2.1", "198.18.1.1", "203.0.113.10", "224.0.0.1", "240.10.1.1", "::", "::1", "::ffff:10.0.0.1", "fd00:ec2::254", "fe80::1", "2001:db8::1", "64:ff9b::a00:1", "2002:7f00:1::", "ff02::1"} {
		if public(netip.MustParseAddr(addr)) {
			t.Errorf("did not reject %s", addr)
		}
	}
}
func TestDialPinsApprovedIPAndRechecksDNS(t *testing.T) {
	u, _ := Origin("https://api.example.org")
	d := New(map[string]*url.URL{"api": u})
	lookups, dials := 0, 0
	d.lookup = func(ctx context.Context, n, h string) ([]netip.Addr, error) {
		if h != "api.example.org" {
			t.Fatal(h)
		}
		lookups++
		ips := []netip.Addr{netip.MustParseAddr("1.1.1.1")}
		if lookups > 1 {
			ips = append(ips, netip.MustParseAddr("10.0.0.1"))
		}
		return ips, nil
	}
	stop := errors.New("test dial")
	d.dial = func(ctx context.Context, n, a string) (net.Conn, error) {
		dials++
		if a != "1.1.1.1:443" {
			t.Fatal(a)
		}
		return nil, stop
	}
	for i, host := range []string{"api.example.org:443", "api.example.org:443", "api.example.org:80", "other.example.org:443"} {
		_, err := d.DialContext(t.Context(), "tcp", host)
		if (i == 0 && err != stop) || (i > 0 && err != denied) {
			t.Fatal(i, err)
		}
	}
	if lookups != 2 || dials != 1 {
		t.Fatal(lookups, dials)
	}
}
