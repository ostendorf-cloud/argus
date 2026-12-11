package runner

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// CheckServerURL says whether the runner may talk to this server address. The address must
// use https. Plain http is accepted for a loopback address only, which is the local trial:
// localhost, 127.0.0.0/8 and ::1. User information in the address is refused.
func CheckServerURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("the server address %q is not a URL with a host. Use an address such as https://argus.example", shorten(raw, 80))
	}
	if u.User != nil {
		return errors.New("the server address holds user information. Remove it, the runner signs its requests with the device key")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("the server address holds a query or a fragment. Use the plain address of the server")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("the server address %s uses plain http. The runner needs https, and accepts http only for localhost, 127.0.0.1 and ::1", shorten(raw, 80))
	default:
		return fmt.Errorf("the server address %q has the scheme %q. The runner needs https", shorten(raw, 80), u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// refuseRedirect makes the HTTP client return a redirect as it is. The runner never follows
// one: its signed requests and the answers with a job go to the configured address only.
func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// redirectError is the error for an answer that redirects.
func redirectError(resp *http.Response) error {
	where := shorten(resp.Header.Get("Location"), 120)
	if where == "" {
		where = "another address"
	}
	return fmt.Errorf("the server answered %d and redirects to %s. The runner does not follow redirects. Enrol or configure the final https address of the server", resp.StatusCode, where)
}
