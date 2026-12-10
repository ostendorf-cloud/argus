-- A plan may propose global skills for skills/ of the configuration repository. The proposals
-- live beside the record proposals of the plan, a JSON array of
-- {"name", "description", "text", "state", "file_id"} objects. state is proposed, accepted,
-- rejected or discarded.
ALTER TABLE plan ADD COLUMN skills jsonb NOT NULL DEFAULT '[]';

-- An accepted skill is a file that its work item must add unchanged. target is the path
-- skills/<name>/SKILL.md and slug is the name of the skill.
ALTER TABLE work_item_file DROP CONSTRAINT work_item_file_kind_check;
ALTER TABLE work_item_file ADD CONSTRAINT work_item_file_kind_check CHECK (kind IN ('decision', 'concept', 'skill'));
