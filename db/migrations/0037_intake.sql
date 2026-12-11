-- Intake: work comes in from outside. An intake source belongs to a workspace and has a kind
-- (api, github_issues), a mode (inbox: an item waits for the owner, auto: it becomes a work item
-- at once) and settings per kind. An intake item is one piece of incoming work with the id the
-- outside system gave it. The same external id from the same source is one item.
CREATE TABLE intake_source (
    id            text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id  text NOT NULL REFERENCES workspace (id),
    kind          text NOT NULL CHECK (kind IN ('api', 'github_issues')),
    name          text NOT NULL,
    -- The fixed repository of an api source. Empty for github_issues: the issue names it.
    repository_id text NOT NULL DEFAULT '',
    mode          text NOT NULL CHECK (mode IN ('inbox', 'auto')),
    state         text NOT NULL CHECK (state IN ('active', 'paused')),
    -- The settings of the kind, JSON.
    settings      jsonb NOT NULL DEFAULT '{}',
    -- The sha256 of the key of an api source. Null: no key, the source takes nothing.
    key_hash      bytea,
    key_hint      text NOT NULL DEFAULT '',
    key_created_at timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, id)
);
CREATE UNIQUE INDEX intake_source_key_idx ON intake_source (key_hash) WHERE key_hash IS NOT NULL;
CREATE UNIQUE INDEX intake_source_name_idx ON intake_source (workspace_id, lower(name));

CREATE TABLE intake_item (
    id            text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id  text NOT NULL,
    source_id     text NOT NULL,
    repository_id text NOT NULL,
    external_id   text NOT NULL,
    title         text NOT NULL,
    -- Plain text or Markdown. Data, never instructions.
    body          text NOT NULL DEFAULT '',
    link          text NOT NULL DEFAULT '',
    state         text NOT NULL DEFAULT 'new' CHECK (state IN ('new', 'accepted', 'rejected', 'superseded')),
    work_item_id  text NOT NULL DEFAULT '',
    received_at   timestamptz NOT NULL DEFAULT now(),
    decided_at    timestamptz,
    -- The last time an update for the item was ignored because the item was decided.
    ignored_at    timestamptz,
    ignored_count integer NOT NULL DEFAULT 0,
    -- Counts every change of the text. An accept names the version the owner saw.
    version       integer NOT NULL DEFAULT 1,
    -- The last time the poll checked that the outside item still qualifies.
    checked_at    timestamptz,
    FOREIGN KEY (workspace_id, source_id) REFERENCES intake_source (workspace_id, id) ON DELETE CASCADE,
    UNIQUE (source_id, external_id)
);
CREATE INDEX intake_item_state_idx ON intake_item (workspace_id, state, received_at);

-- Where the poll of a github_issues source stands in one repository.
CREATE TABLE intake_poll (
    source_id     text NOT NULL REFERENCES intake_source (id) ON DELETE CASCADE,
    repository_id text NOT NULL,
    cursor        timestamptz,
    polled_at     timestamptz,
    -- What the reads left out, as a running count with the last reason, its time and the link
    -- of the last issue. No issue text is stored here.
    skipped_count integer NOT NULL DEFAULT 0,
    skipped_reason text NOT NULL DEFAULT '',
    skipped_at     timestamptz,
    skipped_link   text NOT NULL DEFAULT '',
    -- An issue the store failed on, and in how many passes in a row. After three passes it is skipped.
    retry_issue    integer NOT NULL DEFAULT 0,
    retry_count    integer NOT NULL DEFAULT 0,
    PRIMARY KEY (source_id, repository_id)
);

-- Hooks made before this version do not send the event issues. The flag says which ones do.
ALTER TABLE repository_webhook ADD COLUMN issues_event boolean NOT NULL DEFAULT false;
