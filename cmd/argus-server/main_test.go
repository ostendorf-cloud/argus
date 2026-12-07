package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func noFile(string) ([]byte, error) { return nil, errors.New("no such file") }

func TestLoadConfigDefaults(t *testing.T) {
	c, err := loadConfig(env(map[string]string{
		"ARGUS_DATABASE_URL": "postgres://localhost/argus",
		"ARGUS_PUBLIC_URL":   "https://argus.example/",
		"ARGUS_GITHUB_TOKEN": "token",
	}), noFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.listen != ":8080" || c.pushSubject != "https://argus.example" || c.auth.PublicURL != "https://argus.example" ||
		c.server.PublicURL != "https://argus.example" || c.github.Token != "token" || c.github.PrivateKeyPEM != nil {
		t.Fatalf("config = %+v", c)
	}
	s := c.server
	if s.Tick != 15*time.Second || s.Lease != 90*time.Second || s.MaxWallTime != 45*time.Minute || s.CIGrace != 10*time.Minute ||
		s.ModelImplement != "" || s.ModelReview != "" {
		t.Fatalf("server config = %+v", s)
	}
}

func TestLoadConfigReadsEverything(t *testing.T) {
	c, err := loadConfig(env(map[string]string{
		"ARGUS_DATABASE_URL": "postgres://localhost/argus", "ARGUS_PUBLIC_URL": "https://argus.example",
		"ARGUS_LISTEN": "127.0.0.1:9000", "ARGUS_PUSH_SUBJECT": "mailto:owner@example.com",
		"ARGUS_OIDC_ISSUER": "https://id.example/realms/main", "ARGUS_OIDC_CLIENT_ID": "argus", "ARGUS_OIDC_CLIENT_SECRET": "s",
		"ARGUS_OWNER_SUBJECT": "sub", "ARGUS_OWNER_EMAIL": "owner@example.com", "ARGUS_OWNER_TOKEN": "t",
		"ARGUS_GITHUB_APP_ID": "42", "ARGUS_GITHUB_APP_PRIVATE_KEY_FILE": "/keys/app.pem",
		"ARGUS_MODEL_IMPLEMENT": "a", "ARGUS_MODEL_REVIEW": "b",
		"ARGUS_TICK": "5s", "ARGUS_LEASE": "2m", "ARGUS_MAX_WALL_TIME": "1h", "ARGUS_CI_GRACE": "30s",
	}), func(name string) ([]byte, error) {
		if name != "/keys/app.pem" {
			return nil, errors.New("wrong file")
		}
		return []byte("pem"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.listen != "127.0.0.1:9000" || c.pushSubject != "mailto:owner@example.com" || c.github.AppID != "42" ||
		string(c.github.PrivateKeyPEM) != "pem" || c.auth.OIDCIssuer != "https://id.example/realms/main" ||
		c.auth.OIDCClientID != "argus" || c.auth.OIDCClientSecret != "s" || c.auth.OwnerSubject != "sub" ||
		c.auth.OwnerEmail != "owner@example.com" || c.auth.OwnerToken != "t" {
		t.Fatalf("config = %+v", c.github.AppID)
	}
	s := c.server
	if s.Tick != 5*time.Second || s.Lease != 2*time.Minute || s.MaxWallTime != time.Hour || s.CIGrace != 30*time.Second ||
		s.ModelImplement != "a" || s.ModelReview != "b" {
		t.Fatalf("server config = %+v", s)
	}
}

func TestHTTPClientsBoundRedirectsAndTime(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request with Authorization %q reached another host", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/here", http.StatusMovedPermanently) })
	mux.HandleFunc("/here", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	get := func(c *http.Client, path string) (int, error) {
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer secret")
		resp, err := c.Do(req)
		if err != nil {
			return 0, err
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode, nil
	}

	gh := githubHTTPClient()
	if status, err := get(gh, "/moved"); err != nil || status != http.StatusNoContent {
		t.Errorf("GitHub client, redirect on the same host: %d, %v", status, err)
	}
	if _, err := get(gh, "/away"); err == nil || !strings.Contains(err.Error(), "redirect refused") {
		t.Errorf("GitHub client, redirect to another host: err = %v, want a refusal", err)
	}
	push := pushHTTPClient()
	for path, want := range map[string]int{"/moved": http.StatusMovedPermanently, "/away": http.StatusFound} {
		if status, err := get(push, path); err != nil || status != want {
			t.Errorf("push client on %s: %d, %v, want the redirect itself", path, status, err)
		}
	}
	if gh.Timeout != 30*time.Second || push.Timeout <= 0 {
		t.Errorf("timeouts: GitHub %s, push %s", gh.Timeout, push.Timeout)
	}
}

func TestLoadConfigNamesEveryProblem(t *testing.T) {
	_, err := loadConfig(env(map[string]string{
		"ARGUS_TICK": "soon", "ARGUS_LEASE": "-1s", "ARGUS_GITHUB_APP_PRIVATE_KEY_FILE": "/missing.pem",
	}), noFile)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{"ARGUS_DATABASE_URL", "ARGUS_PUBLIC_URL", "ARGUS_TICK", "ARGUS_LEASE", "ARGUS_GITHUB_APP_PRIVATE_KEY_FILE"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
}

func TestLoadConfigPrivateKeyFromEnvironment(t *testing.T) {
	c, err := loadConfig(env(map[string]string{
		"ARGUS_DATABASE_URL": "postgres://localhost/argus", "ARGUS_PUBLIC_URL": "https://argus.example",
		"ARGUS_GITHUB_APP_ID": "42", "ARGUS_GITHUB_APP_PRIVATE_KEY": "pem-text",
	}), func(name string) ([]byte, error) {
		t.Errorf("read file %q, want no file read", name)
		return nil, errors.New("no file")
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.github.AppID != "42" || string(c.github.PrivateKeyPEM) != "pem-text" {
		t.Fatalf("app id = %q, key of %d bytes", c.github.AppID, len(c.github.PrivateKeyPEM))
	}
}

func TestLoadConfigRefusesPrivateKeyTwice(t *testing.T) {
	c, err := loadConfig(env(map[string]string{
		"ARGUS_DATABASE_URL": "postgres://localhost/argus", "ARGUS_PUBLIC_URL": "https://argus.example",
		"ARGUS_GITHUB_APP_ID": "42", "ARGUS_GITHUB_APP_PRIVATE_KEY": "pem-text", "ARGUS_GITHUB_APP_PRIVATE_KEY_FILE": "/keys/app.pem",
	}), func(string) ([]byte, error) { return []byte("pem-file"), nil })
	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{"ARGUS_GITHUB_APP_PRIVATE_KEY ", "ARGUS_GITHUB_APP_PRIVATE_KEY_FILE"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error %q does not name %s", err, name)
		}
	}
	if strings.Contains(err.Error(), "pem-") {
		t.Errorf("error %q holds the key", err)
	}
	if c.github.PrivateKeyPEM != nil {
		t.Errorf("key of %d bytes was taken, want none", len(c.github.PrivateKeyPEM))
	}
}
