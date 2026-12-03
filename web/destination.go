package web

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

var forbidden = prefixes(
	// IANA IPv4 special-purpose space, multicast/reserved ranges, and the
	// Azure virtual platform address. Link-local metadata is covered by /16.
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "168.63.129.16/32",
	"169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24", "192.52.193.0/24",
	"192.88.99.0/24", "192.168.0.0/16", "192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24",
	"203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
	// IPv6 special-purpose space within the global unicast allocation.
	"2001::/23", "2001:db8::/32", "2002::/16", "2620:4f:8000::/48", "3fff::/20",
)
var globalV6 = netip.MustParsePrefix("2000::/3")

func prefixes(values ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(values))
	for i, v := range values {
		out[i] = netip.MustParsePrefix(v)
	}
	return out
}

func public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.Zone() != "" || !a.Is4() && !globalV6.Contains(a) {
		return false
	}
	for _, p := range forbidden {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func control(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 32 || r == 127 }) >= 0
}

// Check a reference before ResolveReference can remove dot segments.
func parse(raw string) (*url.URL, error) {
	if control(raw) || strings.ContainsAny(raw, "#\\") {
		return nil, ErrDestination
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil {
		return nil, ErrDestination
	}
	for _, part := range strings.Split(u.EscapedPath(), "/") {
		name, err := url.PathUnescape(part)
		if err != nil || name == "." || name == ".." || strings.ContainsAny(name, "/\\%") || control(name) {
			return nil, ErrDestination
		}
	}
	if q, err := url.QueryUnescape(u.RawQuery); err != nil || control(q) ||
		strings.IndexFunc(u.RawQuery, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return nil, ErrDestination
	}
	return u, nil
}

func canonical(u *url.URL) (*url.URL, error) {
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, ErrDestination
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") && port == "" {
		return nil, ErrDestination
	}
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != port {
			return nil, ErrDestination
		}
		if port == defaultPort(u.Scheme) {
			port = ""
		}
	}
	a, err := netip.ParseAddr(host)
	bracket := strings.HasPrefix(u.Host, "[")
	switch {
	case err == nil:
		if bracket != a.Is6() || a.Zone() != "" {
			return nil, ErrDestination
		}
		host = a.String()
	case bracket || !dnsName(host):
		return nil, ErrDestination
	}
	next := *u
	next.Host = host
	if port != "" {
		next.Host = net.JoinHostPort(host, port)
	} else if bracket {
		next.Host = "[" + host + "]"
	}
	if next.Path == "" {
		next.Path = "/"
	}
	return &next, nil
}

func defaultPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func dnsName(name string) bool {
	if len(name) > 253 || !strings.Contains(name, ".") {
		return false
	}
	labels := strings.Split(name, ".")
	// An all-numeric (including legacy hexadecimal components) hostname is
	// never treated as DNS; it must have parsed as a canonical IP literal.
	numeric := true
	for _, s := range labels {
		if s == "" || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
			return false
		}
		for _, r := range s {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
		part := s
		if strings.HasPrefix(s, "0x") && len(s) > 2 {
			part = s[2:]
		} else if strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			numeric = false
			continue
		}
		if strings.IndexFunc(part, func(r rune) bool { return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') }) >= 0 {
			numeric = false
		}
	}
	return !numeric
}
