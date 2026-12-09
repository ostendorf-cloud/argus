package ghoauth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
)

// Scopes for the signing keys of the account. GitHub documents read:ssh_signing_key for the list
// and write:ssh_signing_key for adding a key. A broader scope includes the narrower one.
const (
	ScopeReadSigningKey  = "read:ssh_signing_key"
	ScopeAdminSigningKey = "admin:ssh_signing_key"
)

// CanListSigningKeys reports whether the granted scopes allow GET /user/ssh_signing_keys.
func CanListSigningKeys(granted []string) bool {
	return slices.ContainsFunc([]string{ScopeReadSigningKey, ScopeSigningKey, ScopeAdminSigningKey},
		func(s string) bool { return slices.Contains(granted, s) })
}

// CanAddSigningKey reports whether the granted scopes allow POST /user/ssh_signing_keys.
func CanAddSigningKey(granted []string) bool {
	return slices.Contains(granted, ScopeSigningKey) || slices.Contains(granted, ScopeAdminSigningKey)
}

// ErrNoSigningKeyScope means GitHub refused to list or add signing keys because the token lacks
// the scope. GitHub answers 404 for a token without the scope on the list and 403 or 404 on the
// add call.
var ErrNoSigningKeyScope = errors.New("ghoauth: the token has no scope for signing keys")

// RefusedError is a key GitHub refuses (status 422). Reason is the text of GitHub, cleaned.
type RefusedError struct{ Reason string }

func (e *RefusedError) Error() string { return "ghoauth: GitHub refuses the key: " + e.Reason }

// SigningKey is one signing key of the account.
type SigningKey struct {
	ID    int64  `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
}

// SigningKeys lists the signing keys of the account, GET /user/ssh_signing_keys.
func (c *Client) SigningKeys(ctx context.Context, token string) ([]SigningKey, error) {
	var out []SigningKey
	for page := 1; page <= maxPages; page++ {
		var got []SigningKey
		status, _, err := c.do(ctx, http.MethodGet, token, fmt.Sprintf("/user/ssh_signing_keys?per_page=100&page=%d", page), nil, &got)
		if err != nil {
			return nil, err
		}
		if status == http.StatusForbidden || status == http.StatusNotFound {
			return nil, ErrNoSigningKeyScope
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("ghoauth: GET /user/ssh_signing_keys: status %d", status)
		}
		out = append(out, got...)
		if len(got) < 100 {
			break
		}
	}
	return out, nil
}

// AddSigningKey registers a public key as a signing key of the account, POST
// /user/ssh_signing_keys. A key GitHub refuses gives a *RefusedError.
func (c *Client) AddSigningKey(ctx context.Context, token, title, key string) error {
	body, err := json.Marshal(map[string]string{"title": title, "key": key})
	if err != nil {
		return err
	}
	var rejected struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	status, _, err := c.do(ctx, http.MethodPost, token, "/user/ssh_signing_keys", body, &rejected)
	if err != nil {
		return err
	}
	switch status {
	case http.StatusCreated, http.StatusOK:
		return nil
	case http.StatusForbidden, http.StatusNotFound:
		return ErrNoSigningKeyScope
	case http.StatusUnprocessableEntity:
		reason := rejected.Message
		for _, e := range rejected.Errors {
			if e.Message != "" {
				reason = e.Message
				break
			}
		}
		return &RefusedError{Reason: cleanReason(reason)}
	}
	return fmt.Errorf("ghoauth: POST /user/ssh_signing_keys: status %d", status)
}

// cleanReason shortens text from GitHub before it reaches a page: printable, one line, short.
func cleanReason(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "GitHub gave no reason"
	}
	return clip(s, 200)
}

// do sends one request with the token and decodes a JSON answer of a status below 400 into
// out, and the error body of 422 as well. A 401 is ErrBadToken, a status of 500 or above and a
// network error are ErrTemporary. Other statuses come back for the caller to judge.
func (c *Client) do(ctx context.Context, method, token, path string, body []byte, out any) (int, http.Header, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.cfg.APIBase+path, rd)
	if err != nil {
		return 0, nil, errors.New("ghoauth: not a URL")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	name := method + " " + strings.SplitN(path, "?", 2)[0]
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %s: %w", ErrTemporary, name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return resp.StatusCode, resp.Header, ErrBadToken
	case resp.StatusCode >= 500:
		return resp.StatusCode, resp.Header, fmt.Errorf("%w: %s: status %d", ErrTemporary, name, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusUnprocessableEntity {
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out); err != nil && !errors.Is(err, io.EOF) {
			// A 201 with a body we do not read is still a success.
			if resp.StatusCode != http.StatusCreated {
				return resp.StatusCode, resp.Header, fmt.Errorf("ghoauth: %s: the answer is not the expected JSON", name)
			}
		}
	}
	return resp.StatusCode, resp.Header, nil
}
