package webpush

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const (
	// clientTimeout bounds one request to a push service, with connect, TLS and the answer.
	clientTimeout = 10 * time.Second
	// maxEndpointLength is the longest endpoint the server stores.
	maxEndpointLength = 2048
	// drainBytes is how much of an answer Send reads. The body is never used.
	drainBytes = 1024
)

// allowLocal lets the endpoint check and the dialer accept plain http and loopback
// addresses. Only the tests of this package set it, because they run a push service on
// 127.0.0.1.
var allowLocal bool

// CheckEndpoint says whether a browser may register this endpoint. The endpoint must be an
// https URL on port 443 with a host name or a public IP address, without user information
// and without a fragment. The host name is not resolved here: the client made by NewClient
// checks the address it connects to, which is the only check that holds against a name that
// changes its answer.
func CheckEndpoint(raw string) error {
	if len(raw) > maxEndpointLength {
		return errors.New("the push endpoint is too long")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return errors.New("the push endpoint is not a URL")
	}
	local := allowLocal && (u.Scheme == "http" || u.Scheme == "https") && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost")
	if local {
		return nil
	}
	if u.Scheme != "https" {
		return errors.New("the push endpoint is not https")
	}
	if u.User != nil || u.Fragment != "" {
		return errors.New("the push endpoint holds user information or a fragment")
	}
	if port := u.Port(); port != "" && port != "443" {
		return errors.New("the push endpoint uses a port other than 443")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		if !publicAddr(ip) {
			return errors.New("the push endpoint is not a public address")
		}
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") || !strings.Contains(host, ".") {
		return errors.New("the push endpoint is not a public host name")
	}
	return nil
}

// reserved are address ranges that Go does not report as private or loopback and that no
// push service uses.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // shared address space of carriers
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // translation prefix, it reaches IPv4 hosts
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("100::/64"),
}

// publicAddr reports whether ip is an address on the public internet: not loopback, private,
// link local, unique local, multicast, unspecified or in a reserved range. An IPv4 address in
// IPv6 form counts as the IPv4 address.
func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// checkConnect is the Control function of the dialer. It sees the address the socket is about
// to connect to, after name resolution, so it also covers a name that resolves to a private
// address.
func checkConnect(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return errors.New("webpush: refused to connect to an address that does not parse")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return errors.New("webpush: refused to connect to an address that does not parse")
	}
	if allowLocal && ip.IsLoopback() {
		return nil
	}
	if !publicAddr(ip) {
		return errors.New("webpush: refused to connect to a non public address")
	}
	return nil
}

// NewClient is the HTTP client for push services. It connects to public addresses only, uses
// no proxy, follows no redirect and gives up after a short time.
func NewClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: checkConnect}
	return &http.Client{
		Timeout: clientTimeout,
		Transport: &http.Transport{
			Proxy:                  nil,
			DialContext:            dialer.DialContext,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:    5 * time.Second,
			ResponseHeaderTimeout:  clientTimeout,
			MaxResponseHeaderBytes: 16 << 10,
			DisableKeepAlives:      true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
