-- The reference repositories a plan named for a slice: a JSON array of {"repository", "why"}
-- objects. The implement job reads them as checkouts of the default branch.
ALTER TABLE work_item ADD COLUMN knowledge_references jsonb NOT NULL DEFAULT '[]';
