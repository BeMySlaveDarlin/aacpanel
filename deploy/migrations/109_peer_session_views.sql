CREATE TABLE peer_session_views (
    key_id   bigint      PRIMARY KEY REFERENCES peer_keys(id) ON DELETE CASCADE,
    session  text        NOT NULL CHECK (session <> '' AND length(session) <= 128),
    seen_at  timestamptz NOT NULL DEFAULT now()
);
