package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// MaxTags is how many tags Tags returns, and the page size it asks for.
const MaxTags = 100

// maxRedirects is how many redirects Tarball follows.
const maxRedirects = 3

var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Tag is a tag of a repository with the commit it names.
type Tag struct {
	Name string
	// SHA is the commit. For an annotated tag it is the commit the tag points to.
	SHA string
}

// getRaw performs one GET with the credential of the client. extra holds more request
// headers. It returns the status, the headers and the body, read up to limit bytes. A
// status of 400 or above is an *apiError. A 304 is no error.
func (c *Client) getRaw(ctx context.Context, path, accept string, extra http.Header, limit int64) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("github: GET %s: %w", path, err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	for k, v := range extra {
		req.Header[k] = v
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("github: GET %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return resp.StatusCode, nil, nil, &apiError{method: http.MethodGet, path: path, status: resp.StatusCode, message: errorMessage(raw)}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("github: GET %s: read body: %w", path, err)
	}
	if int64(len(raw)) > limit {
		return 0, nil, nil, fmt.Errorf("github: GET %s: %w (limit %d bytes)", path, errTooLarge, limit)
	}
	return resp.StatusCode, resp.Header, raw, nil
}

// Repo reads one repository: its name, its default branch and its visibility. It tells
// whether the token of the client reaches the repository at all: a repository that does not
// exist and one the token cannot see both give ErrNotFound.
func (c *Client) Repo(ctx context.Context, repo string) (RepoInfo, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return RepoInfo{}, err
	}
	var out repoJSON
	if err := c.call(ctx, r, http.MethodGet, r.path(""), nil, &out); err != nil {
		return RepoInfo{}, fmt.Errorf("read repository %s: %w", repo, err)
	}
	return RepoInfo(out), nil
}

// TagList is the answer of Tags.
type TagList struct {
	Tags []Tag
	// ETag is the ETag of the first page.
	ETag string
	// NotModified is true when GitHub answered 304 for the first page. Tags and Truncated are
	// empty then.
	NotModified bool
	// Truncated is true when the repository has more than MaxTags tags.
	Truncated bool
}

// pageTags reads one page of the tag list.
func (c *Client) pageTags(ctx context.Context, r repoRef, page int, extra http.Header) (int, http.Header, []Tag, int, error) {
	path := pathf(r, "/tags", url.Values{"per_page": {fmt.Sprint(MaxTags)}, "page": {fmt.Sprint(page)}})
	status, header, raw, err := c.getRaw(ctx, path, acceptJSON, extra, jsonLimit)
	if err != nil {
		return 0, nil, nil, 0, err
	}
	if status == http.StatusNotModified {
		return status, header, nil, 0, nil
	}
	var list []struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return 0, nil, nil, 0, fmt.Errorf("github: GET %s: decode response: %w", path, err)
	}
	var tags []Tag
	for _, t := range list {
		if t.Name == "" || !commitSHA.MatchString(t.Commit.SHA) {
			continue
		}
		tags = append(tags, Tag{Name: t.Name, SHA: t.Commit.SHA})
	}
	return status, header, tags, len(list), nil
}

// Tags lists up to MaxTags tags of the repository, with the commit each names. etag is the
// ETag of the first page of the last answer, or empty. With an etag, an unchanged first page
// answers 304, which costs no rate limit, and Tags reads nothing more. Without one it reads
// the first page and, when that page is full, looks at the next page to tell whether more
// than MaxTags tags exist.
func (c *Client) Tags(ctx context.Context, repo, etag string) (TagList, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return TagList{}, err
	}
	extra := http.Header{}
	if etag != "" {
		extra.Set("If-None-Match", etag)
	}
	status, header, tags, n, err := c.pageTags(ctx, r, 1, extra)
	if err != nil {
		return TagList{}, fmt.Errorf("list tags of %s: %w", repo, err)
	}
	if status == http.StatusNotModified {
		return TagList{ETag: etag, NotModified: true}, nil
	}
	out := TagList{Tags: tags, ETag: header.Get("ETag")}
	if n >= MaxTags {
		_, _, _, more, err := c.pageTags(ctx, r, 2, nil)
		if err != nil {
			return TagList{}, fmt.Errorf("list tags of %s: %w", repo, err)
		}
		out.Truncated = more > 0
	}
	return out, nil
}

