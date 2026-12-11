package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// ErrHookPermission means GitHub refused to manage the webhooks of the repository: the token
// lacks the permission, or its user is no admin of the repository. A classic token needs the
// scope admin:repo_hook (write:repo_hook is enough), a fine-grained token the repository
// permission "Webhooks" with read and write.
var ErrHookPermission = errors.New("the token may not manage webhooks of the repository")

// HookEvents are the events Argus asks GitHub to send. The payloads of the first five are hints
// only. The event issues feeds the intake of GitHub issues. A hook made before that event was
// added lacks it and is made again by the owner, until then the poll of the intake covers it.
var HookEvents = []string{"check_run", "check_suite", "status", "pull_request", "push", "issues"}

// CreateHook creates a webhook on the repository: JSON bodies, signed with secret, for the
// events in HookEvents. It returns the id GitHub gave the hook. A refusal for a missing
// permission is ErrHookPermission. GitHub answers 404 for a repository the token cannot
// administer, so a 404 counts as a missing permission too.
func (c *Client) CreateHook(ctx context.Context, repo, hookURL, secret string) (int64, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return 0, err
	}
	body := map[string]any{
		"name":   "web",
		"active": true,
		"events": HookEvents,
		"config": map[string]any{
			"url":          hookURL,
			"content_type": "json",
			"secret":       secret,
			"insecure_ssl": "0",
		},
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err = c.call(ctx, r, http.MethodPost, r.path("/hooks"), body, &out)
	switch {
	case err == nil:
		if out.ID == 0 {
			return 0, fmt.Errorf("create webhook on %s: GitHub sent no hook id", repo)
		}
		return out.ID, nil
	case statusOf(err) == http.StatusForbidden || statusOf(err) == http.StatusNotFound:
		return 0, fmt.Errorf("create webhook on %s: %w: %s", repo, ErrHookPermission, messageOf(err))
	}
	return 0, fmt.Errorf("create webhook on %s: %w", repo, err)
}

// DeleteHook removes a webhook. A hook that does not exist is no error. A 403 is a missing
// permission, a 404 for a repository that is gone or a hook that was removed by hand.
func (c *Client) DeleteHook(ctx context.Context, repo string, hookID int64) error {
	r, err := parseRepo(repo)
	if err != nil {
		return err
	}
	err = c.call(ctx, r, http.MethodDelete, r.path(fmt.Sprintf("/hooks/%d", hookID)), nil, nil)
	switch {
	case err == nil, statusOf(err) == http.StatusNotFound:
		return nil
	case statusOf(err) == http.StatusForbidden:
		return fmt.Errorf("delete webhook %d of %s: %w: %s", hookID, repo, ErrHookPermission, messageOf(err))
	}
	return fmt.Errorf("delete webhook %d of %s: %w", hookID, repo, err)
}
