-- The engine runs the pipeline definitions of the configuration repository.
--
-- A work item keeps the pipeline it runs by: its name and the resolved definition, stored when
-- the plan was approved. The engine checks the definition again every time it reads it and
-- derives the own steps from it. stage_id names the own step that is in progress or next.
ALTER TABLE work_item
    ADD COLUMN pipeline_name text NOT NULL DEFAULT '',
    ADD COLUMN pipeline      jsonb,
    ADD COLUMN stage_id      text NOT NULL DEFAULT '';

-- The two steps of an own session step: one that only reads and one that may push.
ALTER TABLE work_item DROP CONSTRAINT work_item_next_step_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_next_step_check CHECK (next_step IN
    ('plan', 'implement', 'precheck', 'review', 'rework', 'merge', 'session_read', 'session_write'));

ALTER TABLE run DROP CONSTRAINT run_step_type_check;
-- The step learnings of migration 0032 stays a valid step of a run.
ALTER TABLE run ADD CONSTRAINT run_step_type_check CHECK (step_type IN
    ('plan', 'implement', 'precheck', 'review', 'rework', 'merge', 'learnings', 'session_read', 'session_write'));

-- The id of the pipeline step a run belongs to, so the usage can be told per step.
ALTER TABLE run ADD COLUMN step_id text NOT NULL DEFAULT '';
