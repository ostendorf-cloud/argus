-- Every decision has a kind.
--   routine:  a fixed option with no content of its own, such as "Continue" on a budget card,
--             a plan approved without edits or a concept change accepted without edits.
--   decision: the owner wrote or changed something: a free text answer, a chosen option of a
--             question of a session, a plan sent back with a comment, a plan approved with edits.
--   adr:      a decision that the owner promoted to an architecture decision record.
--
-- The server sets the kind when it writes the row. This backfill applies the same rules as far
-- as the stored data allows:
--   - A plan gate answered "Approved" is routine. The text "Approved with edits" and every
--     comment of a plan sent back are decisions.
--   - An answer that equals the label of a fixed option of the card (an option with a key) is
--     routine.
--   - Cards from before 0007 have no stored options. Their budget, attempts, unavailable and
--     rework cap answer "Continue" is routine.
-- What cannot be classified stays a decision: a plan approved without plan edits whose concept
-- change was accepted with edits looks like "Approved" and is backfilled as routine, because the
-- edit is not recorded on the decision row. Every other row defaults to decision.
ALTER TABLE decision
    ADD COLUMN kind text NOT NULL DEFAULT 'decision'
    CHECK (kind IN ('routine', 'decision', 'adr'));

UPDATE decision d SET kind = 'routine'
FROM card c
WHERE c.id = d.card_id
  AND (
        (c.reason = 'plan_gate' AND btrim(d.answer) = 'Approved')
     OR (c.reason <> 'plan_gate' AND (
            EXISTS (SELECT 1 FROM jsonb_array_elements(c.options) o
                    WHERE o ->> 'key' <> '' AND o ->> 'label' = btrim(d.answer))
         OR (c.reason IN ('budget', 'attempts', 'unavailable', 'rework_cap') AND btrim(d.answer) = 'Continue')))
      );

CREATE INDEX decision_kind_idx ON decision (workspace_id, kind, decided_at DESC);

-- A proposal of the plan step for an architecture decision record. adrs is a JSON array of
-- {"title", "context", "decision", "consequences", "state", "adr_id"} objects, where state is
-- proposed, accepted, rejected or discarded. The owner decides on each one at the gate, apart
-- from the slices. An accepted or rejected proposal became a record, named by adr_id. A plan
-- sent back discards the proposals of its round.
ALTER TABLE plan ADD COLUMN adrs jsonb NOT NULL DEFAULT '[]';

-- Architecture decision records. repository_id is NULL for a record that holds for the whole
-- workspace. The number counts per scope: one sequence per repository, one for the workspace.
-- context, decision and consequences are Markdown. They may be in the language of the owner
-- and never reach GitHub.
CREATE TABLE adr (
    id             text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id   text NOT NULL REFERENCES workspace (id),
    repository_id  text REFERENCES repository (id),
    number         integer NOT NULL CHECK (number > 0),
    title          text NOT NULL,
    status         text NOT NULL CHECK (status IN ('proposed', 'accepted', 'superseded', 'rejected')),
    context        text NOT NULL DEFAULT '',
    decision       text NOT NULL,
    consequences   text NOT NULL DEFAULT '',
    -- The record this one replaces. The replaced record has the status superseded.
    supersedes_id  text REFERENCES adr (id),
    -- Where the record came from, when it came from work: the work item and its decision.
    work_item_id   text REFERENCES work_item (id),
    decision_id    text REFERENCES decision (id),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    search         tsvector GENERATED ALWAYS AS
        (to_tsvector('simple', title || ' ' || context || ' ' || decision || ' ' || consequences)) STORED
);

CREATE UNIQUE INDEX adr_number_repository_idx ON adr (workspace_id, repository_id, number)
    WHERE repository_id IS NOT NULL;
CREATE UNIQUE INDEX adr_number_global_idx ON adr (workspace_id, number)
    WHERE repository_id IS NULL;
-- One record replaces at most one other record, and a record is replaced once.
CREATE UNIQUE INDEX adr_supersedes_idx ON adr (supersedes_id) WHERE supersedes_id IS NOT NULL;
CREATE INDEX adr_search_idx ON adr USING gin (search);
CREATE INDEX adr_status_idx ON adr (workspace_id, status, created_at DESC);

-- Every status of a record, in order. The first row is the creation.
CREATE TABLE adr_event (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    adr_id    text NOT NULL REFERENCES adr (id),
    at        timestamptz NOT NULL DEFAULT now(),
    status    text NOT NULL CHECK (status IN ('proposed', 'accepted', 'superseded', 'rejected')),
    -- The record that caused a superseded status, or the work item of a plan decision.
    note      text NOT NULL DEFAULT ''
);

CREATE INDEX adr_event_adr_idx ON adr_event (adr_id, id);
