package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultBaseURL = "https://api.github.com"
	apiVersion     = "2022-11-28"
	userAgent      = "argus"
	acceptJSON     = "application/vnd.github+json"
	acceptDiff     = "application/vnd.github.diff"

	// jsonLimit bounds every JSON response body that is read.
	jsonLimit = 8 << 20
	// defaultDiffLimit bounds the diff of a pull request.
	defaultDiffLimit = 20 << 20
	// perPage is the page size of every paginated list.
	perPage = 100
	// maxPages bounds every pagination loop.
	maxPages = 50
	// maxMessage bounds the part of an error body that goes into an error.
	maxMessage = 500
)

// staticTokenLifetime is the ExpiresAt offset RepoToken reports. A personal access token has
// no short lifetime of its own, so the value only tells the runner when to ask again.
const staticTokenLifetime = time.Hour

// Client talks to the GitHub API in the name of one user, with the personal access token of
// that user. It is safe for concurrent use.
type Client struct {
	cfg  Config
	http *http.Client
	base string
	// now is the clock. Tests replace it.
	now func() time.Time
	// diffLimit is the largest diff Diff returns. Tests lower it.
	diffLimit int64
}

// New checks the configuration and returns a client. hc nil means http.DefaultClient.
func New(cfg Config, hc *http.Client) (*Client, error) {
	if cfg.Token == "" {
		return nil, errors.New("github: no token")
	}
	c := &Client{
		cfg:       cfg,
		http:      hc,
		base:      strings.TrimRight(cfg.BaseURL, "/"),
		now:       time.Now,
		diffLimit: defaultDiffLimit,
	}
	if c.http == nil {
		c.http = http.DefaultClient
	}
	if c.base == "" {
		c.base = defaultBaseURL
	}
	u, err := url.Parse(c.base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("github: the base URL is not an http or https URL")
	}
	return c, nil
}

// RepoToken returns the token for git on one repository. A personal access token cannot be
// narrowed, so write changes nothing and the whole token goes to the runner.
func (c *Client) RepoToken(_ context.Context, repo string, _ bool) (Token, error) {
	if _, err := parseRepo(repo); err != nil {
		return Token{}, err
	}
	return Token{Value: c.cfg.Token, ExpiresAt: c.now().Add(staticTokenLifetime)}, nil
}

// repoRef is a parsed "owner/repo".
type repoRef struct {
	owner string
	name  string
}

// parseRepo splits "owner/repo" and refuses everything else.
func parseRepo(repo string) (repoRef, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return repoRef{}, fmt.Errorf("github: repository %q is not owner/repo", repo)
	}
	return repoRef{owner: owner, name: name}, nil
}

// path returns the API path of the repository followed by suffix.
func (r repoRef) path(suffix string) string {
	return "/repos/" + url.PathEscape(r.owner) + "/" + url.PathEscape(r.name) + suffix
}

// apiError is a response of GitHub with a status of 400 or above.
type apiError struct {
	method  string
	path    string
	status  int
	message string
}

// Error names the request, the status and GitHub's message. It never holds a credential.
func (e *apiError) Error() string {
	s := fmt.Sprintf("github: %s %s: status %d", e.method, e.path, e.status)
	if e.message != "" {
		s += ": " + e.message
	}
	return s
}

// Unwrap maps status 404 to ErrNotFound and status 401 to ErrUnauthorized.
func (e *apiError) Unwrap() error {
	switch e.status {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusTooManyRequests:
		return ErrRateLimited
	case http.StatusForbidden:
		if strings.Contains(strings.ToLower(e.message), "rate limit") {
			return ErrRateLimited
		}
	}
	return nil
}

// statusOf returns the HTTP status of an error of GitHub, or 0 for any other error.
func statusOf(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.status
	}
	return 0
}

// messageOf returns GitHub's message of an error, or the error text for any other error.
func messageOf(err error) string {
	var ae *apiError
	if errors.As(err, &ae) && ae.message != "" {
		return ae.message
	}
	return err.Error()
}

// errorMessage extracts the message of a GitHub error body, shortened.
func errorMessage(body []byte) string {
	var parsed struct {
		Message string `json:"message"`
		Errors  []any  `json:"errors"`
	}
	msg := ""
	if json.Unmarshal(body, &parsed) == nil && parsed.Message != "" {
		msg = parsed.Message
		for _, e := range parsed.Errors {
			switch v := e.(type) {
			case string:
				msg += "; " + v
			case map[string]any:
				if m, ok := v["message"].(string); ok && m != "" {
					msg += "; " + m
				}
			}
		}
	} else {
		msg = strings.TrimSpace(string(body))
	}
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > maxMessage {
		msg = msg[:maxMessage] + "..."
	}
	return msg
}

// send performs one request with the given credential and returns the body, read up to
// limit bytes. A status of 400 or above is an *apiError. path may carry a query.
func (c *Client) send(ctx context.Context, method, path, credential, accept string, body any, limit int64) ([]byte, error) {
	raw, _, err := c.sendH(ctx, method, path, credential, accept, body, limit)
	return raw, err
}

// sendH is send that also returns the response headers.
func (c *Client) sendH(ctx context.Context, method, path, credential, accept string, body any, limit int64) ([]byte, http.Header, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, fmt.Errorf("github: %s %s: encode body: %w", method, path, err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return nil, nil, fmt.Errorf("github: %s %s: %w", method, path, err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+credential)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("github: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return nil, nil, &apiError{method: method, path: path, status: resp.StatusCode, message: errorMessage(raw)}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("github: %s %s: read body: %w", method, path, err)
	}
	if int64(len(raw)) > limit {
		return nil, nil, fmt.Errorf("github: %s %s: %w (limit %d bytes)", method, path, errTooLarge, limit)
	}
	return raw, resp.Header, nil
}

// errTooLarge marks a response body above the read limit.
var errTooLarge = errors.New("response body too large")

// call performs one API request for a repository with the client's own credential and
// decodes a JSON response into out when out is not nil.
func (c *Client) call(ctx context.Context, r repoRef, method, path string, body, out any) error {
	raw, err := c.callRaw(ctx, r, method, path, acceptJSON, body, jsonLimit)
	if err != nil {
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("github: %s %s: decode response: %w", method, path, err)
	}
	return nil
}

// callRaw is call without decoding, with a chosen Accept header and read limit.
func (c *Client) callRaw(ctx context.Context, _ repoRef, method, path, accept string, body any, limit int64) ([]byte, error) {
	return c.send(ctx, method, path, c.cfg.Token, accept, body, limit)
}

// pathf builds the path of a repository endpoint with an optional query.
func pathf(r repoRef, suffix string, query url.Values) string {
	p := r.path(suffix)
	if len(query) > 0 {
		p += "?" + query.Encode()
	}
	return p
}
