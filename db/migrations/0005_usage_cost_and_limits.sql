-- A run says where its cost comes from. reported is total_cost_usd of the session, estimated is
-- computed from the tokens, unknown means no figure exists and the amount is zero. Before this
-- column a missing cost was stored as zero, so a run with a zero amount is unknown.
ALTER TABLE run
    ADD COLUMN cost_kind text NOT NULL DEFAULT 'unknown'
        CHECK (cost_kind IN ('reported', 'estimated', 'unknown'));

UPDATE run SET cost_kind = 'reported' WHERE estimated_cost_usd > 0;

-- The last subscription limit state a device reported, per window such as seven_day.
-- The value is an object: {"<window>": {"status": "...", "utilization": 0.24,
-- "resets_at": "<RFC 3339>", "seen_at": "<RFC 3339>"}}.
ALTER TABLE device
    ADD COLUMN rate_limits jsonb NOT NULL DEFAULT '{}';
