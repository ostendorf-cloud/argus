-- Branches and commits follow the Conventional Commits naming. The plan names the type and the
-- branch slug of each slice, and the server derives the branch from them.
ALTER TABLE work_item
    -- The Conventional Commits type of the change. Empty for an item made before this rule and
    -- for an idea that still waits for its plan.
    ADD COLUMN commit_type    text NOT NULL DEFAULT ''
        CHECK (commit_type IN ('', 'feat', 'fix', 'docs', 'refactor', 'test', 'chore', 'ci', 'build', 'perf', 'style')),
    -- The slug the owner or the plan chose for the branch name. The branch itself is stored in
    -- branch, with a number appended when the plain name was taken.
    ADD COLUMN branch_slug    text NOT NULL DEFAULT '',
    -- True when the push of a run created the branch at GitHub. Only such a branch is ever
    -- deleted by the cleanup of a cancel. A branch that existed before is never touched.
    ADD COLUMN branch_created boolean NOT NULL DEFAULT false;

-- A pushed commit with a subject that is no Conventional Commit calls the owner. The check
-- constraints of the card reasons list the new reason. Each is dropped and added again, so this
-- file does not depend on any other migration that touches other columns.
ALTER TABLE work_item DROP CONSTRAINT work_item_card_reason_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_card_reason_check CHECK (card_reason IN
    ('', 'question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature', 'commit_subject'));

ALTER TABLE card DROP CONSTRAINT card_reason_check;
ALTER TABLE card ADD CONSTRAINT card_reason_check CHECK (reason IN
    ('question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature', 'commit_subject'));

-- Items that pushed before this rule created their own branch. The cleanup still has to
-- delete it when the owner cancels such an item.
UPDATE work_item SET branch_created = true WHERE branch = 'argus/' || id AND head_sha <> '';

-- Two open work items of one repository never share a branch.
CREATE UNIQUE INDEX work_item_open_branch_idx ON work_item (repository_id, branch)
    WHERE branch <> '' AND deleted_at IS NULL AND phase NOT IN ('done', 'cancelled');
