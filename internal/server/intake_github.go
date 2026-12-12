package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/intake"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// The pace and the bounds of the poll of GitHub issues.
const (
	// intakePollEvery is how often a repository without a working issue hook is read.
	intakePollEvery = 5 * time.Minute
	// intakeHookedPollEvery is the pause for a repository whose hook sends issue events: the poll
	// is only a safety net there.
	intakeHookedPollEvery = time.Hour
	// intakePollBound is the size of one page of issues, intakePassBound how many issues one pass
	// reads of one repository. A longer list goes on in the next pass.
	intakePollBound = 50
	intakePassBound = 150
	// intakeRepoBound is how many repositories one pass reads.
	intakeRepoBound = 10
	// intakeCheckBound is how many waiting items one pass checks for a closed issue or a lost label.
	intakeCheckBound = 20
)

// ---- the webhook --------------------------------------------------------------------

// issuePayload is the part of an issues event the intake reads.
type issuePayload struct {
	Action string `json:"action"`
	Issue  *struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
		State   string `json:"state"`
		User    struct {
			Login string `json:"login"`
			ID    int64  `json:"id"`
		} `json:"user"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		PullRequest json.RawMessage `json:"pull_request"`
	} `json:"issue"`
}

// intakeIssueEvent takes an issues event of a hook. The body is signed, so its content counts
// as what GitHub said. The event is judged the same way a poll judges an issue: it creates or
// updates an item when the issue qualifies, and supersedes a new item when it does not any more.
// Nothing is written to GitHub, and a failure never fails the delivery.
func (s *Server) intakeIssueEvent(ctx context.Context, route store.WebhookRoute, body []byte) {
	var p issuePayload
	if json.Unmarshal(body, &p) != nil || p.Issue == nil {
		return
	}
	issue := intake.Issue{Repository: route.Repository, Number: p.Issue.Number, Title: p.Issue.Title, Body: p.Issue.Body,
		URL: p.Issue.HTMLURL, Open: p.Issue.State == "open", Author: p.Issue.User.Login, AuthorID: p.Issue.User.ID,
		IsPull: len(p.Issue.PullRequest) > 0 && string(p.Issue.PullRequest) != "null"}
	for _, l := range p.Issue.Labels {
		issue.Labels = append(issue.Labels, l.Name)
	}
	// A deleted or moved issue is gone for the intake whatever its last state said.
	if p.Action == "deleted" || p.Action == "transferred" {
		issue.Open = false
	}
	st := s.db.Workspace(route.WorkspaceID)
	sources, err := st.ListIntakeSources(ctx)
	if err != nil {
		s.log.Error("intake: list the sources", "workspace", route.WorkspaceID, "error", err)
		return
	}
	owner := s.ownerOf(ctx, st)
	for _, src := range sources {
		if src.Kind != intake.KindGitHubIssues || src.State != intake.SourceActive {
			continue
		}
		g := githubSettings(src.Settings)
		if !g.Applies(route.RepositoryID) {
			continue
		}
		if _, err := s.applyIssue(ctx, st, src, g, owner, route.RepositoryID, issue); err != nil {
			s.log.Warn("intake: an issue event was not taken", "workspace", route.WorkspaceID, "repository", route.Repository,
				"issue", issue.Number, "reason", err.Error())
		}
	}
}

// ownerOf is the GitHub account of the token of the workspace. It is empty without a token,
// and a source that takes only the issues of the owner takes none then.
func (s *Server) ownerOf(ctx context.Context, st *store.Store) intake.Owner {
	rec, err := st.TokenRecord(ctx)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Error("intake: read the token record", "workspace", st.WorkspaceID(), "error", err)
		}
		return intake.Owner{}
	}
	return intake.Owner{Login: rec.GitHubLogin, ID: rec.GitHubID}
}

// errSkipped is the error of an issue that the intake leaves out because its text breaks a rule.
// It says which rule and holds no text of the issue.
type errSkipped struct{ reason string }

func (e *errSkipped) Error() string { return "issue skipped: " + e.reason }

// applyIssue judges one issue for one source. A qualifying issue becomes an item, or updates
// its item, and an item in the mode auto becomes a work item at once. An issue that does not
// qualify supersedes the new item it made before. The outcome is empty when nothing was stored.
func (s *Server) applyIssue(ctx context.Context, st *store.Store, src store.IntakeSource, g intake.GitHubSettings, owner intake.Owner, repositoryID string, issue intake.Issue) (intake.Outcome, error) {
	if !g.Wants(issue, owner) {
		_, err := st.SupersedeIntake(ctx, src.ID, issue.ExternalID())
		return "", err
	}
	in := issue.Incoming()
	if err := in.Clean(); err != nil {
		return "", &errSkipped{reason: err.Error()}
	}
	outcome, item, err := st.ReceiveIntake(ctx, src.ID, repositoryID, in, true)
	if err != nil {
		return "", err
	}
	switch outcome {
	case intake.Created, intake.Updated, intake.Revived, intake.Unchanged:
		s.intakeAuto(ctx, st, src, item)
	}
	return outcome, nil
}

// ---- the poll -----------------------------------------------------------------------

// startIntakePoll starts the read of GitHub issues in the background when the workspace has an
// active github_issues source. The test for a source is one query, so a workspace without one
// costs no goroutine.
func (s *wsCtx) startIntakePoll(ctx context.Context) {
	sources, err := s.store.ListIntakeSources(ctx)
	if err != nil {
		s.logger().Error("tick: list the intake sources", "workspace", s.id, "error", err)
		return
	}
	var active bool
	for _, src := range sources {
		active = active || (src.Kind == intake.KindGitHubIssues && src.State == intake.SourceActive)
	}
	if !active || !s.intakePolling.CompareAndSwap(false, true) {
		return
	}
	s.background.Add(1)
	go func() {
		defer s.background.Done()
		defer s.intakePolling.Store(false)
		s.pollIntake(ctx, sources)
	}()
}

// pollIntake reads the labelled open issues of the repositories of the sources that are due, and
// then checks the waiting items. It only reads GitHub.
func (s *wsCtx) pollIntake(ctx context.Context, sources []store.IntakeSource) {
	owner := s.ownerOf(ctx, s.store)
	repos, err := s.store.ListRepositories(ctx)
	if err != nil {
		s.logger().Error("intake: list the repositories", "workspace", s.id, "error", err)
		return
	}
	live := s.liveHooks(ctx)
	read := 0
	for _, src := range sources {
		if src.Kind != intake.KindGitHubIssues || src.State != intake.SourceActive {
			continue
		}
		g := githubSettings(src.Settings)
		for _, repo := range repos {
			if ctx.Err() != nil || s.guard.rejected.Load() || read >= intakeRepoBound {
				return
			}
			if !g.Applies(repo.ID) {
				continue
			}
			if s.pollRepository(ctx, src, g, owner, repo, live[repo.ID]) {
				read++
			}
		}
	}
	s.checkIntakeItems(ctx)
}

// readIssues reads the pages of the labelled open issues since a time, oldest change first, up to
// intakePassBound issues. The time is inclusive, so every issue with the same change time as the
// cursor is read again and none is skipped.
func (s *wsCtx) readIssues(ctx context.Context, repo, label string, since time.Time) ([]github.Issue, error) {
	var all []github.Issue
	for page := 1; len(all) < intakePassBound; page++ {
		got, err := s.gh.ListIssues(ctx, repo, label, since, page, intakePollBound)
		if err != nil {
			return nil, err
		}
		all = append(all, got...)
		if len(got) < intakePollBound {
			break
		}
	}
	return all, nil
}

// pollRepository reads one repository for one source when it is due. It reports whether it read.
// The cursor is the change time of the last issue taken. A read that reached the bound of a pass
// leaves the repository due, so the next pass goes on. A source that holds the maximum of new
// items stops the read and keeps the cursor before the refused issue, so no issue is lost. An
// issue that breaks a text rule, or that the store fails on, is left out and counted with its
// reason: one issue never pins the cursor and never blocks the issues after it.
func (s *wsCtx) pollRepository(ctx context.Context, src store.IntakeSource, g intake.GitHubSettings, owner intake.Owner, repo store.Repository, hooked bool) bool {
	state, err := s.store.GetIntakePoll(ctx, src.ID, repo.ID)
	if err != nil {
		s.logger().Error("intake: read the poll state", "workspace", s.id, "error", err)
		return false
	}
	every := intakePollEvery
	if on, _ := s.store.WebhookIssuesEvent(ctx, repo.ID); hooked && on {
		every = intakeHookedPollEvery
	}
	now := s.now()
	if state.PolledAt != nil && now.Sub(*state.PolledAt) < every {
		return false
	}
	var since time.Time
	if state.Cursor != nil {
		since = *state.Cursor
	}
	issues, err := s.readIssues(ctx, repo.Name, g.Label, since)
	if err != nil {
		if !s.guard.rejected.Load() {
			s.logger().Warn("intake: read the issues of a repository failed", "workspace", s.id, "repository", repo.Name, "error", err)
		}
		// The next try comes after the usual pause, so a failing repository is not hammered.
		_ = s.store.SetIntakePoll(ctx, src.ID, repo.ID, store.IntakePoll{Cursor: state.Cursor, PolledAt: &now,
			RetryIssue: state.RetryIssue, RetryCount: state.RetryCount})
		return true
	}
	cursor := state.Cursor
	refused, transient := false, false
	var skips skipLog
	next := store.IntakePoll{}
	for _, gi := range issues {
		before := cursor
		if cursor == nil || gi.UpdatedAt.After(*cursor) {
			t := gi.UpdatedAt
			cursor = &t
		}
		outcome, err := s.applyIssue(ctx, s.store, src, g, owner, repo.ID, toIntakeIssue(repo.Name, gi))
		var skip *errSkipped
		switch {
		case errors.As(err, &skip):
			// A bad issue: its text breaks a rule. It is skipped and recorded at once.
			skips.add(skip.reason, gi.URL)
			s.logger().Warn("intake: an issue was skipped", "workspace", s.id, "repository", repo.Name, "issue", gi.Number, "reason", skip.reason)
		case err != nil:
			// A failure of the store, maybe a passing one. The cursor stays before the issue and
			// the next pass tries it again. After intakeRetryPasses passes it is skipped and
			// recorded, so one failing issue never blocks the others for long.
			retry := 1
			if state.RetryIssue == gi.Number {
				retry = state.RetryCount + 1
			}
			s.logger().Error("intake: take an issue failed", "workspace", s.id, "repository", repo.Name, "issue", gi.Number, "pass", retry, "error", err)
			if retry >= intakeRetryPasses {
				skips.add("the store failed on the issue in "+strconv.Itoa(intakeRetryPasses)+" passes in a row", gi.URL)
			} else {
				cursor, transient = before, true
				next.RetryIssue, next.RetryCount = gi.Number, retry
			}
		case outcome == intake.Refused:
			cursor, refused = before, true
		}
		if refused || transient {
			break
		}
	}
	next.Cursor, next.PolledAt = cursor, &now
	if (len(issues) >= intakePassBound && !refused) || transient {
		last := issues[len(issues)-1].UpdatedAt
		if !transient && state.Cursor != nil && last.Equal(*state.Cursor) {
			// A whole pass of issues share one change time: the read cannot move on. Step past
			// that second and say what was left out.
			t := last.Add(time.Second)
			next.Cursor = &t
			skips.add("more issues than one pass reads changed in the same second", "")
			s.logger().Warn("intake: too many issues share one change time", "workspace", s.id, "repository", repo.Name)
		}
		// More may wait, or an issue waits for its retry: leave the repository due.
		next.PolledAt = nil
	}
	if skips.count > 0 {
		if err := s.store.AddIntakeSkip(ctx, src.ID, repo.ID, skips.count, skips.reason, skips.link, now); err != nil {
			s.logger().Error("intake: record the skipped issues", "workspace", s.id, "error", err)
		}
	}
	if err := s.store.SetIntakePoll(ctx, src.ID, repo.ID, next); err != nil {
		s.logger().Error("intake: store the poll state", "workspace", s.id, "error", err)
	}
	return true
}

// intakeRetryPasses is in how many passes in a row the store may fail on one issue before the
// issue is skipped and recorded.
const intakeRetryPasses = 3

// skipLog collects the issues one read left out: how many, why and the link of the last one.
type skipLog struct {
	count        int
	reason, link string
}

func (k *skipLog) add(reason, link string) {
	k.count++
	k.reason = reason
	// Only an address of the web is kept, so the page never links to anything else.
	if len(link) <= intake.MaxLink && (strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://")) {
		k.link = link
	} else {
		k.link = ""
	}
}

// checkIntakeItems looks at the issues of a few waiting items and supersedes the item of an issue
// that is closed, lost its label or is gone. The list of the poll cannot show that: it holds
// only the open issues that carry the label.
func (s *wsCtx) checkIntakeItems(ctx context.Context) {
	items, err := s.store.IntakeToCheck(ctx, s.now().Add(-intakePollEvery), intakeCheckBound)
	if err != nil {
		s.logger().Error("intake: list the items to check", "workspace", s.id, "error", err)
		return
	}
	owner := s.ownerOf(ctx, s.store)
	sources, err := s.store.ListIntakeSources(ctx)
	if err != nil {
		s.logger().Error("intake: list the sources", "workspace", s.id, "error", err)
		return
	}
	bySource := map[string]store.IntakeSource{}
	for _, src := range sources {
		bySource[src.ID] = src
	}
	for _, item := range items {
		if ctx.Err() != nil || s.guard.rejected.Load() {
			return
		}
		src, ok := bySource[item.SourceID]
		hash := strings.LastIndex(item.ExternalID, "#")
		number, convErr := strconv.Atoi(item.ExternalID[hash+1:])
		if !ok || hash < 0 || convErr != nil || item.RepositoryName == "" {
			continue
		}
		g := githubSettings(src.Settings)
		gi, err := s.gh.GetIssue(ctx, item.RepositoryName, number)
		switch {
		case errors.Is(err, github.ErrNotFound):
			_, err = s.store.SupersedeIntake(ctx, src.ID, item.ExternalID)
		case err == nil:
			if !g.Wants(toIntakeIssue(item.RepositoryName, gi), owner) {
				_, err = s.store.SupersedeIntake(ctx, src.ID, item.ExternalID)
			}
		}
		if err != nil {
			if !s.guard.rejected.Load() {
				s.logger().Warn("intake: check an issue failed", "workspace", s.id, "error", err)
			}
			continue
		}
		if err := s.store.TouchIntakeChecked(ctx, item.ID, s.now()); err != nil {
			s.logger().Error("intake: note the check", "workspace", s.id, "error", err)
		}
	}
}

// toIntakeIssue converts an issue of the GitHub client.
func toIntakeIssue(repository string, i github.Issue) intake.Issue {
	return intake.Issue{Repository: repository, Number: i.Number, Title: i.Title, Body: i.Body, URL: i.URL,
		Open: i.State == "open", Author: i.Author, AuthorID: i.AuthorID, Labels: i.Labels, IsPull: i.IsPull}
}
