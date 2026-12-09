-- The configuration repository of a user and its versions. A state is one commit of that
-- repository, read through the GitHub API, checked and indexed here. A workspace has at most
-- one configuration repository, one active state and one previous state.
--
-- Nothing here changes how a session runs. A later change delivers the active state to the runners.

-- A state is identified by its commit. A tag that moves gives a new row, never a changed one.
CREATE TABLE config_state (
    id           text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id text NOT NULL REFERENCES workspace (id),
    commit_sha   text NOT NULL CHECK (commit_sha ~ '^[0-9a-f]{40}$'),
    -- The first ref that named the commit and its kind: tag or head.
    ref_name     text NOT NULL DEFAULT '',
    ref_kind     text NOT NULL DEFAULT 'tag' CHECK (ref_kind IN ('tag', 'head')),
    -- The refs that name the commit now, as [{"name": ..., "kind": ...}]. Empty when a tag
    -- moved away or the head moved on.
    refs         jsonb NOT NULL DEFAULT '[]',
    fetched_at   timestamptz NOT NULL DEFAULT now(),
    -- An invalid state is kept with its problems and can never be activated.
    valid        boolean NOT NULL,
    problems     jsonb NOT NULL DEFAULT '[]',
    manifest     jsonb NOT NULL DEFAULT '{}',
    instructions text NOT NULL DEFAULT '',
    settings     jsonb NOT NULL DEFAULT '{}',
    -- The exact bytes of the bundle and their SHA-256. Empty for an invalid state.
    bundle       bytea,
    bundle_hash  text NOT NULL DEFAULT '',
    bundle_size  integer NOT NULL DEFAULT 0,
    UNIQUE (workspace_id, commit_sha),
    UNIQUE (workspace_id, id),
    CHECK (NOT valid OR bundle IS NOT NULL)
);

-- The files of a state for the diff view. The content is kept for a text file up to the cap of
-- the diff only. For any other file the row holds the hash and the size.
CREATE TABLE config_file (
    workspace_id text NOT NULL,
    state_id     text NOT NULL,
    path         text NOT NULL,
    sha256       text NOT NULL,
    size         integer NOT NULL,
    is_binary    boolean NOT NULL DEFAULT false,
    content      bytea,
    PRIMARY KEY (state_id, path),
    FOREIGN KEY (workspace_id, state_id) REFERENCES config_state (workspace_id, id) ON DELETE CASCADE
);

-- The skills of a valid state, for the index and the search of a later change.
CREATE TABLE config_skill (
    workspace_id  text NOT NULL,
    state_id      text NOT NULL,
    name          text NOT NULL,
    description   text NOT NULL,
    license       text NOT NULL DEFAULT '',
    compatibility text NOT NULL DEFAULT '',
    metadata      jsonb NOT NULL DEFAULT '{}',
    tags          text[] NOT NULL DEFAULT '{}',
    -- The tags as one text, because the search column needs an immutable expression.
    tag_text      text NOT NULL DEFAULT '',
    paths         text[] NOT NULL DEFAULT '{}',
    ci_job        text NOT NULL DEFAULT '',
    body          text NOT NULL DEFAULT '',
    file_count    integer NOT NULL DEFAULT 0,
    bytes         integer NOT NULL DEFAULT 0,
    search        tsvector GENERATED ALWAYS AS (
        to_tsvector('simple', name || ' ' || description || ' ' || tag_text || ' ' || body)) STORED,
    PRIMARY KEY (state_id, name),
    FOREIGN KEY (workspace_id, state_id) REFERENCES config_state (workspace_id, id) ON DELETE CASCADE
);

CREATE INDEX config_skill_search_idx ON config_skill USING gin (search);

-- The configuration repository of the workspace and its pointers.
CREATE TABLE config_repo (
    workspace_id      text PRIMARY KEY REFERENCES workspace (id),
    repository        text NOT NULL,
    repository_id     text,
    FOREIGN KEY (workspace_id, repository_id) REFERENCES repository (workspace_id, id),
    -- The pointers cannot name a state of another workspace. A state that a pointer names is
    -- never deleted: the pruning skips it, and clearing the repository removes this row first.
    active_state_id   text,
    previous_state_id text,
    FOREIGN KEY (workspace_id, active_state_id) REFERENCES config_state (workspace_id, id),
    FOREIGN KEY (workspace_id, previous_state_id) REFERENCES config_state (workspace_id, id),
    -- The ETag GitHub gave for the list of tags. An unchanged list answers 304.
    tags_etag         text NOT NULL DEFAULT '',
    -- True when the repository has more tags than Argus reads. The first 100 are read.
    tags_truncated    boolean NOT NULL DEFAULT false,
    checked_at        timestamptz,
    -- The reason the last check failed, empty after a good check. The active state stays.
    check_error       text NOT NULL DEFAULT '',
    -- unreachable, token or failed. Empty after a good check.
    check_error_kind  text NOT NULL DEFAULT '',
    updated_at        timestamptz NOT NULL DEFAULT now()
);

-- Every activation and every rollback, with the user and the loosening list they confirmed.
-- The row names the commits and holds no key of a state, so the history outlives the pruning
-- of old states.
CREATE TABLE config_activation (
    id              text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    -- The order of the rows, also when two share a time.
    seq             bigserial NOT NULL,
    workspace_id    text NOT NULL REFERENCES workspace (id),
    -- The configuration repository at the time. The history shows the rows of the current one.
    repository      text NOT NULL,
    commit_sha      text NOT NULL,
    ref_name        text NOT NULL DEFAULT '',
    from_commit_sha text NOT NULL DEFAULT '',
    kind          text NOT NULL CHECK (kind IN ('activate', 'rollback')),
    loosening     jsonb NOT NULL DEFAULT '[]',
    user_id       text NOT NULL DEFAULT '',
    at            timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX config_activation_workspace_idx ON config_activation (workspace_id, seq DESC);

-- The commit of the active state when the run started, and the hash of its bundle. Empty when
-- no state was active.
ALTER TABLE run
    ADD COLUMN config_commit  text NOT NULL DEFAULT '',
    ADD COLUMN knowledge_hash text NOT NULL DEFAULT '';
