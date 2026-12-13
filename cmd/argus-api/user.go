package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ostendorf-cloud/argus/internal/github"
	"github.com/ostendorf-cloud/argus/internal/store"
)

// Bounds of the removal of webhooks at GitHub. One call gets hookCallTimeout, the whole step
// gets hookStepTimeout. A hook that is not reached in time is listed for a manual removal.
const (
	hookCallTimeout = 10 * time.Second
	hookStepTimeout = 60 * time.Second
)

// userStore is what the user commands need from the database.
type userStore interface {
	ListUsers(ctx context.Context) ([]store.UserRow, error)
	UserRemovalPlan(ctx context.Context, id string) (store.RemovalPlan, error)
	UserGitHubToken(ctx context.Context, userID string) (string, error)
	CloseUser(ctx context.Context, id string, now time.Time) error
	EraseUser(ctx context.Context, id string, purge bool) (store.Erased, error)
}

// hookDeleter removes a webhook at GitHub.
type hookDeleter interface {
	DeleteHook(ctx context.Context, repo string, hookID int64) error
}

// userDeps are the parts of the user commands that a test replaces.
type userDeps struct {
	// open connects to the database. The caller closes the returned function.
	open func(ctx context.Context) (userStore, func(), error)
	// github makes the client for the token of a user.
	github func(token string) (hookDeleter, error)
	in     io.Reader
	out    io.Writer
	now    func() time.Time
}

