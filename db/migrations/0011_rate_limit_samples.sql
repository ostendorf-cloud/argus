-- Utilisation readings of a subscription limit window over time, per device. The server
-- computes the forecast of a window from them. The store writes at most one row per device and
-- window every five minutes, keeps the current window plus the one before, and caps the rows
-- of a device. Session output is untrusted, so the values are checked here as well.
CREATE TABLE rate_limit_sample (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id text             NOT NULL REFERENCES workspace (id),
    device_id    text             NOT NULL REFERENCES device (id) ON DELETE CASCADE,
    window_name  text             NOT NULL CHECK (window_name ~ '^[a-z0-9_]{1,32}$'),
    sampled_at   timestamptz      NOT NULL,
    utilization  double precision NOT NULL CHECK (utilization >= 0 AND utilization <= 1),
    resets_at    timestamptz
);

CREATE INDEX rate_limit_sample_window_idx
    ON rate_limit_sample (device_id, window_name, sampled_at);
