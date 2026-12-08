// Package github is the GitHub client of the Argus server. It uses only the standard library.
//
// The server calls these methods of *Client. repo is always "owner/repo".
//
//	RepoToken(ctx, repo, write) (Token, error)
//	    A short lived token for git on this one repository, for the runner. With write it
//	    allows fetch and push, without only fetch.
//	    App mode: an installation token limited to the repository with contents write or read.
//	    Token mode: the configured token, which cannot be narrowed.
//	FindPR(ctx, repo, branch) (PR, bool, error)
//	    The open pull request whose head is branch of the repository itself, if any.
//	    A pull request from a fork never counts.
//	CreateDraftPR(ctx, repo, head, base, title, body) (PR, error)
//	GetPR(ctx, repo, number) (PR, error)
//	Diff(ctx, repo, number) (string, error)
//	    The unified diff of the pull request.
//	CI(ctx, repo, sha) (CIResult, error)
//	    The combined result of all check runs and commit statuses of the commit.
//	RerunFailed(ctx, repo, sha) error
//	    Starts the failed jobs of every failed workflow run of the commit again.
//	MarkReady(ctx, repo, number) error
//	    Turns a draft pull request into a ready one. A pull request that is ready already is no error.
//	Commits(ctx, repo, number) ([]Commit, error)
//	    The commits of the pull request with author, committer and signature verification.
//	ListRepositories(ctx) (RepoList, error)
//	    The repositories the credentials can reach, at most 1000, for the repository picker.
//	Merge(ctx, repo, number, sha, title, message) error
//	    Squash merges when the head still is sha, with title and message as the squash
//	    commit. ErrMergeBlocked when GitHub refuses the merge for a reason a new commit can
//	    fix: a conflict, a moved head, a failed rule.
//	ClosePR(ctx, repo, number) error
//	    Closes an open pull request without merging it.
//	CommentPR(ctx, repo, number, body) error
//	    Adds a comment to the pull request.
//	DeleteBranch(ctx, repo, branch) error
//	    Deletes a branch. A branch that does not exist is no error.
//	BranchExists(ctx, repo, branch) (bool, error)
//	    Whether the branch exists.
package github

import (
	"errors"
	"time"
)

// Config selects the credentials. Exactly one of the two modes must be set.
type Config struct {
	// AppID and PrivateKeyPEM select App mode. The key is the PEM the App settings offer.
	AppID         string
	PrivateKeyPEM []byte
	// Token selects token mode: one static token for everything. For development.
	Token string
	// BaseURL is the API root. Empty means https://api.github.com. Tests point it at a fake.
	BaseURL string
}

// Token is a credential for git over https with user "x-access-token".
type Token struct {
	Value     string
	ExpiresAt time.Time
}

// PR is a pull request.
type PR struct {
	Number int
	// Title is the subject of the squash commit GitHub would write by default.
	Title   string
	NodeID  string
	URL     string
	HeadSHA string
	Head    string
	// HeadRepo is the "owner/repo" the head branch lives in. Empty when that repository, a
	// fork, was deleted.
	HeadRepo string
	Base     string
	Draft    bool
	// State is "open" or "closed".
	State  string
	Merged bool
}

// CIState is the combined state of a commit.
type CIState string

const (
	// CIPending: at least one check is queued or running.
	CIPending CIState = "pending"
	// CIGreen: every check finished and none failed.
	CIGreen CIState = "green"
	// CIRed: at least one check failed and none is still running.
	CIRed CIState = "red"
	// CINone: the commit has no check run and no status at all.
	CINone CIState = "none"
)

// CIResult is the combined CI result of one commit.
type CIResult struct {
	State CIState
	// Infrastructure is true when every failure is outside the change: cancelled, timed out,
	// startup failure or stale. A failed test or build makes it false.
	Infrastructure bool
	// Summary names the failed checks, one per line, with their conclusion and URL. It goes
	// into the audit log and the rework brief.
	Summary string
}

// Commit is one commit of a pull request.
type Commit struct {
	SHA     string
	Message string
	// Author and committer as git recorded them.
	AuthorName, AuthorEmail       string
	CommitterName, CommitterEmail string
	// Verified is true when GitHub considers the signature of the commit valid.
	Verified bool
	// Reason is GitHub's reason for Verified: "valid", "unsigned", "unknown_key",
	// "unverified_email" and so on.
	Reason string
	// Parents is the number of parents. Two or more make a merge commit.
	Parents int
}

// VerificationPending reports whether GitHub could not check the signature yet: its
// verification service failed or was unavailable. The result is unknown then, not bad.
func (c Commit) VerificationPending() bool {
	return !c.Verified && (c.Reason == "gpgverify_error" || c.Reason == "gpgverify_unavailable")
}

// ErrTooManyCommits means the pull request has more commits than GitHub lists.
var ErrTooManyCommits = errors.New("pull request has too many commits to list")

// ErrMergeBlocked means GitHub refused the merge and a new commit can fix it.
var ErrMergeBlocked = errors.New("merge blocked")

// ErrNotFound means the repository, pull request or commit does not exist or is not visible.
var ErrNotFound = errors.New("not found on GitHub")
