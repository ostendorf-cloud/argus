-- Initial schema of Argus. Ids are text so callers may use any stable identifier.
-- Every table carries workspace_id, stage 1 runs with exactly one workspace.

CREATE TABLE workspace (
    id         text PRIMARY KEY,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO workspace (id, name) VALUES ('default', 'default');

-- One settings row per workspace. The default row exists for the default workspace.
CREATE TABLE settings (
    workspace_id text PRIMARY KEY REFERENCES workspace (id),
    global_pause boolean NOT NULL DEFAULT false,
    updated_at   timestamptz NOT NULL DEFAULT now()
);

INSERT INTO settings (workspace_id) VALUES ('default');

CREATE TABLE repository (
    id           text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id text NOT NULL REFERENCES workspace (id),
    name         text NOT NULL,
    -- The concept document of the repository, Markdown.
    concept      text NOT NULL DEFAULT '',
    concept_updated_at timestamptz,
    paused       boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, name)
);

CREATE TABLE work_item (
    id            text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id  text NOT NULL REFERENCES workspace (id),
    repository_id text NOT NULL REFERENCES repository (id),
    title         text NOT NULL,
    -- 0 low, 1 normal, 2 high, same values as core.Priority.
    priority      integer NOT NULL DEFAULT 1 CHECK (priority BETWEEN 0 AND 2),
    phase         text NOT NULL CHECK (phase IN
        ('triage', 'ready', 'running', 'waiting_ci', 'waiting_owner', 'done', 'cancelled')),
    next_step     text NOT NULL CHECK (next_step IN
        ('implement', 'precheck', 'review', 'rework', 'merge')),
    planned_paths text[] NOT NULL DEFAULT '{}',
    rework_rounds integer NOT NULL DEFAULT 0,
    attempts      integer NOT NULL DEFAULT 0,
    ci_reruns     integer NOT NULL DEFAULT 0,
    ci_unavailable integer NOT NULL DEFAULT 0,
    ready         boolean NOT NULL DEFAULT false,
    head_sha      text NOT NULL DEFAULT '',
    approved_sha  text NOT NULL DEFAULT '',
    -- Empty when no card is open, otherwise a core.CardReason.
    card_reason   text NOT NULL DEFAULT '' CHECK (card_reason IN
        ('', 'question', 'budget', 'attempts', 'rework_cap', 'unavailable')),
    paused        boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    started_at    timestamptz,
    -- Limits are columns so a single item can override them and queries can read them.
    max_changed_lines  integer NOT NULL,
    max_context_tokens integer NOT NULL,
    max_rework_rounds  integer NOT NULL,
    max_attempts       integer NOT NULL,
    max_ci_reruns      integer NOT NULL
);

-- The scheduler loop reads all open items every pass.
CREATE INDEX work_item_open_idx ON work_item (workspace_id, created_at, id)
    WHERE phase NOT IN ('done', 'cancelled');
CREATE INDEX work_item_repository_idx ON work_item (repository_id);

CREATE TABLE step_definition (
    id             text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id   text NOT NULL REFERENCES workspace (id),
    step_type      text NOT NULL CHECK (step_type IN
        ('implement', 'precheck', 'review', 'rework', 'merge')),
    version        integer NOT NULL CHECK (version > 0),
    brief_template text NOT NULL,
    model          text NOT NULL,
    allowed_tools  text[] NOT NULL DEFAULT '{}',
    token_budget   integer NOT NULL CHECK (token_budget > 0),
    created_at     timestamptz NOT NULL DEFAULT now(),
    -- A published version is never edited, a change adds a new version.
    UNIQUE (workspace_id, step_type, version)
);

CREATE TABLE device (
    id           text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id text NOT NULL REFERENCES workspace (id),
    name         text NOT NULL,
    public_key   bytea NOT NULL,
    slots        integer NOT NULL DEFAULT 1 CHECK (slots > 0),
    revoked      boolean NOT NULL DEFAULT false,
    last_seen_at timestamptz,
    inventory    jsonb NOT NULL DEFAULT '{}',
    -- Ids of the repositories the device can work on.
    repositories text[] NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, name),
    UNIQUE (public_key)
);

