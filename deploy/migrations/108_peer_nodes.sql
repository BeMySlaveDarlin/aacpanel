CREATE TABLE peer_nodes (
    id           bigserial   PRIMARY KEY,
    name         text        NOT NULL,
    address      text        NOT NULL UNIQUE,
    peer_key     text        NOT NULL,
    panel_id     uuid        NOT NULL UNIQUE,
    protocol     integer     NOT NULL DEFAULT 1,
    scope        text        NOT NULL DEFAULT '',
    build        text        NOT NULL DEFAULT '',
    capabilities jsonb       NOT NULL DEFAULT '{}'::jsonb,
    status       text        NOT NULL DEFAULT 'online' CHECK (status IN ('online', 'offline', 'revoked')),
    last_seen    timestamptz,
    last_error   text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
