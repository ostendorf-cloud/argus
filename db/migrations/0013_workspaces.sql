-- Workspaces become real. Every workspace has a state, and every reference between rows of
-- one workspace is also enforced as a composite foreign key, so a row cannot point into
-- another workspace.

-- active: the loop and the runner routes serve the workspace.
-- reauth: the credentials of the workspace need the owner to sign in again.
-- suspended: the workspace is switched off.
ALTER TABLE workspace
    ADD COLUMN state        text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'reauth', 'suspended')),
    ADD COLUMN state_reason text NOT NULL DEFAULT '';

-- The targets of the composite foreign keys. The id alone is already unique.
ALTER TABLE repository ADD CONSTRAINT repository_workspace_id_key UNIQUE (workspace_id, id);
ALTER TABLE work_item  ADD CONSTRAINT work_item_workspace_id_key  UNIQUE (workspace_id, id);
ALTER TABLE device     ADD CONSTRAINT device_workspace_id_key     UNIQUE (workspace_id, id);
ALTER TABLE run        ADD CONSTRAINT run_workspace_id_key        UNIQUE (workspace_id, id);
ALTER TABLE card       ADD CONSTRAINT card_workspace_id_key       UNIQUE (workspace_id, id);
ALTER TABLE decision   ADD CONSTRAINT decision_workspace_id_key   UNIQUE (workspace_id, id);
ALTER TABLE adr        ADD CONSTRAINT adr_workspace_id_key        UNIQUE (workspace_id, id);

-- The two tables without a workspace_id get one, filled from the row they belong to. A
-- dependency whose two work items lie in different workspaces fails the keys below, and so
-- the whole migration.
ALTER TABLE work_item_dependency ADD COLUMN workspace_id text;
UPDATE work_item_dependency d SET workspace_id = w.workspace_id FROM work_item w WHERE w.id = d.work_item_id;
ALTER TABLE work_item_dependency
    ALTER COLUMN workspace_id SET NOT NULL,
    ADD CONSTRAINT work_item_dependency_workspace_fkey FOREIGN KEY (workspace_id) REFERENCES workspace (id),
    ADD CONSTRAINT work_item_dependency_item_ws_fkey FOREIGN KEY (workspace_id, work_item_id)
        REFERENCES work_item (workspace_id, id),
    ADD CONSTRAINT work_item_dependency_on_ws_fkey FOREIGN KEY (workspace_id, depends_on_id)
        REFERENCES work_item (workspace_id, id);

ALTER TABLE adr_event ADD COLUMN workspace_id text;
UPDATE adr_event e SET workspace_id = a.workspace_id FROM adr a WHERE a.id = e.adr_id;
ALTER TABLE adr_event
    ALTER COLUMN workspace_id SET NOT NULL,
    ADD CONSTRAINT adr_event_workspace_fkey FOREIGN KEY (workspace_id) REFERENCES workspace (id),
    ADD CONSTRAINT adr_event_adr_ws_fkey FOREIGN KEY (workspace_id, adr_id)
        REFERENCES adr (workspace_id, id);

-- The existing single column foreign keys stay. With MATCH SIMPLE a null in a nullable
-- reference column switches the composite check off, as it does for the single column check.
ALTER TABLE work_item
    ADD CONSTRAINT work_item_repository_ws_fkey FOREIGN KEY (workspace_id, repository_id)
        REFERENCES repository (workspace_id, id),
    ADD CONSTRAINT work_item_parent_ws_fkey FOREIGN KEY (workspace_id, parent_id)
        REFERENCES work_item (workspace_id, id);

ALTER TABLE enrolment_token
    ADD CONSTRAINT enrolment_token_device_ws_fkey FOREIGN KEY (workspace_id, device_id)
        REFERENCES device (workspace_id, id);

ALTER TABLE run
    ADD CONSTRAINT run_work_item_ws_fkey FOREIGN KEY (workspace_id, work_item_id)
        REFERENCES work_item (workspace_id, id),
    ADD CONSTRAINT run_device_ws_fkey FOREIGN KEY (workspace_id, device_id)
        REFERENCES device (workspace_id, id);

ALTER TABLE card
    ADD CONSTRAINT card_work_item_ws_fkey FOREIGN KEY (workspace_id, work_item_id)
        REFERENCES work_item (workspace_id, id);

ALTER TABLE decision
    ADD CONSTRAINT decision_repository_ws_fkey FOREIGN KEY (workspace_id, repository_id)
        REFERENCES repository (workspace_id, id),
    ADD CONSTRAINT decision_work_item_ws_fkey FOREIGN KEY (workspace_id, work_item_id)
        REFERENCES work_item (workspace_id, id),
    ADD CONSTRAINT decision_card_ws_fkey FOREIGN KEY (workspace_id, card_id)
        REFERENCES card (workspace_id, id);

ALTER TABLE audit_log
    ADD CONSTRAINT audit_log_work_item_ws_fkey FOREIGN KEY (workspace_id, work_item_id)
        REFERENCES work_item (workspace_id, id);

ALTER TABLE plan
    ADD CONSTRAINT plan_work_item_ws_fkey FOREIGN KEY (workspace_id, work_item_id)
        REFERENCES work_item (workspace_id, id),
    ADD CONSTRAINT plan_run_ws_fkey FOREIGN KEY (workspace_id, run_id)
        REFERENCES run (workspace_id, id);

ALTER TABLE rate_limit_sample
    ADD CONSTRAINT rate_limit_sample_device_ws_fkey FOREIGN KEY (workspace_id, device_id)
        REFERENCES device (workspace_id, id) ON DELETE CASCADE;

ALTER TABLE adr
    ADD CONSTRAINT adr_repository_ws_fkey FOREIGN KEY (workspace_id, repository_id)
        REFERENCES repository (workspace_id, id),
    ADD CONSTRAINT adr_supersedes_ws_fkey FOREIGN KEY (workspace_id, supersedes_id)
        REFERENCES adr (workspace_id, id),
    ADD CONSTRAINT adr_work_item_ws_fkey FOREIGN KEY (workspace_id, work_item_id)
        REFERENCES work_item (workspace_id, id),
    ADD CONSTRAINT adr_decision_ws_fkey FOREIGN KEY (workspace_id, decision_id)
        REFERENCES decision (workspace_id, id);
