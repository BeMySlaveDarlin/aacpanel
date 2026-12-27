CREATE TABLE peer_events (
    id      bigserial   PRIMARY KEY,
    at      timestamptz NOT NULL DEFAULT now(),
    message jsonb       NOT NULL
);

CREATE INDEX peer_events_at_idx ON peer_events (at);

ALTER TABLE peer_nodes
    ADD COLUMN event_cursor  bigint,
    ADD COLUMN offline_since timestamptz,
    ADD COLUMN offline_told  boolean NOT NULL DEFAULT false;
