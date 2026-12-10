-- Search over the title and the description of finished work, for the list of earlier work in
-- a plan brief. The column is generated, so no writer has to keep it.
ALTER TABLE work_item ADD COLUMN search tsvector GENERATED ALWAYS AS (
    setweight(to_tsvector('simple', title), 'A') || setweight(to_tsvector('simple', body), 'C')) STORED;

-- Only a work item that ended as done with a pull request is searched.
CREATE INDEX work_item_search_idx ON work_item USING gin (search)
    WHERE phase = 'done' AND pr_number > 0 AND deleted_at IS NULL;
