-- The owner can remove a repository. The row stays, so work items, runs and decisions keep
-- their history. A removed repository is hidden and takes no new work.
ALTER TABLE repository
    ADD COLUMN removed_at timestamptz;
