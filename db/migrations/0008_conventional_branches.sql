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

-- Items that pushed before this rule created their own branch. The cleanup still has to
-- delete it when the owner cancels such an item.
UPDATE work_item SET branch_created = true WHERE branch = 'argus/' || id AND head_sha <> '';

-- Two open work items of one repository never share a branch.
CREATE UNIQUE INDEX work_item_open_branch_idx ON work_item (repository_id, branch)
    WHERE branch <> '' AND deleted_at IS NULL AND phase NOT IN ('done', 'cancelled');
