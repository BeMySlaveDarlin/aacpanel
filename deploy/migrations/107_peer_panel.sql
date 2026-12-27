CREATE TABLE panel_identity (
    id         smallint    PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    panel_id   uuid        NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO panel_identity (panel_id) VALUES (gen_random_uuid());

CREATE TABLE peer_keys (
    id         bigserial   PRIMARY KEY,
    name       text        NOT NULL,
    scope      text        NOT NULL DEFAULT 'conversations' CHECK (scope IN ('conversations')),
    key_hash   bytea       NOT NULL UNIQUE CHECK (length(key_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    last_seen  timestamptz,
    revoked_at timestamptz
);

CREATE TABLE peer_operations (
    key_id        bigint      NOT NULL REFERENCES peer_keys(id) ON DELETE CASCADE,
    operation_id  uuid        NOT NULL,
    body_sha256   bytea       NOT NULL CHECK (length(body_sha256) = 32),
    state         text        NOT NULL CHECK (state IN ('running', 'done', 'unknown')),
    status_code   integer,
    content_type  text        NOT NULL DEFAULT '',
    response_body bytea,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (key_id, operation_id)
);

CREATE INDEX peer_operations_created_idx ON peer_operations (created_at);

CREATE INDEX peer_operations_running_idx
    ON peer_operations (state)
    WHERE state = 'running';