// newUserCommand builds argus-api user. It reads the same environment as the server, only
// ARGUS_DATABASE_URL is needed, and ARGUS_TOKEN_KEY for the removal of webhooks at GitHub.
func newUserCommand(deps userDeps) *cobra.Command {
	root := &cobra.Command{
		Use:           "user",
		Short:         "List and remove the users of this installation",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(newUserListCommand(deps), newUserRemoveCommand(deps))
	return root
}

func newUserListCommand(deps userDeps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the users with their workspace and what it holds",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			st, closeDB, err := deps.open(cmd.Context())
			if err != nil {
				return err
			}
			defer closeDB()
			users, err := st.ListUsers(cmd.Context())
			if err != nil {
				return err
			}
			return writeUsers(deps.out, users, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON for scripts")
	return cmd
}

// userJSON is one user in the JSON output. It holds no secret.
type userJSON struct {
	ID            string  `json:"id"`
	LoginWay      string  `json:"login_way"`
	Name          string  `json:"name"`
	WorkspaceID   string  `json:"workspace_id"`
	CreatedAt     string  `json:"created_at"`
	LastLoginAt   *string `json:"last_login_at"`
	Removed       bool    `json:"removed"`
	Devices       int     `json:"devices"`
	Repositories  int     `json:"repositories"`
	OpenWorkItems int     `json:"open_work_items"`
}

func writeUsers(w io.Writer, users []store.UserRow, asJSON bool) error {
	if asJSON {
		out := make([]userJSON, 0, len(users))
		for _, u := range users {
			j := userJSON{ID: u.ID, LoginWay: u.Kind, Name: u.Name, WorkspaceID: u.WorkspaceID,
				CreatedAt: u.CreatedAt.Format(time.RFC3339), Removed: u.Removed, Devices: u.Devices,
				Repositories: u.Repositories, OpenWorkItems: u.OpenWorkItems}
			if u.LastLoginAt != nil {
				s := u.LastLoginAt.Format(time.RFC3339)
				j.LastLoginAt = &s
			}
			out = append(out, j)
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tLOGIN WAY\tNAME\tWORKSPACE\tCREATED\tLAST LOGIN\tDEVICES\tREPOSITORIES\tOPEN ITEMS\tSTATE")
	for _, u := range users {
		last, state := "-", "active"
		if u.LastLoginAt != nil {
			last = u.LastLoginAt.Format("2006-01-02 15:04")
		}
		if u.Removed {
			state = "removed"
		}
		name := u.Name
		if name == "" {
			name = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\t%d\t%s\n", u.ID, u.Kind, name, u.WorkspaceID,
			u.CreatedAt.Format("2006-01-02 15:04"), last, u.Devices, u.Repositories, u.OpenWorkItems, state)
	}
	return tw.Flush()
}

func newUserRemoveCommand(deps userDeps) *cobra.Command {
	var purge, yes, skipGitHub bool
	cmd := &cobra.Command{
		Use:   "remove <id>",
		Short: "Remove a user: no sign in, no device, no stored credential",
		Long: `Remove a user. It works the same for Sign in with GitHub, OIDC and the owner token.

The user cannot sign in as before and every session ends at once. Every device is revoked and
the running runs end. The stored GitHub tokens, webhook secrets, intake keys and push
subscriptions are deleted. Webhooks that Argus made at GitHub are deleted there first, the ones
that cannot be deleted are listed. The profile name and email are emptied.

Without --purge the rows of the workspace stay, suspended, with the user anonymised. With
--purge the workspace and the user are deleted with all rows, the audit rows included.

The command prints what it will do and asks for the id again. --yes skips the question.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return removeUser(cmd.Context(), deps, args[0], purge, yes, skipGitHub)
		},
	}
	cmd.Flags().BoolVar(&purge, "purge", false, "delete the workspace and the user with all rows")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for the id again")
	cmd.Flags().BoolVar(&skipGitHub, "skip-github", false, "do not delete webhooks at GitHub, for an installation that is offline")
	return cmd
}

// removeUser runs the removal in three steps. First the user is cut off. Then the webhooks at
// GitHub are deleted with the stored token. Last the credentials are deleted, or with purge
// the workspace and the user.
func removeUser(ctx context.Context, deps userDeps, id string, purge, yes, skipGitHub bool) error {
	if !idForm.MatchString(id) {
		return fmt.Errorf("%q is not a user id: an id looks like 0b9e1c52-8f3a-4d6e-9a41-2c7d5e8f1a30, copy it from argus-api user list", id)
	}
	st, closeDB, err := deps.open(ctx)
	if err != nil {
		return err
	}
	defer closeDB()
	plan, err := st.UserRemovalPlan(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no user with the id %s", id)
	}
	if err != nil {
		return err
	}
	if plan.Clean && !purge {
		_, _ = fmt.Fprintf(deps.out, "User %s is already removed, nothing is left to do. Use --purge to delete the rows.\n", id)
		return nil
	}
	printPlan(deps.out, plan, purge, skipGitHub)
	if !yes {
		_, _ = fmt.Fprintf(deps.out, "Type the id %s to confirm: ", id)
		line, _ := bufio.NewReader(deps.in).ReadString('\n')
		if strings.TrimSpace(line) != id {
			return errors.New("the id does not match, nothing was changed")
		}
	}

	if err := st.CloseUser(ctx, id, deps.now()); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(deps.out, "Closed: sessions ended, devices revoked, running runs ended, workspace suspended.")
	var left []store.HookRef
	if !skipGitHub && len(plan.Hooks) > 0 {
		left = deleteHooks(ctx, deps, st, id, plan.Hooks)
		_, _ = fmt.Fprintf(deps.out, "Webhooks at GitHub: %d deleted, %d left.\n", len(plan.Hooks)-len(left), len(left))
	} else {
		left = plan.Hooks
	}
	erased, err := st.EraseUser(ctx, id, purge)
	if err != nil {
		return err
	}
	if purge {
		_, _ = fmt.Fprintln(deps.out, "Purged: the workspace and the user are deleted with all rows.")
	} else {
		_, _ = fmt.Fprintf(deps.out, "Erased: %d tokens, %d webhook secrets, %d intake keys, %d push subscriptions. The profile is emptied.\n",
			erased.Tokens, erased.Webhooks, erased.IntakeKeys, erased.PushSubscriptions)
	}
	if len(left) > 0 {
		_, _ = fmt.Fprintln(deps.out, "Remove these webhooks at GitHub by hand (repository, Settings, Webhooks):")
		for _, h := range left {
			_, _ = fmt.Fprintf(deps.out, "  %s  hook id %d  https://github.com/%s/settings/hooks/%d\n", h.Repository, h.HookID, h.Repository, h.HookID)
		}
	}
	_, _ = fmt.Fprintf(deps.out, "User %s is removed.\n", id)
	return nil
}

func printPlan(w io.Writer, p store.RemovalPlan, purge, skipGitHub bool) {
	mode := "keep the rows of the workspace, suspended, with the user anonymised"
	if purge {
		mode = "delete the workspace and the user with all rows, the audit rows included"
	}
	_, _ = fmt.Fprintf(w, "User %s (%s, %s), workspace %s\n", p.User.ID, p.User.Kind, orDash(p.User.Name), p.User.WorkspaceID)
	_, _ = fmt.Fprintf(w, "  sessions to end:           %d\n", p.Sessions)
	_, _ = fmt.Fprintf(w, "  devices to revoke:         %d\n", p.Devices)
	_, _ = fmt.Fprintf(w, "  running runs to end:       %d\n", p.RunningRuns)
	_, _ = fmt.Fprintf(w, "  tokens to delete:          %d\n", p.Tokens)
	_, _ = fmt.Fprintf(w, "  webhook secrets to delete: %d\n", p.Webhooks)
	_, _ = fmt.Fprintf(w, "  intake keys to delete:     %d\n", p.IntakeKeys)
	_, _ = fmt.Fprintf(w, "  push subscriptions:        %d\n", p.PushSubscription)
	_, _ = fmt.Fprintf(w, "  work items in workspace:   %d\n", p.WorkItems)
	if skipGitHub {
		_, _ = fmt.Fprintf(w, "  webhooks at GitHub:        %d, left alone (--skip-github), remove them by hand\n", len(p.Hooks))
	} else {
		_, _ = fmt.Fprintf(w, "  webhooks at GitHub:        %d to delete\n", len(p.Hooks))
	}
	_, _ = fmt.Fprintf(w, "  data of the workspace:     %s\n", mode)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// deleteHooks deletes the hooks at GitHub with the token of the user and returns the ones it
// could not delete. It never prints the token and never fails the removal.
func deleteHooks(ctx context.Context, deps userDeps, st userStore, userID string, hooks []store.HookRef) []store.HookRef {
	token, err := st.UserGitHubToken(ctx, userID)
	if err != nil {
		_, _ = fmt.Fprintf(deps.out, "No usable GitHub token (%s), the webhooks stay at GitHub.\n", reasonOf(err))
		return hooks
	}
	gh, err := deps.github(token)
	if err != nil {
		_, _ = fmt.Fprintf(deps.out, "No GitHub client (%s), the webhooks stay at GitHub.\n", reasonOf(err))
		return hooks
	}
	ctx, cancel := context.WithTimeout(ctx, hookStepTimeout)
	defer cancel()
	var left []store.HookRef
	for _, h := range hooks {
		callCtx, callCancel := context.WithTimeout(ctx, hookCallTimeout)
		err := gh.DeleteHook(callCtx, h.Repository, h.HookID)
		callCancel()
		if err != nil {
			left = append(left, h)
		}
	}
	return left
}

// reasonOf names the kind of a token error without any detail that could hold a secret.
func reasonOf(err error) string {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "the user has no token"
	case errors.Is(err, store.ErrNoVault):
		return "ARGUS_TOKEN_KEY is not set, set it or use --skip-github"
	case errors.Is(err, store.ErrOpen):
		return "no key opens the stored token"
	}
	return "the token cannot be read"
}

// idForm is the form of a user id: the text of a UUID, as the database makes it.
var idForm = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// realUserDeps connects to the database of the environment without migrating it. A schema
// that differs from this binary stops the command.
func realUserDeps(getenv func(string) string, in io.Reader, out io.Writer) userDeps {
	return userDeps{
		open: func(ctx context.Context) (userStore, func(), error) {
			url := getenv("ARGUS_DATABASE_URL")
			if url == "" {
				return nil, nil, errors.New("ARGUS_DATABASE_URL is not set")
			}
			// The command never migrates: the server of another version owns the schema.
			db, err := store.OpenReadOnlySchema(ctx, url)
			if err != nil {
				return nil, nil, fmt.Errorf("open the database: %w", err)
			}
			if err := db.CheckSchema(ctx); err != nil {
				db.Close()
				return nil, nil, err
			}
			// The key is only needed to open tokens. Without it the removal still works with --skip-github.
			var errs []error
			if box := vaultFromEnv(getenv, &errs); box != nil {
				db.SetVault(box)
			}
			return db, db.Close, nil
		},
		github: func(token string) (hookDeleter, error) {
			c, err := github.New(github.Config{Token: token}, githubHTTPClient())
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		in: in, out: out, now: time.Now,
	}
}
