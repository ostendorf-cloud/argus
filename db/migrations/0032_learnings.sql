-- The learnings step: after a work item is merged, one short read only session checks whether
-- something reusable came out of it and proposes it as a global skill or a global decision
-- record. The owner decides on each proposal at the finished work item.

-- The step has runs and its own model and effort.
ALTER TABLE run DROP CONSTRAINT run_step_type_check;
ALTER TABLE run ADD CONSTRAINT run_step_type_check CHECK (step_type IN
    ('plan', 'implement', 'precheck', 'review', 'rework', 'merge', 'learnings'));

ALTER TABLE step_setting DROP CONSTRAINT step_setting_step_type_check;
ALTER TABLE step_setting ADD CONSTRAINT step_setting_step_type_check CHECK (step_type IN
    ('plan', 'implement', 'rework', 'review', 'learnings'));

-- The switch "Propose learnings after a merge" of the workspace. On by default.
ALTER TABLE settings ADD COLUMN propose_learnings boolean NOT NULL DEFAULT true;

-- One row per work item that reached done. The row is the only state of the step: a work item
-- is done when its slices are merged, whatever becomes of the learnings.
--
-- state is one of
--   skipped   the step does not run, reason says why
--   pending   waits for a runner
--   running   a session works on it
--   nothing   the session found nothing reusable, the normal case
--   proposed  proposals wait for the owner
--   done      the owner decided on every proposal
--   failed    the session failed or timed out, there is no second attempt
--
-- records and skills hold the proposals as JSON arrays like plan.records and plan.skills, each
-- with its own state: proposed, accepted or rejected.
CREATE TABLE learning (
    work_item_id text PRIMARY KEY REFERENCES work_item (id),
    workspace_id text NOT NULL REFERENCES workspace (id),
    state        text NOT NULL CHECK (state IN ('skipped', 'pending', 'running', 'nothing', 'proposed', 'done', 'failed')),
    reason       text NOT NULL DEFAULT '',
    run_id       text REFERENCES run (id),
    summary      text NOT NULL DEFAULT '',
    records      jsonb NOT NULL DEFAULT '[]',
    skills       jsonb NOT NULL DEFAULT '[]',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    decided_at   timestamptz
);

CREATE INDEX learning_state_idx ON learning (workspace_id, state, created_at);
