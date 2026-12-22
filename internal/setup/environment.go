package setup

import (
	"net"
	"net/url"
	"strings"
)

// environment names the Mimamori the question is about when it is not production (MIM-129): staging, or one running on
// this machine or its network. An address it does not know gets no name. The app holds the same rule, in
// src/shared/environment.ts.
func environment(api string) string {
	address, err := url.Parse(api)
	if err != nil {
		return ""
	}
	host := strings.ToLower(address.Hostname())
	first, _, _ := strings.Cut(host, ".")
	if strings.HasSuffix(first, "staging") {
		return "Mimamori Staging"
	}
	ip := net.ParseIP(host)
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || (ip != nil && (ip.IsLoopback() || ip.IsPrivate())) {
		return "Mimamori Local"
	}
	return ""
}
