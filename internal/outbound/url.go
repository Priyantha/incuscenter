// Package outbound rejects control-plane HTTP calls to link-local and cloud-metadata addresses.
// Loopback and RFC1918 stay allowed: homelab webhooks and tests use them.
package outbound

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Check reports whether raw may be dialed by the control plane.
// It blocks link-local unicast (169.254.0.0/16, fe80::/10), the unspecified
// address, and the well-known cloud metadata endpoints. DNS names are resolved
// and every answer is checked, so a public name that points at metadata fails too.
func Check(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("outbound URL must be http or https")
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "metadata.google.internal", "metadata.goog":
		return fmt.Errorf("outbound URL %q is a cloud metadata endpoint", raw)
	}
	ips, err := resolve(host)
	if err != nil {
		return fmt.Errorf("outbound URL host %q: %w", host, err)
	}
	for _, ip := range ips {
		if blocked(ip) {
			return fmt.Errorf("outbound URL %q resolves to blocked address %s", raw, ip)
		}
	}
	return nil
}

func resolve(host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	return net.LookupIP(host)
}

func blocked(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	if ip.Equal(net.ParseIP("100.100.100.200")) || ip.Equal(net.ParseIP("fd00:ec2::254")) {
		return true
	}
	return false
}
