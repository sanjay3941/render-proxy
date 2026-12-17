// Package egress enforces the same destination policy for probes and relay calls.
package egress

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var denied = errors.New("destination denied")
var label = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

// IsGlobalUnicast alone includes private, test and special-purpose addresses.
var excluded = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}
var globalV6 = netip.MustParsePrefix("2000::/3")

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !globalV6.Contains(ip)) {
		return false
	}
	for _, prefix := range excluded {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func Origin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
		strings.ContainsAny(raw, "?#%") || (u.Path != "" && u.Path != "/") || strings.HasSuffix(u.Host, ":") {
		return nil, denied
	}
	u.Host = strings.ToLower(u.Host)
	host := u.Hostname()
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, denied
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !public(ip) || (ip.Is4() && strings.HasPrefix(u.Host, "[")) {
			return nil, denied
		}
	} else {
		if strings.ContainsAny(u.Host, "[]") || len(host) > 253 || !strings.Contains(host, ".") ||
			strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
			return nil, denied
		}
		for _, part := range strings.Split(host, ".") {
			if !label.MatchString(part) {
				return nil, denied
			}
		}
		if host[len(host)-1] < 'a' || host[len(host)-1] > 'z' {
			return nil, denied
		}
	}
	u.Path = ""
	return u, nil
}

type Dialer struct {
	allowed map[string]bool
	lookup  func(context.Context, string, string) ([]netip.Addr, error)
	dial    func(context.Context, string, string) (net.Conn, error)
}

func New(origins map[string]*url.URL) *Dialer {
	d := &Dialer{allowed: make(map[string]bool), lookup: net.DefaultResolver.LookupNetIP,
		dial: (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext}
	for _, u := range origins {
		port := u.Port()
		if port == "" {
			if u.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		d.allowed[net.JoinHostPort(u.Hostname(), port)] = true
	}
	return d
}

func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if !d.allowed[address] || network != "tcp" {
		return nil, denied
	}
	return d.dialPublic(ctx, address)
}

// WebTarget is exclusively for the opt-in personal proxy. The alias API
// continues to use its independent, exact host and port allowlist.
func WebTarget(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || (port != "80" && port != "443") || len(address) > 260 || host == "" ||
		strings.ContainsAny(host, "/\\@?#%") || net.JoinHostPort(host, port) != address {
		return false
	}
	u, err := Origin("https://" + address)
	return err == nil && strings.EqualFold(u.Hostname(), host) && !strings.HasSuffix(u.Hostname(), ".invalid")
}

func (d *Dialer) DialWeb(ctx context.Context, address string) (net.Conn, error) {
	if !WebTarget(address) {
		return nil, denied
	}
	return d.dialPublic(ctx, address)
}

func (d *Dialer) dialPublic(ctx context.Context, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	host, port, _ := net.SplitHostPort(address)
	ips, err := d.lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, denied
	}
	// Reject a mixed answer in full. Never resolve a name a second time at dial.
	for _, ip := range ips {
		if !public(ip) {
			return nil, denied
		}
	}
	for _, ip := range ips {
		var c net.Conn
		c, err = d.dial(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}
