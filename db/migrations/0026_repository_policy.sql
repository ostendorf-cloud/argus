-- The advanced settings of a repository. Every default is what Argus did before the settings
-- existed, so no repository changes by this migration.
--
-- write_agent_files, write_skills, write_decisions and write_concept say what Argus may add to
-- the repository. use_repository_knowledge says whether briefs name what the repository carries.
-- argus_merges, pull_request_mode and branch_done say how the work ends at GitHub. fork names a
-- fork of the repository that receives the branches, "owner/name", or is empty.

-- A work item without a pull request ends with the card of a pushed branch. The check
-- constraints of the card reasons list the new reason. Each is dropped and added again, so this
-- file does not depend on any other migration that touches other columns.
ALTER TABLE work_item DROP CONSTRAINT work_item_card_reason_check;
ALTER TABLE work_item ADD CONSTRAINT work_item_card_reason_check CHECK (card_reason IN
    ('', 'question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature', 'commit_subject',
     'concept_stale', 'branch_ready'));

ALTER TABLE card DROP CONSTRAINT card_reason_check;
ALTER TABLE card ADD CONSTRAINT card_reason_check CHECK (reason IN
    ('question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature', 'commit_subject',
     'concept_stale', 'branch_ready'));

ALTER TABLE repository
    ADD COLUMN write_agent_files       boolean NOT NULL DEFAULT true,
    ADD COLUMN change_instruction_files boolean NOT NULL DEFAULT true,
    ADD COLUMN write_skills             boolean NOT NULL DEFAULT true,
    ADD COLUMN write_decisions          boolean NOT NULL DEFAULT true,
    ADD COLUMN write_concept            boolean NOT NULL DEFAULT true,
    ADD COLUMN use_repository_knowledge boolean NOT NULL DEFAULT true,
    ADD COLUMN argus_merges             boolean NOT NULL DEFAULT true,
    ADD COLUMN pull_request_mode        text    NOT NULL DEFAULT 'ready'
        CONSTRAINT repository_pull_request_mode_check CHECK (pull_request_mode IN ('ready', 'draft', 'none')),
    ADD COLUMN branch_done              text    NOT NULL DEFAULT 'owner'
        CONSTRAINT repository_branch_done_check CHECK (branch_done IN ('owner', 'upstream')),
    ADD COLUMN fork                     text    NOT NULL DEFAULT ''
        CONSTRAINT repository_fork_check CHECK (fork = '' OR fork ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,99}/[A-Za-z0-9._-]{1,100}$');
