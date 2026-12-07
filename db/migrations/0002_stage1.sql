-- Stage 1 vertical slice: what the server, the runner and the web app need beyond 0001.

-- repository.name is the GitHub name "owner/repo".
ALTER TABLE repository
    ADD COLUMN default_branch text NOT NULL DEFAULT 'main';

ALTER TABLE work_item
    -- The plan the owner wrote, Markdown. It is the core of every brief.
    ADD COLUMN body            text NOT NULL DEFAULT '',
    -- Path prefixes of generated output the plan declares.
    ADD COLUMN generated_paths text[] NOT NULL DEFAULT '{}',
    -- The branch of the pull request. Empty until the first job is handed out.
    ADD COLUMN branch          text NOT NULL DEFAULT '',
    -- The pull request number. Zero until the pull request exists.
    ADD COLUMN pr_number       integer NOT NULL DEFAULT 0,
    -- Why the last gate sent the item back. It goes into the next rework brief.
    ADD COLUMN feedback        text NOT NULL DEFAULT '',
    -- What the reviewer gets beside the diff: CI summary and pre-check notes.
    ADD COLUMN review_notes    text NOT NULL DEFAULT '',
    -- When the item entered waiting_ci on the current head. Decides when "no CI at all" is unavailable.
    ADD COLUMN ci_wait_since   timestamptz;

ALTER TABLE run
    ADD COLUMN model          text NOT NULL DEFAULT '',
    -- Context size of the last assistant message.
    ADD COLUMN context_tokens bigint NOT NULL DEFAULT 0,
    -- The structured result of the step: summary, verdict, findings, question.
    ADD COLUMN result         jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN error          text NOT NULL DEFAULT '',
    -- The owner asked to stop the run. The next heartbeat tells the runner.
    ADD COLUMN cancel_requested boolean NOT NULL DEFAULT false;

CREATE INDEX run_started_idx ON run (workspace_id, started_at);

CREATE TABLE push_subscription (
    id           text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    workspace_id text NOT NULL REFERENCES workspace (id),
    endpoint     text NOT NULL UNIQUE,
    p256dh       text NOT NULL,
    auth         text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- Secrets the server creates itself on first start: the cookie key and the VAPID key pair.
CREATE TABLE server_secret (
    workspace_id text NOT NULL REFERENCES workspace (id),
    name         text NOT NULL,
    value        bytea NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, name)
);
