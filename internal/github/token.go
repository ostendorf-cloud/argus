package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Kinds of a personal access token.
const (
	// TokenClassic is a classic token. GitHub reports its scopes.
	TokenClassic = "classic"
	// TokenFineGrained is a fine-grained token. GitHub reports no scopes for it.
	TokenFineGrained = "fine_grained"
)

// TokenInfo is what GitHub reports about a token.
type TokenInfo struct {
	// Login and ID name the account the token acts for.
	Login string
	ID    int64
	// Kind is TokenClassic or TokenFineGrained.
	Kind string
	// Scopes are the scopes of a classic token. A fine-grained token has none.
	Scopes []string
	// Repositories counts the repositories the token reaches, at most MaxListedRepositories.
	Repositories int
	// Truncated is true when more repositories are reachable than counted.
	Truncated bool
}

// KindOfToken guesses the kind from the prefix. GitHub documents github_pat_ for fine-grained
// tokens and ghp_ for classic ones.
func KindOfToken(token string) string {
	if strings.HasPrefix(token, "github_pat_") {
		return TokenFineGrained
	}
	return TokenClassic
}

// Inspect asks GitHub what the token is: GET /user for the account and the scopes header,
// then the repository list for the count. A token GitHub rejects gives ErrUnauthorized.
func (c *Client) Inspect(ctx context.Context) (TokenInfo, error) {
	raw, header, err := c.sendH(ctx, http.MethodGet, "/user", c.cfg.Token, acceptJSON, nil, jsonLimit)
	if err != nil {
		return TokenInfo{}, err
	}
	var user struct {
		Login string `json:"login"`
		ID    int64  `json:"id"`
	}
	if err := json.Unmarshal(raw, &user); err != nil || user.Login == "" || user.ID == 0 {
		return TokenInfo{}, errors.New("github: GET /user: no account in the response")
	}
	info := TokenInfo{Login: user.Login, ID: user.ID, Kind: KindOfToken(c.cfg.Token)}
	if info.Kind == TokenClassic {
		for _, s := range strings.Split(header.Get("X-OAuth-Scopes"), ",") {
			if s = strings.TrimSpace(s); s != "" {
				info.Scopes = append(info.Scopes, s)
			}
		}
	}
	list, err := c.ListRepositories(ctx)
	if err != nil {
		return TokenInfo{}, fmt.Errorf("inspect token: %w", err)
	}
	info.Repositories = len(list.Repositories)
	info.Truncated = list.Truncated
	return info, nil
}
