package github

import (
	"errors"
	"net/http"
)

// Client talks to the GitHub API.
type Client struct {
	cfg  Config
	http *http.Client
}

// New checks the configuration and returns a client. hc nil means http.DefaultClient.
func New(cfg Config, hc *http.Client) (*Client, error) {
	return nil, errors.New("github: not implemented")
}
