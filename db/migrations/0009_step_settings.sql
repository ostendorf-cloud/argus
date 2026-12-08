-- The model and the reasoning effort of each step that runs a session, set in the web app.
-- step_definition (0001) is not used by any code. It is a versioned, immutable definition
-- with a brief template and a token budget, which these two values do not fit. It stays for
-- the pipeline definition of the configuration repository.
--
-- The rows are seeded by the server at start from ARGUS_MODEL_* and the built in defaults.
-- A migration cannot read the environment.
CREATE TABLE step_setting (
    workspace_id text NOT NULL REFERENCES workspace (id),
    step_type    text NOT NULL CHECK (step_type IN ('plan', 'implement', 'rework', 'review')),
    model        text NOT NULL CHECK (model ~ '^[A-Za-z0-9][A-Za-z0-9._\[\]-]{0,63}$'),
    effort       text NOT NULL CHECK (effort IN ('low', 'medium', 'high', 'xhigh', 'max')),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, step_type)
);

-- What a run used. model is what the server asked for. model_used is the id the session
-- stream reported, empty until a message came. effort is what the server asked for.
ALTER TABLE run
    ADD COLUMN effort     text NOT NULL DEFAULT '',
    ADD COLUMN model_used text NOT NULL DEFAULT '';
