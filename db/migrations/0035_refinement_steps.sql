-- The own steps of a refinement pipeline check the plan before the plan gate opens.
--
-- A work item keeps the refinement pipeline it plans by, like it keeps the development pipeline
-- of its slice: its name and the resolved definition, stored when its plan step starts. The
-- definition is separate from the development pipeline, because a work item with one slice
-- plans by the one and implements by the other.
ALTER TABLE work_item
    ADD COLUMN refinement_name text NOT NULL DEFAULT '',
    ADD COLUMN refinement      jsonb,
    -- True while own steps of the refinement pipeline check a proposed plan. The ids of two
    -- pipelines may be the same, so this flag and no id says which pipeline stage_id names.
    ADD COLUMN refining        boolean NOT NULL DEFAULT false;

-- The own step whose findings sent a round of the plan back. Empty when the owner sent it back.
ALTER TABLE plan ADD COLUMN sent_back_by text NOT NULL DEFAULT '';
