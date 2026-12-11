-- Indexes for the listings the web app polls and the sweeps of the tick. Nothing else changes.

-- The list of all work items takes the newest 200 of a workspace.
CREATE INDEX IF NOT EXISTS work_item_newest_idx ON work_item (workspace_id, created_at DESC, id)
    WHERE deleted_at IS NULL;

-- The learnings sweep of every tick looks for finished work items without a parent.
CREATE INDEX IF NOT EXISTS work_item_done_root_idx ON work_item (workspace_id, created_at)
    WHERE phase = 'done' AND parent_id IS NULL AND deleted_at IS NULL;

-- The usage page shows the last finished runs.
CREATE INDEX IF NOT EXISTS run_finished_idx ON run (workspace_id, finished_at DESC, id)
    WHERE finished_at IS NOT NULL;

-- The inbox with all cards takes the newest 500.
CREATE INDEX IF NOT EXISTS card_newest_idx ON card (workspace_id, opened_at DESC, id);

-- The list of decisions takes the newest 100.
CREATE INDEX IF NOT EXISTS decision_newest_idx ON decision (workspace_id, decided_at DESC, id);

-- The list of all intake items takes the newest 200.
CREATE INDEX IF NOT EXISTS intake_item_newest_idx ON intake_item (workspace_id, received_at DESC, id);

-- Every webhook delivery trims the ids of the workspace past the cap, newest first.
CREATE INDEX IF NOT EXISTS webhook_delivery_newest_idx ON webhook_delivery (workspace_id, received_at DESC, delivery_id DESC);
