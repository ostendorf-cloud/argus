-- The owner can remove a revoked device from the list. The row stays, because runs reference
-- it, so the run history keeps the device name. A removed device is hidden everywhere else.
-- revoked_at is when the owner revoked the device. A device revoked before this migration has none.
ALTER TABLE device
    ADD COLUMN removed_at timestamptz,
    ADD COLUMN revoked_at timestamptz;

-- A revoked device never signs in again, so its name is free for the next enrolment. Without
-- this, enrolling a machine again under its old name fails with a conflict.
ALTER TABLE device DROP CONSTRAINT device_workspace_id_name_key;
CREATE UNIQUE INDEX device_active_name_key ON device (workspace_id, name) WHERE NOT revoked;
