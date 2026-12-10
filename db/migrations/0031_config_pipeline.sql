-- The pipeline definitions of a valid state of the configuration repository, for the index.
-- One row per file pipeline/<name>.yaml. The definition holds the checked pipeline as JSON.
-- Nothing runs from it yet: the pages show the definitions, the engine keeps its built-in
-- behaviour.
CREATE TABLE config_pipeline (
    workspace_id text NOT NULL,
    state_id     text NOT NULL,
    name         text NOT NULL,
    kind         text NOT NULL CHECK (kind IN ('refinement', 'development')),
    description  text NOT NULL,
    path         text NOT NULL,
    definition   jsonb NOT NULL,
    PRIMARY KEY (state_id, name),
    FOREIGN KEY (workspace_id, state_id) REFERENCES config_state (workspace_id, id) ON DELETE CASCADE
);
