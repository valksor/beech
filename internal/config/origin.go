package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Origin is one server that a confined program can reach through the proxy.
type Origin struct {
	// Host is in lower case, without brackets and without a dot at its end.
	Host string
	Port int
}

// ParseOrigin reads "https://host[:port]" or "http://host[:port]".
func ParseOrigin(text string) (Origin, error) {
	refused := func(why string) (Origin, error) {
		return Origin{}, fmt.Errorf("the origin %q %s: write \"https://host\" or \"http://host:port\"", text, why)
	}
	found, err := url.Parse(text)
	switch {
	case err != nil:
		return refused("cannot be read")
	case found.Scheme != "https" && found.Scheme != "http":
		return refused("does not start with \"https://\" or \"http://\"")
	// Only the two parts are kept, so anything more would look approved and not count.
	case found.Opaque != "" || found.User != nil || found.Path != "" || found.RawQuery != "" || found.ForceQuery ||
		strings.Contains(text, "#"):
		return refused("has more than a host and a port")
	}
	result := Origin{Host: NormalHost(found.Hostname()), Port: 443}
	if found.Scheme == "http" {
		result.Port = 80
	}
	if address, err := netip.ParseAddr(result.Host); err == nil {
		if address.Zone() != "" {
			return refused("has a zone")
		}
	} else if !hostName(result.Host) {
		return refused("has no host that is a name or an address")
	}
	if port := found.Port(); port != "" {
		if result.Port, err = strconv.Atoi(port); err != nil || result.Port < 1 || result.Port > 65535 {
			return refused("has a port that is not from 1 to 65535")
		}
	} else if strings.HasSuffix(found.Host, ":") {
		return refused("has an empty port")
	}
	return result, nil
}

// NormalHost is the form in which two hosts are compared.
func NormalHost(host string) string {
	if address, err := netip.ParseAddr(host); err == nil {
		return address.String()
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// hostName accepts only ASCII, so that no name looks like another one.
func hostName(host string) bool {
	return host != "" && len(host) <= 253 && !strings.ContainsFunc(host, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' && r != '_'
	})
}
