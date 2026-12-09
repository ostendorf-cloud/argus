package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var blobSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Git modes of a tree entry that the index cares about.
const (
	// ModeFile is a regular file.
	ModeFile = "100644"
	// ModeExecutable is an executable regular file.
	ModeExecutable = "100755"
	// ModeSymlink is a symbolic link.
	ModeSymlink = "120000"
	// ModeTree is a directory.
	ModeTree = "040000"
)

// TreeEntry is one entry of a recursive tree.
type TreeEntry struct {
	Path string
	// Mode is the git mode as a string, for example "100644" or "120000".
	Mode string
	// Type is "blob", "tree" or "commit" (a submodule).
	Type string
	SHA  string
	Size int64
}

// TreeResult is the answer of Tree.
type TreeResult struct {
	// SHA is the sha of the tree object.
	SHA string
	// Entries is empty when NotModified is true.
	Entries []TreeEntry
	// ETag is the ETag of the answer, for the next request.
	ETag string
	// NotModified is true when GitHub answered 304 for the ETag that was sent.
	NotModified bool
	// Truncated is true when GitHub cut the list because the tree is too large.
	Truncated bool
}

// maxTreeEntries bounds how many entries one tree answer may hold in this client.
const maxTreeEntries = 100000

// Tree reads the whole tree of a ref (a branch name or a commit sha) in one call. With the
// ETag of the last answer, an unchanged tree answers 304, which costs no rate limit. The
// answer is bounded in size. A tree that GitHub reports as truncated comes back with
// Truncated set and the entries it did send.
func (c *Client) Tree(ctx context.Context, repo, ref, etag string) (TreeResult, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return TreeResult{}, err
	}
	if ref == "" {
		return TreeResult{}, fmt.Errorf("github: the ref is empty")
	}
	segs := strings.Split(ref, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	path := pathf(r, "/git/trees/"+strings.Join(segs, "/"), url.Values{"recursive": {"1"}})
	extra := http.Header{}
	if etag != "" {
		extra.Set("If-None-Match", etag)
	}
	status, header, raw, err := c.getRaw(ctx, path, acceptJSON, extra, jsonLimit)
	if err != nil {
		return TreeResult{}, fmt.Errorf("read tree %s of %s: %w", ref, repo, err)
	}
	if status == http.StatusNotModified {
		return TreeResult{ETag: etag, NotModified: true}, nil
	}
	var in struct {
		SHA       string `json:"sha"`
		Truncated bool   `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
			Size int64  `json:"size"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return TreeResult{}, fmt.Errorf("github: GET %s: decode response: %w", path, err)
	}
	if len(in.Tree) > maxTreeEntries {
		return TreeResult{}, fmt.Errorf("github: GET %s: %w (more than %d entries)", path, errTooLarge, maxTreeEntries)
	}
	out := TreeResult{SHA: in.SHA, ETag: header.Get("ETag"), Truncated: in.Truncated}
	for _, e := range in.Tree {
		out.Entries = append(out.Entries, TreeEntry{Path: e.Path, Mode: e.Mode, Type: e.Type, SHA: e.SHA, Size: e.Size})
	}
	return out, nil
}

// Blob reads the content of one blob by its sha. A blob of more than limit bytes fails with
// ErrTooLarge.
func (c *Client) Blob(ctx context.Context, repo, sha string, limit int64) ([]byte, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return nil, err
	}
	if !blobSHA.MatchString(sha) {
		return nil, fmt.Errorf("github: %q is not a blob sha", sha)
	}
	// Base64 inflates by a third, and the JSON adds a little.
	_, _, raw, err := c.getRaw(ctx, r.path("/git/blobs/"+sha), acceptJSON, nil, limit*4/3+4096)
	if err != nil {
		return nil, fmt.Errorf("read blob %s of %s: %w", sha, repo, err)
	}
	var in struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		Size     int64  `json:"size"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, fmt.Errorf("github: decode blob %s: %w", sha, err)
	}
	if in.Size > limit {
		return nil, fmt.Errorf("github: blob %s: %w (limit %d bytes)", sha, errTooLarge, limit)
	}
	if in.Encoding != "base64" {
		return nil, fmt.Errorf("github: blob %s has the encoding %q, want base64", sha, in.Encoding)
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(in.Content, "\n", ""))
	if err != nil {
		return nil, fmt.Errorf("github: decode blob %s: %w", sha, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("github: blob %s: %w (limit %d bytes)", sha, errTooLarge, limit)
	}
	return b, nil
}
