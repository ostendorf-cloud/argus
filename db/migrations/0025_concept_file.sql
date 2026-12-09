-- The concept of a repository is the file docs/concept.md. The database keeps no concept text
-- and no editor. The index of the repository (repo_knowledge) holds the blob and the text of
-- the file as a cache. The owner's data is wiped before this change, so nothing is exported.

ALTER TABLE repository DROP COLUMN concept;
ALTER TABLE repository DROP COLUMN concept_updated_at;
ALTER TABLE run DROP COLUMN concept_base;

-- The blob of docs/concept.md that the plan session read, as the index of the repository
-- showed it when the plan was stored. A concept change is only applied while the file still
-- has this blob. An empty value means the file did not exist.
ALTER TABLE plan DROP COLUMN concept_base;
ALTER TABLE plan ADD COLUMN concept_base_blob text NOT NULL DEFAULT '';

-- An attached concept file records the blob it was written against and its own git blob sha.
-- base_blob is the blob of docs/concept.md that the owner decided on. The server compares it
-- with the repository before a job is built. blob_sha is the git blob sha of content, so a
-- read of the repository can tell that the file arrived.
ALTER TABLE work_item_file ADD COLUMN base_blob text NOT NULL DEFAULT '';
ALTER TABLE work_item_file ADD COLUMN blob_sha text NOT NULL DEFAULT '';
-- True when attaching the file added its target to the planned paths of the work item. A drop
-- removes the path only then, so a path the plan named itself stays.
ALTER TABLE work_item_file ADD COLUMN path_added boolean NOT NULL DEFAULT false;

-- The concept file changed in the repository after the owner accepted a concept change. The
-- owner drops the change or cancels the work item.
ALTER TABLE work_item DROP CONSTRAINT work_item_card_reason_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_card_reason_check CHECK (card_reason IN
    ('', 'question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature', 'commit_subject',
     'concept_stale'));

ALTER TABLE card DROP CONSTRAINT card_reason_check;
ALTER TABLE card ADD CONSTRAINT card_reason_check CHECK (reason IN
    ('question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature', 'commit_subject',
     'concept_stale'));
