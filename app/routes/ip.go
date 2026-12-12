package routes

import (
	"net"
	"net/http"
	"strings"
)

// remoteIP returns the peer address of a request, without its port.
func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return host
}

// firstForwardedFor returns the first usable address of an X-Forwarded-For
// chain, or "" when the header is missing or carries no parsable address.
func firstForwardedFor(header string) string {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part != "" && net.ParseIP(part) != nil {
			return part
		}
	}
	return ""
}

// TrustedClientIP resolves the client address of a request. Behind a reverse
// proxy the direct peer is the proxy, so the real client is the one the proxy
// recorded in a forwarding header; that header is only believed when the peer
// is a private or loopback address - a proxy on the same host or LAN - and is
// ignored when the request arrives from the open internet, where a client
// could forge it.
//
// It is installed as the echo IPExtractor, which makes c.RealIP() - and with
// it the access log and the click recording - report the real client instead
// of the proxy, in one place rather than duplicated per call site.
func TrustedClientIP(r *http.Request) string {
	peer := remoteIP(r)
	if ip := net.ParseIP(peer); ip != nil && (ip.IsPrivate() || ip.IsLoopback()) {
		for _, header := range []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP"} {
			if forwarded := firstForwardedFor(r.Header.Get(header)); forwarded != "" {
				return forwarded
			}
		}
	}
	return peer
}