// BranchHead returns the commit at the head of a branch. A branch that does not exist, for
// example in an empty repository, gives ErrNotFound.
func (c *Client) BranchHead(ctx context.Context, repo, branch string) (string, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return "", err
	}
	if branch == "" {
		return "", errors.New("github: the branch name is empty")
	}
	segs := strings.Split(branch, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	var out struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.call(ctx, r, http.MethodGet, r.path("/branches/"+strings.Join(segs, "/")), nil, &out); err != nil {
		return "", fmt.Errorf("read branch %s of %s: %w", branch, repo, err)
	}
	if !commitSHA.MatchString(out.Commit.SHA) {
		return "", fmt.Errorf("github: branch %s of %s has no commit", branch, repo)
	}
	return out.Commit.SHA, nil
}

// Tarball opens the gzip compressed tar archive of one commit. GitHub answers with a
// redirect to another host. The credential of the client goes to GitHub only: the redirect
// is followed by hand, and the request to the other host carries no Authorization header,
// whatever the two host names are. The redirect URL holds its own token, so no error text
// names it.
//
// The caller reads the body and closes it. A body of more than limit bytes ends with an
// error while it is read, so nothing is held in memory by this call. An announced length
// above limit fails at once.
func (c *Client) Tarball(ctx context.Context, repo, sha string, limit int64) (io.ReadCloser, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return nil, err
	}
	if !commitSHA.MatchString(sha) {
		return nil, fmt.Errorf("github: %q is not a commit SHA", sha)
	}
	path := r.path("/tarball/" + sha)
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, fmt.Errorf("github: GET %s: %w", path, err)
	}
	req.Header.Set("Accept", acceptJSON)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github: GET %s: %w", path, err)
	}
	redirected := false
	for hop := 0; isRedirect(resp.StatusCode); hop++ {
		loc := resp.Header.Get("Location")
		from := resp.Request.URL
		_ = resp.Body.Close()
		if hop >= maxRedirects {
			return nil, errors.New("github: the archive redirects too often")
		}
		redirected = true
		target, err := from.Parse(loc)
		if err != nil || loc == "" {
			return nil, errors.New("github: the archive redirect has no usable location")
		}
		// Plain http is only for a fake API on the same scheme, as in the tests.
		if target.Scheme != "https" && (target.Scheme != "http" || !strings.HasPrefix(c.base, "http://")) {
			return nil, errors.New("github: the archive redirects to a URL that is not https")
		}
		// No credential and no API headers for the other host.
		follow, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			return nil, errors.New("github: the archive redirect is not a valid URL")
		}
		follow.Header.Set("User-Agent", userAgent)
		if resp, err = hc.Do(follow); err != nil {
			// The error of the client names the URL, which holds a token. Say only the host.
			return nil, fmt.Errorf("github: fetch the archive from %s failed", target.Host)
		}
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		if !redirected {
			return nil, &apiError{method: http.MethodGet, path: path, status: resp.StatusCode, message: errorMessage(raw)}
		}
		return nil, fmt.Errorf("github: fetch the archive from %s: status %d", resp.Request.URL.Host, resp.StatusCode)
	}
	if resp.ContentLength > limit {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("github: GET %s: %w (limit %d bytes)", path, errTooLarge, limit)
	}
	return &limitedBody{rc: resp.Body, left: limit}, nil
}

func isRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// ErrTooLarge is wrapped by the error of a body that exceeds its limit.
var ErrTooLarge = errTooLarge

// limitedBody reads rc and fails with errTooLarge when more than left bytes are there.
type limitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		var one [1]byte
		n, err := b.rc.Read(one[:])
		if n > 0 {
			return 0, fmt.Errorf("github: the archive is larger than the limit: %w", errTooLarge)
		}
		return 0, err
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error { return b.rc.Close() }
