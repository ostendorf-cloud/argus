-- Stage 2: the plan step, slicing and the plan gate.

-- New values for the phase, the steps and the card reasons. A CHECK constraint cannot grow,
-- so each one is dropped and added again.
ALTER TABLE work_item DROP CONSTRAINT work_item_phase_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_phase_check CHECK (phase IN
    ('triage', 'ready', 'running', 'waiting_ci', 'waiting_owner', 'waiting_children', 'done', 'cancelled'));

ALTER TABLE work_item DROP CONSTRAINT work_item_next_step_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_next_step_check CHECK (next_step IN
    ('plan', 'implement', 'precheck', 'review', 'rework', 'merge'));

ALTER TABLE run DROP CONSTRAINT run_step_type_check;
ALTER TABLE run ADD CONSTRAINT run_step_type_check CHECK (step_type IN
    ('plan', 'implement', 'precheck', 'review', 'rework', 'merge'));

ALTER TABLE step_definition DROP CONSTRAINT step_definition_step_type_check;
ALTER TABLE step_definition ADD CONSTRAINT step_definition_step_type_check CHECK (step_type IN
    ('plan', 'implement', 'precheck', 'review', 'rework', 'merge'));

ALTER TABLE work_item DROP CONSTRAINT work_item_card_reason_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_card_reason_check CHECK (card_reason IN
    ('', 'question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate'));

ALTER TABLE card DROP CONSTRAINT card_reason_check;
ALTER TABLE card ADD CONSTRAINT card_reason_check CHECK (reason IN
    ('question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate'));

ALTER TABLE work_item
    -- The work item this one is a slice of. NULL for a top level item. Nesting has one level.
    ADD COLUMN parent_id       text REFERENCES work_item (id),
    -- The key of the slice the child came from.
    ADD COLUMN slice_key       text NOT NULL DEFAULT '',
    -- True when pausing the parent paused this child. Resuming the parent resumes only such
    -- children, so a child the owner paused on its own stays paused.
    ADD COLUMN paused_by_parent boolean NOT NULL DEFAULT false,
    -- The plans the planning session has proposed, and how often the owner may send one back.
    ADD COLUMN plan_rounds     integer NOT NULL DEFAULT 0,
    ADD COLUMN max_plan_rounds integer NOT NULL DEFAULT 3;

CREATE INDEX work_item_parent_idx ON work_item (parent_id) WHERE parent_id IS NOT NULL;

-- A slice starts only when the slices it depends on are merged.
CREATE TABLE work_item_dependency (
    work_item_id  text NOT NULL REFERENCES work_item (id),
    depends_on_id text NOT NULL REFERENCES work_item (id),
    PRIMARY KEY (work_item_id, depends_on_id),
    CHECK (work_item_id <> depends_on_id)
);

CREATE INDEX work_item_dependency_on_idx ON work_item_dependency (depends_on_id);

-- The hash of the concept document the session of a plan run was given. A concept change of
-- the plan is only applied while the concept still has this hash.
ALTER TABLE run
    ADD COLUMN concept_base text NOT NULL DEFAULT '';

-- One row per plan round. text and slices hold the current version, after an owner edit. The
-- untouched report stays in run.result.
CREATE TABLE plan (
    id           text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id text NOT NULL REFERENCES workspace (id),
    work_item_id text NOT NULL REFERENCES work_item (id),
    round        integer NOT NULL CHECK (round > 0),
    run_id       text NOT NULL REFERENCES run (id),
    base_sha     text NOT NULL DEFAULT '',
    summary      text NOT NULL DEFAULT '',
    text         text NOT NULL,
    slices       jsonb NOT NULL,
    state        text NOT NULL DEFAULT 'proposed' CHECK (state IN ('proposed', 'approved', 'rejected')),
    edited       boolean NOT NULL DEFAULT false,
    comment      text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    decided_at   timestamptz,
    -- A proposal for a new concept document of the repository. The owner decides on it at the
    -- gate, independently of the slices. concept_base is the hash of the concept the session saw.
    concept_reason text NOT NULL DEFAULT '',
    concept_text   text NOT NULL DEFAULT '',
    concept_base   text NOT NULL DEFAULT '',
    concept_state  text NOT NULL DEFAULT 'none' CHECK (concept_state IN ('none', 'proposed', 'accepted', 'rejected')),
    UNIQUE (work_item_id, round)
);
