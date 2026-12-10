package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// ErrInvalidPolicy means the policy holds a value the database would refuse.
var ErrInvalidPolicy = errors.New("invalid repository policy")

const policyColumns = `write_agent_files, change_instruction_files, write_skills, write_decisions, write_concept, use_repository_knowledge,
	argus_merges, pull_request_mode, branch_done, fork`

// policyScan holds the scan targets of policyColumns.
type policyScan struct {
	p          core.RepositoryPolicy
	mode, done string
}

func (x *policyScan) dest() []any {
	p := &x.p
	return []any{&p.WriteAgentFiles, &p.ChangeInstructionFiles, &p.WriteSkills, &p.WriteDecisions, &p.WriteConcept, &p.UseRepositoryKnowledge,
		&p.ArgusMerges, &x.mode, &x.done, &p.Fork}
}

func (x *policyScan) policy() core.RepositoryPolicy {
	p := x.p
	p.PullRequestMode = core.PullRequestMode(x.mode)
	p.BranchDone = core.BranchDone(x.done)
	return p
}

// validPolicy checks the values of a policy.
func validPolicy(p core.RepositoryPolicy) error {
	switch p.PullRequestMode {
	case core.PullRequestReady, core.PullRequestDraft, core.PullRequestNone:
	default:
		return fmt.Errorf("%w: pull request mode %q", ErrInvalidPolicy, p.PullRequestMode)
	}
	switch p.BranchDone {
	case core.BranchDoneOwner, core.BranchDoneUpstream:
	default:
		return fmt.Errorf("%w: branch done %q", ErrInvalidPolicy, p.BranchDone)
	}
	if !core.ValidFork(p.Fork) {
		return fmt.Errorf("%w: fork %q", ErrInvalidPolicy, p.Fork)
	}
	return nil
}

// RepositoryPolicy returns the advanced settings of a repository. It also reads a repository
// that was removed, so the cleanup of a cancelled item still finds the fork. The later changes
// that write decision records and the concept read write_decisions and write_concept here.
func (s *Store) RepositoryPolicy(ctx context.Context, repositoryID string) (core.RepositoryPolicy, error) {
	return s.policyOf(ctx, s.pool, repositoryID)
}

func (s *Store) policyOf(ctx context.Context, q querier, repositoryID string) (core.RepositoryPolicy, error) {
	var x policyScan
	err := q.QueryRow(ctx, `SELECT `+policyColumns+` FROM repository WHERE id = $1 AND workspace_id = $2`,
		repositoryID, s.workspaceID).Scan(x.dest()...)
	if err != nil {
		return core.RepositoryPolicy{}, fmt.Errorf("get policy of %s: %w", repositoryID, notFound(err))
	}
	return x.policy(), nil
}

// SetRepositoryPolicy replaces the advanced settings of a repository. A change of the fork, the
// pull request mode, the end of a branch or the merge switch
// fails with ErrRepositoryBusy while a work item of the repository holds a branch or a pull request, because
// its branch lives in the old place.
func (s *Store) SetRepositoryPolicy(ctx context.Context, repositoryID string, p core.RepositoryPolicy) error {
	if err := validPolicy(p); err != nil {
		return err
	}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var old core.RepositoryPolicy
		var mode, done string
		if err := tx.QueryRow(ctx, `SELECT fork, pull_request_mode, branch_done, argus_merges FROM repository
			WHERE id = $1 AND workspace_id = $2 AND removed_at IS NULL FOR UPDATE`,
			repositoryID, s.workspaceID).Scan(&old.Fork, &mode, &done, &old.ArgusMerges); err != nil {
			return notFound(err)
		}
		// The place of the branches and the way the work ends are read again by every pass of the
		// loop. An item that holds a branch or a pull request would wait for something that no
		// longer exists, so none of them changes while such an item is open.
		if old.Fork != p.Fork || mode != string(p.PullRequestMode) || done != string(p.BranchDone) || old.ArgusMerges != p.ArgusMerges {
			var open bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM work_item
				WHERE repository_id = $1 AND workspace_id = $2
					AND ((phase NOT IN ('done', 'cancelled') AND (branch <> '' OR pr_number > 0))
						OR cleanup_state IN ('pending', 'verify')))`,
				repositoryID, s.workspaceID).Scan(&open); err != nil {
				return err
			}
			if open {
				return ErrRepositoryBusy
			}
		}
		_, err := tx.Exec(ctx, `UPDATE repository SET write_agent_files = $3, write_skills = $4, write_decisions = $5,
				write_concept = $6, use_repository_knowledge = $7, argus_merges = $8, pull_request_mode = $9,
				branch_done = $10, fork = $11, change_instruction_files = $12
			WHERE id = $1 AND workspace_id = $2`,
			repositoryID, s.workspaceID, p.WriteAgentFiles, p.WriteSkills, p.WriteDecisions, p.WriteConcept,
			p.UseRepositoryKnowledge, p.ArgusMerges, string(p.PullRequestMode), string(p.BranchDone), p.Fork,
			p.ChangeInstructionFiles)
		return err
	})
	if err != nil {
		return fmt.Errorf("set policy of %s: %w", repositoryID, err)
	}
	return nil
}
