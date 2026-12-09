package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ostendorf-cloud/argus/internal/api"
)

func TestPublicConfigNeedsNoSession(t *testing.T) {
	e := newEnv(t)

	// Nobody is logged in, and the route answers. Every other route under /api/v1 does not.
	resp, err := e.anon.Get(e.url + "/api/v1/config")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var got api.PublicConfig
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || got.DefaultLocale != "en-US" || resp.Header.Get("Cache-Control") != "no-cache" ||
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("config = %d %+v, headers %v", resp.StatusCode, got, resp.Header)
	}
	for _, path := range []string{"/api/v1/settings", "/api/v1/config/more", "/api/v1/configs"} {
		if status := e.call(e.anon, http.MethodGet, path, nil, nil, nil); status != http.StatusUnauthorized {
			t.Errorf("GET %s without a session = %d, want 401", path, status)
		}
	}
	// Only GET is public. With a session the route answers the same.
	if status := e.call(e.anon, http.MethodPost, "/api/v1/config", api.PublicConfig{DefaultLocale: "de-DE"}, nil, nil); status != http.StatusUnauthorized {
		t.Errorf("POST without a session = %d, want 401", status)
	}
	e.must(http.StatusOK, http.MethodGet, "/api/v1/config", nil, &got)
	if got.DefaultLocale != "en-US" {
		t.Errorf("config with a session = %+v", got)
	}

	// The configured value comes back.
	german := New(Config{DefaultLocale: "de-DE"}, Deps{Auth: e.srv.auth})
	rec := httptest.NewRecorder()
	german.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/config", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"default_locale":"de-DE","webhooks":false}` {
		t.Errorf("configured locale: %d %s", rec.Code, rec.Body)
	}
}

func TestValidLocale(t *testing.T) {
	for _, tag := range []string{"en-US", "de-DE", "pt-BR", "fil-PH"} {
		if err := ValidLocale(tag); err != nil {
			t.Errorf("ValidLocale(%q) = %v", tag, err)
		}
	}
	for _, tag := range []string{"", "en_US", "en-us", "EN-US", "en-USA", "e-US", "en-US-x", "english", " en-US", "zh-Hans-CN"} {
		if err := ValidLocale(tag); err == nil {
			t.Errorf("ValidLocale(%q) passed", tag)
		}
	}
	// A bare language is the likely mistake. The error says what to write.
	for _, tag := range []string{"de", "EN", "fil"} {
		if err := ValidLocale(tag); err == nil || !strings.Contains(err.Error(), "names no region") || !strings.Contains(err.Error(), `"de-DE"`) {
			t.Errorf("ValidLocale(%q) = %v, want the hint to add a region", tag, err)
		}
	}
}
