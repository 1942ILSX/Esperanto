// Package web exposes a single Esperanto project over an authenticated HTTP API.
package web

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// ParseOrigin accepts a bare HTTPS origin, or HTTP on a literal loopback IP
// for a local listener or SSH tunnel. It never echoes configuration input,
// which might contain misplaced credentials.
func ParseOrigin(raw string) (*url.URL, error) {
	invalid := errors.New("expected an HTTPS origin or HTTP on a loopback IP, without credentials, path, query or fragment")
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" ||
		strings.ContainsAny(raw, "?#%") || strings.HasSuffix(u.Host, ":") {
		return nil, invalid
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if u.Scheme != "https" && (u.Scheme != "http" || err != nil || !ip.IsLoopback()) {
		return nil, invalid
	}
	if err != nil {
		for _, r := range u.Hostname() {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
				return nil, invalid
			}
		}
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || port[0] == '0' {
			return nil, invalid
		}
		if u.Scheme == "https" && n == 443 || u.Scheme == "http" && n == 80 {
			u.Host = strings.TrimSuffix(u.Host, ":"+port)
		}
	}
	u.Path = ""
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

// ValidToken ensures a token can be carried unchanged in an HTTP header.
func ValidToken(s string) bool {
	if len(s) == 0 || len(s) > 512 {
		return false
	}
	for _, r := range s {
		if r < '!' || r > '~' {
			return false
		}
	}
	return true
}
