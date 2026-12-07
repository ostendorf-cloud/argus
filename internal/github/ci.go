package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ErrNoFailedRun means the commit has no failed workflow run that RerunFailed could start again.
var ErrNoFailedRun = errors.New("no failed workflow run")

// checkRun is the part of a check run this package reads.
type checkRun struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
}

// commitStatus is the part of a commit status this package reads.
type commitStatus struct {
	State     string `json:"state"`
	Context   string `json:"context"`
	TargetURL string `json:"target_url"`
}

// workflowRun is the part of a workflow run this package reads.
type workflowRun struct {
	ID         int64  `json:"id"`
	Conclusion string `json:"conclusion"`
}

// pageQuery returns the query of one page of a list.
func pageQuery(page int, extra url.Values) url.Values {
	q := url.Values{"per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)}}
	for k, v := range extra {
		q[k] = v
	}
	return q
}

// paginate loads every page of a list. fetch returns the items of one page and the total
// count GitHub reports. It stops at the total, at an empty page, or at maxPages.
func paginate[T any](fetch func(page int) ([]T, int, error)) ([]T, error) {
	var all []T
	for page := 1; page <= maxPages; page++ {
		items, total, err := fetch(page)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if len(items) == 0 || len(all) >= total {
			return all, nil
		}
	}
	return nil, fmt.Errorf("github: more than %d pages of %d items", maxPages, perPage)
}

// checkRuns loads the latest check runs of the commit.
func (c *Client) checkRuns(ctx context.Context, r repoRef, sha string) ([]checkRun, error) {
	return paginate(func(page int) ([]checkRun, int, error) {
		var out struct {
			TotalCount int        `json:"total_count"`
			CheckRuns  []checkRun `json:"check_runs"`
		}
		path := pathf(r, "/commits/"+url.PathEscape(sha)+"/check-runs", pageQuery(page, nil))
		err := c.call(ctx, r, http.MethodGet, path, nil, &out)
		return out.CheckRuns, out.TotalCount, err
	})
}

// statuses loads the latest commit status of every context of the commit.
func (c *Client) statuses(ctx context.Context, r repoRef, sha string) ([]commitStatus, error) {
	return paginate(func(page int) ([]commitStatus, int, error) {
		var out struct {
			TotalCount int            `json:"total_count"`
			Statuses   []commitStatus `json:"statuses"`
		}
		path := pathf(r, "/commits/"+url.PathEscape(sha)+"/status", pageQuery(page, nil))
		err := c.call(ctx, r, http.MethodGet, path, nil, &out)
		return out.Statuses, out.TotalCount, err
	})
}

// infrastructureConclusions are the failures outside the change.
var infrastructureConclusions = map[string]bool{
	"cancelled":       true,
	"timed_out":       true,
	"startup_failure": true,
	"stale":           true,
}

// passed reports whether a conclusion of a completed check run counts as passed.
func passed(conclusion string) bool {
	switch conclusion {
	case "success", "neutral", "skipped":
		return true
	}
	return false
}

// combine applies the CI rules to the check runs and commit statuses of one commit.
// A conclusion it does not know counts as a failure inside the change.
func combine(runs []checkRun, statuses []commitStatus) CIResult {
	if len(runs) == 0 && len(statuses) == 0 {
		return CIResult{State: CINone}
	}
	pending := false
	infrastructure := true
	var failed []string
	fail := func(name, conclusion, link string) {
		failed = append(failed, strings.TrimSpace(name+" "+conclusion+" "+link))
		infrastructure = infrastructure && infrastructureConclusions[conclusion]
	}
	for _, run := range runs {
		switch {
		case run.Status != "completed":
			pending = true
		case !passed(run.Conclusion):
			conclusion := run.Conclusion
			if conclusion == "" {
				conclusion = "unknown"
			}
			fail(run.Name, conclusion, run.HTMLURL)
		}
	}
	for _, st := range statuses {
		switch st.State {
		case "success":
		case "pending":
			pending = true
		default:
			// failure, error, or a state this package does not know.
			fail(st.Context, st.State, st.TargetURL)
		}
	}
	res := CIResult{Summary: strings.Join(failed, "\n")}
	switch {
	case pending:
		res.State = CIPending
	case len(failed) > 0:
		res.State = CIRed
		res.Infrastructure = infrastructure
	default:
		res.State = CIGreen
	}
	return res
}

// CI returns the combined result of all check runs and commit statuses of the commit.
func (c *Client) CI(ctx context.Context, repo, sha string) (CIResult, error) {
	r, err := parseRepo(repo)
	if err != nil {
		return CIResult{}, err
	}
	runs, err := c.checkRuns(ctx, r, sha)
	if err != nil {
		return CIResult{}, fmt.Errorf("check runs of %s@%s: %w", repo, sha, err)
	}
	statuses, err := c.statuses(ctx, r, sha)
	if err != nil {
		return CIResult{}, fmt.Errorf("statuses of %s@%s: %w", repo, sha, err)
	}
	return combine(runs, statuses), nil
}

// rerunnable reports whether a workflow run ended in a way its failed jobs can start again.
func rerunnable(conclusion string) bool {
	switch conclusion {
	case "failure", "cancelled", "timed_out", "startup_failure":
		return true
	}
	return false
}

// RerunFailed starts the failed jobs of every failed workflow run of the commit again.
// It returns ErrNoFailedRun when the commit has no such run. It tries every run and
// returns all errors joined.
func (c *Client) RerunFailed(ctx context.Context, repo, sha string) error {
	r, err := parseRepo(repo)
	if err != nil {
		return err
	}
	runs, err := paginate(func(page int) ([]workflowRun, int, error) {
		var out struct {
			TotalCount   int           `json:"total_count"`
			WorkflowRuns []workflowRun `json:"workflow_runs"`
		}
		path := pathf(r, "/actions/runs", pageQuery(page, url.Values{"head_sha": {sha}}))
		err := c.call(ctx, r, http.MethodGet, path, nil, &out)
		return out.WorkflowRuns, out.TotalCount, err
	})
	if err != nil {
		return fmt.Errorf("workflow runs of %s@%s: %w", repo, sha, err)
	}
	var errs []error
	started := 0
	for _, run := range runs {
		if !rerunnable(run.Conclusion) {
			continue
		}
		started++
		path := r.path(fmt.Sprintf("/actions/runs/%d/rerun-failed-jobs", run.ID))
		if err := c.call(ctx, r, http.MethodPost, path, nil, nil); err != nil {
			errs = append(errs, fmt.Errorf("rerun workflow run %d of %s: %w", run.ID, repo, err))
		}
	}
	if started == 0 {
		return fmt.Errorf("rerun failed jobs of %s@%s: %w", repo, sha, ErrNoFailedRun)
	}
	return errors.Join(errs...)
}
