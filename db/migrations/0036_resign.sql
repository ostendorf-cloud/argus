-- The re-sign job: a device signs the commits of a branch again, without a session. The owner
-- chooses it on the card of a commit signature. It is a step of a run and the next step of a
-- work item while it waits for a device.
ALTER TABLE work_item DROP CONSTRAINT work_item_next_step_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_next_step_check CHECK (next_step IN
    ('plan', 'implement', 'precheck', 'review', 'rework', 'merge', 'session_read', 'session_write', 'resign'));

ALTER TABLE run DROP CONSTRAINT run_step_type_check;
ALTER TABLE run ADD CONSTRAINT run_step_type_check CHECK (step_type IN
    ('plan', 'implement', 'precheck', 'review', 'rework', 'merge', 'learnings', 'session_read', 'session_write', 'resign'));
