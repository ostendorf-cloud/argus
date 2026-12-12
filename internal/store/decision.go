package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ostendorf-cloud/argus/internal/api"
	"github.com/ostendorf-cloud/argus/internal/core"
	"github.com/ostendorf-cloud/argus/internal/scheduler"
)

// decisionKind sorts the answer of the owner on a card. The store calls it when it writes
// the decision row.
//
//   - A plan sent back is a decision: the comment is the owner's own text.
//   - A plan approved is routine, unless the owner edited the plan, the concept change or an
//     record proposal.
//   - Any other answer is routine when it is the label of a fixed option of the server, such
//     as "Continue" on a budget card. A free text answer and a chosen option of a question of
//     a session are decisions.
func decisionKind(e scheduler.Event, options []CardOption) string {
	switch e.Kind {
	case scheduler.EventPlanRejected:
		return api.DecisionDecision
	case scheduler.EventPlanApproved:
		if e.Edited {
			return api.DecisionDecision
		}
		return api.DecisionRoutine
	}
	answer := strings.TrimSpace(e.Reason)
	for _, o := range options {
		if o.Key != "" && o.Label == answer {
			return api.DecisionRoutine
		}
	}
	return api.DecisionDecision
}

// DecisionInfo is a recorded answer of the owner.
type DecisionInfo struct {
	ID             string
	RepositoryID   string
	RepositoryName string
	WorkItemID     string
	// WorkItemDeleted is true when the work item of the decision was deleted. A single read
	// returns such a decision with this mark. The list leaves it out.
	WorkItemDeleted bool
	Kind            string
	Question        string
	// Msg is Question as a message for the web app, nil for a card without one.
	Msg        *core.Msg
	Answer     string
	CardReason string
	// RecordWorkItemID is the work item that adds the record the decision was promoted to,
	// empty when it was not promoted or that work item was cancelled or deleted.
	RecordWorkItemID string
	DecidedAt        time.Time
}

// DecisionFilter narrows ListDecisions.
type DecisionFilter struct {
	// Kinds lists the kinds to return. Empty means every kind.
	Kinds []string
	// Query narrows the list to the decisions whose question or answer contains every word.
	Query string
	// RepositoryID narrows the list to one repository.
	RepositoryID string
}

const decisionSelect = `SELECT d.id, d.repository_id, p.name, d.work_item_id, d.kind, d.question, c.msg, d.answer,
		CASE WHEN c.reason = 'concept_stale' AND EXISTS (SELECT 1 FROM work_item_file pf WHERE pf.work_item_id = d.work_item_id
			AND pf.workspace_id = d.workspace_id AND pf.kind = 'pipeline') THEN 'pipeline_stale' ELSE c.reason END,
		COALESCE(a.work_item_id, ''), d.decided_at, w.deleted_at IS NOT NULL
	FROM decision d JOIN repository p ON p.id = d.repository_id
	JOIN work_item w ON w.id = d.work_item_id
	JOIN card c ON c.id = d.card_id
	LEFT JOIN LATERAL (SELECT f.work_item_id FROM work_item_file f
		JOIN work_item i ON i.id = f.work_item_id AND i.workspace_id = f.workspace_id
		WHERE f.decision_id = d.id AND f.workspace_id = d.workspace_id AND f.state <> 'dropped' AND i.deleted_at IS NULL
		ORDER BY f.seq LIMIT 1) a ON true`

func scanDecision(row pgx.Row) (DecisionInfo, error) {
	var d DecisionInfo
	var raw []byte
	err := row.Scan(&d.ID, &d.RepositoryID, &d.RepositoryName, &d.WorkItemID, &d.Kind, &d.Question, &raw, &d.Answer,
		&d.CardReason, &d.RecordWorkItemID, &d.DecidedAt, &d.WorkItemDeleted)
	d.Msg = decodeMsg(raw)
	d.DecidedAt = d.DecidedAt.UTC()
	return d, err
}

// ListDecisions returns the newest 100 decisions that match the filter, newest first.
func (s *Store) ListDecisions(ctx context.Context, f DecisionFilter) ([]DecisionInfo, error) {
	kinds := f.Kinds
	if kinds == nil {
		kinds = []string{}
	}
	rows, err := s.pool.Query(ctx, decisionSelect+`
		WHERE d.workspace_id = $1 AND w.deleted_at IS NULL
			AND (cardinality($2::text[]) = 0 OR d.kind = ANY($2))
			AND ($3 = '' OR d.search @@ plainto_tsquery('simple', $3))
			AND ($4 = '' OR d.repository_id = $4)
		ORDER BY d.decided_at DESC, d.id LIMIT 100`, s.workspaceID, kinds, f.Query, f.RepositoryID)
	out, err := collect(rows, err, scanDecision)
	if err != nil {
		return nil, fmt.Errorf("list decisions: %w", err)
	}
	return out, nil
}

// GetDecision returns one decision, or ErrNotFound.
func (s *Store) GetDecision(ctx context.Context, id string) (DecisionInfo, error) {
	d, err := scanDecision(s.pool.QueryRow(ctx, decisionSelect+` WHERE d.id = $1 AND d.workspace_id = $2`, id, s.workspaceID))
	if err != nil {
		return DecisionInfo{}, fmt.Errorf("get decision %s: %w", id, notFound(err))
	}
	return d, nil
}
