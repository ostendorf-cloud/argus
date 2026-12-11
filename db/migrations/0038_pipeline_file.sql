-- The pipeline editor saves a pipeline as a file that its work item must add or change
-- unchanged. target is the path pipeline/<name>.yaml and slug is the name of the pipeline.
ALTER TABLE work_item_file DROP CONSTRAINT work_item_file_kind_check;
ALTER TABLE work_item_file ADD CONSTRAINT work_item_file_kind_check CHECK (kind IN ('decision', 'concept', 'skill', 'pipeline'));
