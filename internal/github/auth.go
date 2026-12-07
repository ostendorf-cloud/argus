package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// jwtBackdate moves the issue time into the past against clock drift, as GitHub advises.
	jwtBackdate = 60 * time.Second
	// jwtLifetime is the time until the JWT expires. GitHub allows at most 10 minutes.
	jwtLifetime = 8 * time.Minute
	// tokenSlack is how long before its expiry a cached installation token is replaced.
	tokenSlack = 5 * time.Minute
	// staticTokenLifetime is the ExpiresAt offset RepoToken reports in token mode.
	staticTokenLifetime = time.Hour
)

// appSigner signs the JWT a GitHub App authenticates with.
type appSigner struct {
	appID string
	key   *rsa.PrivateKey
}

// newAppSigner parses the private key, PEM with PKCS#1 or PKCS#8 content.
func newAppSigner(appID string, keyPEM []byte) (*appSigner, error) {
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, errors.New("github: the App private key is not PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return &appSigner{appID: appID, key: key}, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		// The parse error is left out on purpose: it must never echo key material.
		return nil, errors.New("github: the App private key is neither PKCS#1 nor PKCS#8")
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("github: the App private key is not an RSA key")
	}
	return &appSigner{appID: appID, key: key}, nil
}

// jwt returns a signed RS256 JWT of the App, issued at now.
func (s *appSigner) jwt(now time.Time) (string, error) {
	header := `{"alg":"RS256","typ":"JWT"}`
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-jwtBackdate).Unix(),
		"exp": now.Add(jwtLifetime).Unix(),
		"iss": s.appID,
	})
	if err != nil {
		return "", fmt.Errorf("github: encode the App JWT: %w", err)
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString([]byte(header)) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", errors.New("github: sign the App JWT failed")
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// installation is the App installation of one repository owner with its cached token.
type installation struct {
	mu      sync.Mutex
	id      int64
	token   string
	expires time.Time
}

// installationOf returns the cache entry of the owner of r.
func (c *Client) installationOf(r repoRef) *installation {
	key := strings.ToLower(r.owner)
	c.mu.Lock()
	defer c.mu.Unlock()
	inst, ok := c.installations[key]
	if !ok {
		inst = &installation{}
		c.installations[key] = inst
	}
	return inst
}

// lookupID returns the installation id, asking GitHub once per owner. inst.mu must be held.
func (c *Client) lookupID(ctx context.Context, inst *installation, r repoRef) (int64, error) {
	if inst.id != 0 {
		return inst.id, nil
	}
	jwt, err := c.app.jwt(c.now())
	if err != nil {
		return 0, err
	}
	path := r.path("/installation")
	raw, err := c.send(ctx, http.MethodGet, path, jwt, acceptJSON, nil, jsonLimit)
	if err != nil {
		return 0, err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ID == 0 {
		return 0, fmt.Errorf("github: GET %s: no installation id in the response", path)
	}
	inst.id = out.ID
	return inst.id, nil
}

// createToken asks GitHub for an installation token. A nil body means every repository
// and permission of the installation. inst.mu must be held.
func (c *Client) createToken(ctx context.Context, inst *installation, r repoRef, body any) (Token, error) {
	id, err := c.lookupID(ctx, inst, r)
	if err != nil {
		return Token{}, err
	}
	jwt, err := c.app.jwt(c.now())
	if err != nil {
		return Token{}, err
	}
	path := fmt.Sprintf("/app/installations/%d/access_tokens", id)
	raw, err := c.send(ctx, http.MethodPost, path, jwt, acceptJSON, body, jsonLimit)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// The installation is gone, for example after a reinstall. Look it up again next time.
			inst.id = 0
		}
		return Token{}, err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" || out.ExpiresAt.IsZero() {
		return Token{}, fmt.Errorf("github: POST %s: no token or expiry in the response", path)
	}
	return Token{Value: out.Token, ExpiresAt: out.ExpiresAt}, nil
}

// apiToken returns the credential for the client's own API calls on r: the configured
// token, or the cached installation token of the owner, renewed shortly before it expires.
func (c *Client) apiToken(ctx context.Context, r repoRef) (string, error) {
	if c.app == nil {
		return c.cfg.Token, nil
	}
	inst := c.installationOf(r)
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.token != "" && c.now().Before(inst.expires.Add(-tokenSlack)) {
		return inst.token, nil
	}
	tok, err := c.createToken(ctx, inst, r, nil)
	if err != nil {
		return "", err
	}
	inst.token, inst.expires = tok.Value, tok.ExpiresAt
	return inst.token, nil
}

// dropToken forgets the cached token of the owner of r when it still is the given one.
func (c *Client) dropToken(r repoRef, token string) {
	if c.app == nil {
		return
	}
	inst := c.installationOf(r)
	inst.mu.Lock()
	defer inst.mu.Unlock()
	if inst.token == token {
		inst.token = ""
	}
}

// RepoToken returns a short lived token for git on the one repository: fetch and push with
// write, fetch only without.
// App mode: a new installation token limited to the repository with contents write or read.
// Token mode: the configured token with an ExpiresAt one hour ahead. It cannot be narrowed,
// so write changes nothing there.
func (c *Client) RepoToken(ctx context.Context, repo string, write bool) (Token, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return Token{}, err
	}
	if c.app == nil {
		return Token{Value: c.cfg.Token, ExpiresAt: c.now().Add(staticTokenLifetime)}, nil
	}
	contents := "read"
	if write {
		contents = "write"
	}
	inst := c.installationOf(r)
	inst.mu.Lock()
	defer inst.mu.Unlock()
	tok, err := c.createToken(ctx, inst, r, map[string]any{
		"repositories": []string{r.name},
		"permissions":  map[string]string{"contents": contents},
	})
	if err != nil {
		return Token{}, fmt.Errorf("repo token for %s: %w", repo, err)
	}
	return tok, nil
}
