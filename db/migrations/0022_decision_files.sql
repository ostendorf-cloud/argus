-- Decision records become files. A record lives in docs/decisions of its repository or in
-- decisions of the configuration repository. The database keeps a cache of those files and the
-- exact text that an accepted proposal must reach the repository with.
--
-- The tables adr and adr_event go without an export. Migration 0014 emptied them already.

DROP TABLE adr_event;
DROP TABLE adr;

-- A decision is routine or a decision. The kind adr belonged to the promoted decisions of the
-- dropped table.
UPDATE decision SET kind = 'decision' WHERE kind = 'adr';
ALTER TABLE decision DROP CONSTRAINT decision_kind_check;
ALTER TABLE decision ADD CONSTRAINT decision_kind_check CHECK (kind IN ('routine', 'decision'));

-- The record proposals of a plan, a JSON array of
-- {"title", "context", "decision", "consequences", "slice", "state", "work_item_file_id"}
-- objects. state is proposed, accepted, rejected or discarded.
ALTER TABLE plan DROP COLUMN adrs;
ALTER TABLE plan ADD COLUMN records jsonb NOT NULL DEFAULT '[]';

-- The decision records the plan named for a slice, as "ADR-0003" or "global ADR-0002". The
-- brief of a step names the files. The texts of the records are never stored here.
ALTER TABLE work_item ADD COLUMN knowledge_decisions text[] NOT NULL DEFAULT '{}';

-- The cache of the record files. repository_id is NULL for a record of the configuration
-- repository. The file always wins: a read replaces the rows of its scope. A file that does
-- not parse is kept with problem set. Two files with one number are both kept and flagged.
CREATE TABLE decision_record (
    id             text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id   text NOT NULL REFERENCES workspace (id),
    repository_id  text,
    -- The commit the file was read at.
    commit_sha     text NOT NULL DEFAULT '',
    path           text NOT NULL,
    blob_sha       text NOT NULL DEFAULT '',
    -- The SHA-256 of the file bytes, to tell a file Argus attached from another one.
    content_sha256 text NOT NULL DEFAULT '',
    number         integer NOT NULL DEFAULT 0,
    slug           text NOT NULL DEFAULT '',
    title          text NOT NULL DEFAULT '',
    status         text NOT NULL DEFAULT '',
    superseded_by  integer NOT NULL DEFAULT 0,
    date           text NOT NULL DEFAULT '',
    -- The first line of the decision.
    summary        text NOT NULL DEFAULT '',
    -- The text after the front matter, Markdown.
    body           text NOT NULL DEFAULT '',
    problem        text NOT NULL DEFAULT '',
    duplicate      boolean NOT NULL DEFAULT false,
    search         tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('simple', title), 'A') || setweight(to_tsvector('simple', body), 'C')) STORED,
    FOREIGN KEY (workspace_id, repository_id) REFERENCES repository (workspace_id, id)
);

CREATE UNIQUE INDEX decision_record_path_idx ON decision_record (workspace_id, COALESCE(repository_id, ''), path);
CREATE INDEX decision_record_search_idx ON decision_record USING gin (search);
CREATE INDEX decision_record_number_idx ON decision_record (workspace_id, repository_id, number);

-- The index of the repository files knew the paths of the records only. The next read must
-- not answer "not modified", so it reads the records.
UPDATE repo_knowledge SET tree_etag = '';

-- A file that the session of a work item must add to its branch unchanged. content is the
-- exact text. The pre-check compares the diff with it. state is pending, written or dropped.
-- target is the directory of a decision record or the path of the concept. supersedes is the
-- number of the record that a new record replaces, 0 for none. decision_id names the owner
-- decision that was promoted to the record, NULL for any other file.
CREATE TABLE work_item_file (
    id           text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    -- The order of the files of a work item. The brief adds them in this order.
    seq          bigint GENERATED ALWAYS AS IDENTITY,
    workspace_id text NOT NULL REFERENCES workspace (id),
    work_item_id text NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('decision', 'concept')),
    target       text NOT NULL,
    slug         text NOT NULL DEFAULT '',
    content      text NOT NULL,
    sha256       text NOT NULL,
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'written', 'dropped')),
    supersedes   integer NOT NULL DEFAULT 0,
    decision_id  text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id, work_item_id) REFERENCES work_item (workspace_id, id),
    FOREIGN KEY (workspace_id, decision_id) REFERENCES decision (workspace_id, id)
);

CREATE INDEX work_item_file_item_idx ON work_item_file (workspace_id, work_item_id);
-- A job names its files by slug, so a work item holds each slug once.
CREATE UNIQUE INDEX work_item_file_slug_idx ON work_item_file (work_item_id, kind, slug) WHERE state <> 'dropped';
CREATE INDEX work_item_file_sha_idx ON work_item_file (workspace_id, sha256) WHERE state = 'pending';

-- What the owner decided on a record proposal of a plan. It feeds the "do not propose again"
-- list of the plan brief.
CREATE TABLE decision_proposal (
    id                text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id      text NOT NULL REFERENCES workspace (id),
    repository_id     text NOT NULL,
    plan_work_item_id text NOT NULL,
    title             text NOT NULL,
    state             text NOT NULL CHECK (state IN ('accepted', 'rejected')),
    work_item_file_id text REFERENCES work_item_file (id),
    created_at        timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (workspace_id, repository_id) REFERENCES repository (workspace_id, id),
    FOREIGN KEY (workspace_id, plan_work_item_id) REFERENCES work_item (workspace_id, id)
);

CREATE INDEX decision_proposal_repository_idx ON decision_proposal (workspace_id, repository_id, created_at DESC);
