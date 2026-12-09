-- An optional webhook per repository. GitHub tells Argus about checks and pull requests, so the
-- loop polls less often. Polling stays as the fallback.
--
-- hook_key is the random part of the URL GitHub calls. It is no secret, it only names one hook.
-- sealed_secret is the signing secret of the hook, sealed with the token vault key. The row
-- exists from the moment the owner asks for the hook, github_hook_id is set when GitHub made it.
CREATE TABLE repository_webhook (
    repository_id  text PRIMARY KEY,
    workspace_id   text NOT NULL,
    hook_key       text NOT NULL UNIQUE,
    github_hook_id bigint,
    sealed_secret  bytea NOT NULL,
    -- pending: made at GitHub, no ping yet. verified: a signed ping arrived. failed: see reason_code.
    state          text NOT NULL CHECK (state IN ('pending', 'verified', 'failed')),
    -- permission: the token lacks the permission. error: any other failure. Empty unless failed.
    reason_code    text NOT NULL DEFAULT '',
    reason         text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    verified_at    timestamptz,
    last_delivery_at timestamptz,
    FOREIGN KEY (workspace_id, repository_id) REFERENCES repository (workspace_id, id)
);

-- The ids of the deliveries that were accepted, so a redelivery does nothing twice. The loop
-- deletes old rows.
CREATE TABLE webhook_delivery (
    delivery_id  text PRIMARY KEY,
    workspace_id text NOT NULL REFERENCES workspace (id),
    received_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX webhook_delivery_received_idx ON webhook_delivery (received_at);
