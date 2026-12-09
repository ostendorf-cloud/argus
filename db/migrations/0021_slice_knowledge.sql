-- The skills a plan chose for a slice, as names: "global:<name>" or "repo:<name>". The brief of
-- a step names them. The texts of the skills are never stored here.
ALTER TABLE work_item ADD COLUMN knowledge_skills text[] NOT NULL DEFAULT '{}';
