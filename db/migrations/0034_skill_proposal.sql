-- The global skills the owner rejected at the plan gate, by name. A later plan of the same work
-- item and the learnings step of that work item do not propose them again. Records have the
-- same list in decision_proposal.
CREATE TABLE skill_proposal (
    id            text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id  text NOT NULL REFERENCES workspace (id),
    repository_id text NOT NULL,
    work_item_id  text NOT NULL,
    name          text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id, repository_id) REFERENCES repository (workspace_id, id),
    FOREIGN KEY (workspace_id, work_item_id) REFERENCES work_item (workspace_id, id)
);

CREATE INDEX skill_proposal_item_idx ON skill_proposal (workspace_id, repository_id, work_item_id);
