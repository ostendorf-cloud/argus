-- The ids of webhook deliveries are kept per workspace. The same id in two workspaces is two
-- deliveries, and one workspace cannot use up the key space of another. The store keeps at
-- most a fixed number of rows per workspace.
ALTER TABLE webhook_delivery DROP CONSTRAINT webhook_delivery_pkey;
ALTER TABLE webhook_delivery ADD PRIMARY KEY (workspace_id, delivery_id);
DROP INDEX webhook_delivery_received_idx;
CREATE INDEX webhook_delivery_received_idx ON webhook_delivery (workspace_id, received_at);