CREATE TABLE enrolment_token (
    id           text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id text NOT NULL REFERENCES workspace (id),
    -- Only the hash is stored. The token itself is shown once.
    token_hash   bytea NOT NULL UNIQUE,
    expires_at   timestamptz NOT NULL,
    used_at      timestamptz,
    device_id    text REFERENCES device (id),
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE run (
    id               text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id     text NOT NULL REFERENCES workspace (id),
    work_item_id     text NOT NULL REFERENCES work_item (id),
    step_type        text NOT NULL CHECK (step_type IN
        ('implement', 'precheck', 'review', 'rework', 'merge')),
    device_id        text NOT NULL REFERENCES device (id),
    session_id       text NOT NULL DEFAULT '',
    status           text NOT NULL DEFAULT 'running' CHECK (status IN
        ('running', 'succeeded', 'failed', 'lost', 'over_budget', 'cancelled')),
    lease_expires_at timestamptz NOT NULL,
    heartbeat_at     timestamptz NOT NULL,
    started_at       timestamptz NOT NULL,
    finished_at      timestamptz,
    input_tokens          bigint NOT NULL DEFAULT 0,
    output_tokens         bigint NOT NULL DEFAULT 0,
    cache_read_tokens     bigint NOT NULL DEFAULT 0,
    cache_creation_tokens bigint NOT NULL DEFAULT 0,
    -- An estimate. A subscription has no invoice.
    estimated_cost_usd    numeric(12, 6) NOT NULL DEFAULT 0,
    wall_seconds          double precision NOT NULL DEFAULT 0
);

-- Expired leases and busy slots both read running runs only.
CREATE INDEX run_running_lease_idx ON run (lease_expires_at) WHERE status = 'running';
CREATE INDEX run_running_device_idx ON run (device_id) WHERE status = 'running';
CREATE INDEX run_work_item_idx ON run (work_item_id, started_at);
-- One running run per work item, enforced for every server.
CREATE UNIQUE INDEX run_one_running_per_work_item ON run (work_item_id) WHERE status = 'running';

CREATE TABLE card (
    id            text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id  text NOT NULL REFERENCES workspace (id),
    work_item_id  text NOT NULL REFERENCES work_item (id),
    -- A core.CardReason.
    reason        text NOT NULL CHECK (reason IN
        ('question', 'budget', 'attempts', 'rework_cap', 'unavailable')),
    question      text NOT NULL,
    answer        text,
    opened_at     timestamptz NOT NULL DEFAULT now(),
    answered_at   timestamptz,
    -- Set when the work item left waiting_owner without an answer, for example on cancel.
    withdrawn_at  timestamptz,
    CHECK ((answer IS NULL) = (answered_at IS NULL)),
    CHECK (answered_at IS NULL OR withdrawn_at IS NULL)
);

-- The inbox lists open cards. Answered cards live on as decisions.
CREATE INDEX card_open_idx ON card (workspace_id, opened_at)
    WHERE answered_at IS NULL AND withdrawn_at IS NULL;
CREATE INDEX card_work_item_idx ON card (work_item_id);
-- One open card per work item.
CREATE UNIQUE INDEX card_one_open_per_work_item ON card (work_item_id)
    WHERE answered_at IS NULL AND withdrawn_at IS NULL;

CREATE TABLE decision (
    id            text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id  text NOT NULL REFERENCES workspace (id),
    repository_id text NOT NULL REFERENCES repository (id),
    work_item_id  text NOT NULL REFERENCES work_item (id),
    -- Exactly one decision per answered card.
    card_id       text NOT NULL UNIQUE REFERENCES card (id),
    question      text NOT NULL,
    answer        text NOT NULL,
    decided_at    timestamptz NOT NULL DEFAULT now(),
    search        tsvector GENERATED ALWAYS AS
        (to_tsvector('simple', question || ' ' || answer)) STORED
);

CREATE INDEX decision_repository_idx ON decision (repository_id, decided_at);
CREATE INDEX decision_search_idx ON decision USING gin (search);

CREATE TABLE audit_log (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id text NOT NULL REFERENCES workspace (id),
    at           timestamptz NOT NULL DEFAULT now(),
    work_item_id text REFERENCES work_item (id),
    -- An EventKind, or "action:" plus an ActionKind. Free text, so new kinds need no migration.
    event        text NOT NULL,
    -- The commit the event or action is about. Empty when it has none.
    sha          text NOT NULL DEFAULT '',
    reason       text NOT NULL DEFAULT ''
);

CREATE INDEX audit_log_work_item_idx ON audit_log (work_item_id, at);

-- Append only: no update, no delete.
CREATE FUNCTION audit_log_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append only';
END;
$$;

CREATE TRIGGER audit_log_no_change
    BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION audit_log_append_only();

CREATE TRIGGER audit_log_no_truncate
    BEFORE TRUNCATE ON audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION audit_log_append_only();
