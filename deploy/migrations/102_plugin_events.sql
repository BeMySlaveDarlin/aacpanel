CREATE TABLE IF NOT EXISTS plugin_events_seen (
    instance_id TEXT NOT NULL REFERENCES plugin_instances(id) ON DELETE CASCADE,
    event_id    TEXT NOT NULL,
    event_key   TEXT NOT NULL,
    title       TEXT NOT NULL,
    seen_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    pushed      BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (instance_id, event_key)
);

CREATE INDEX IF NOT EXISTS plugin_events_seen_at_idx ON plugin_events_seen (instance_id, seen_at DESC);

CREATE TABLE IF NOT EXISTS plugin_poll_state (
    instance_id TEXT PRIMARY KEY REFERENCES plugin_instances(id) ON DELETE CASCADE,
    cursor      TEXT NOT NULL DEFAULT '',
    polled_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
