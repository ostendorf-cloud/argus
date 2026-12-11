package webpush

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The tests of Send run a push service on 127.0.0.1, so they allow it. The tests of the
// checks below switch the allowance off.
func init() { allowLocal = true }

func strict(t *testing.T) {
	t.Helper()
	allowLocal = false
	t.Cleanup(func() { allowLocal = true })
}

func TestCheckEndpoint(t *testing.T) {
	strict(t)
	for _, ok := range []string{
		"https://fcm.googleapis.com/fcm/send/abc",
		"https://updates.push.services.mozilla.com:443/wpush/v2/abc",
		"https://web.push.apple.com/abc",
		"https://8.8.8.8/x",
	} {
		if err := CheckEndpoint(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "not a url", "http://fcm.googleapis.com/x", "ftp://push.example/x", "https:///x",
		"https://user:pw@push.example/x", "https://push.example/x#frag", "https://push.example:8443/x",
		"https://localhost/x", "https://app.localhost/x", "https://printer.local/x", "https://db.internal/x", "https://intranet/x",
		"https://127.0.0.1/x", "https://[::1]/x", "https://10.0.0.5/x", "https://172.16.3.4/x", "https://192.168.1.1/x",
		"https://169.254.169.254/x", "https://[fe80::1]/x", "https://[fd00::1]/x", "https://[fc00::1]/x",
		"https://0.0.0.0/x", "https://100.64.0.1/x", "https://[::ffff:127.0.0.1]/x", "https://[::ffff:10.0.0.1]/x",
		"https://[64:ff9b::7f00:1]/x", "https://224.0.0.1/x",
		"https://push.example/" + strings.Repeat("a", maxEndpointLength),
	} {
		if err := CheckEndpoint(bad); err == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

func TestSendChecksTheEndpointAgain(t *testing.T) {
	strict(t)
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	r := newReceiver(t)
	var hit bool
	service := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	t.Cleanup(service.Close)
	for _, endpoint := range []string{service.URL, "https://127.0.0.1/x", "http://push.example/x"} {
		err := Send(context.Background(), nil, r.subscription(endpoint), keys, "mailto:o@example.com", []byte("x"), time.Minute)
		if err == nil {
			t.Errorf("%s: Send accepted the endpoint", endpoint)
		}
	}
	if hit {
		t.Fatal("a request reached the service")
	}
}

func TestPublicAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "1.1.1.1": true, "2606:4700::1111": true, "93.184.216.34": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.31.0.1": false, "192.168.0.1": false, "169.254.1.1": false,
		"::1": false, "fe80::1": false, "fd12:3456::1": false, "::": false, "0.0.0.0": false,
		"::ffff:192.168.0.1": false, "::ffff:8.8.8.8": true, "100.100.100.100": false, "255.255.255.255": false,
	} {
		if got := publicAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("publicAddr(%s) = %v, want %v", addr, got, want)
		}
	}
}

// The dialer checks the address it connects to, so a name that resolves to a private address
// is refused after the name check passed.
func TestClientRefusesANameThatResolvesToALocalAddress(t *testing.T) {
	strict(t)
	service := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the service was reached") }))
	t.Cleanup(service.Close)
	_, port, _ := net.SplitHostPort(service.Listener.Addr().String())
	client := NewClient()
	// The name is public in form. The address behind it is loopback.
	tr := client.Transport.(*http.Transport)
	base := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return base(ctx, network, "127.0.0.1:"+port)
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://push.example.org/x", nil)
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("the client connected to a loopback address")
	}
	if !strings.Contains(err.Error(), "non public address") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckConnect(t *testing.T) {
	strict(t)
	var rc syscall.RawConn
	for addr, ok := range map[string]bool{"8.8.8.8:443": true, "127.0.0.1:443": false, "[::1]:443": false, "10.0.0.1:443": false, "bad": false, "push.example:443": false} {
		if err := checkConnect("tcp", addr, rc); (err == nil) != ok {
			t.Errorf("checkConnect(%s) = %v", addr, err)
		}
	}
}

func TestClientDoesNotFollowARedirect(t *testing.T) {
	var target bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { target = true }))
	t.Cleanup(other.Close)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(service.Close)
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	r := newReceiver(t)
	err = Send(context.Background(), nil, r.subscription(service.URL), keys, "mailto:o@example.com", []byte("x"), time.Minute)
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("err = %v", err)
	}
	if target {
		t.Fatal("the redirect was followed")
	}
}

func TestClientTimeout(t *testing.T) {
	client := NewClient()
	if client.Timeout <= 0 || client.Timeout > 15*time.Second {
		t.Fatalf("timeout = %v", client.Timeout)
	}
	if client.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("the client uses a proxy")
	}
}
