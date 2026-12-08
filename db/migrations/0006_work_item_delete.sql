-- The owner can cancel a work item and delete it. A delete only hides the row: runs carry
-- the usage of the work item, and the audit log is append only and points at it.
ALTER TABLE work_item
    -- Set when the owner deletes the item. A deleted item is hidden everywhere. Its runs stay
    -- in the usage statistics.
    ADD COLUMN deleted_at       timestamptz,
    -- The owner asked to delete the item as soon as the cleanup after its cancel is finished.
    ADD COLUMN delete_requested boolean NOT NULL DEFAULT false,
    -- What is left to do at GitHub after a cancel: pending, then verify (one more look at the
    -- branch on the next pass), then done. failed after too many tries.
    -- Empty for an item cancelled before this column existed.
    ADD COLUMN cleanup_state    text NOT NULL DEFAULT '' CHECK (cleanup_state IN ('', 'pending', 'verify', 'done', 'failed')),
    ADD COLUMN cleanup_attempts integer NOT NULL DEFAULT 0,
    -- The earliest time of the next try after a failed one. NULL means at once.
    ADD COLUMN cleanup_next_at  timestamptz;

-- The loop reads every item with a cleanup or a delete to finish.
CREATE INDEX work_item_cleanup_idx ON work_item (workspace_id, created_at)
    WHERE cleanup_state IN ('pending', 'verify') OR (delete_requested AND deleted_at IS NULL);
