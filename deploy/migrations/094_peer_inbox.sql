CREATE TABLE peer_inbox (
    id bigserial PRIMARY KEY,
    peer text NOT NULL,
    from_name text NOT NULL,
    contour text NOT NULL DEFAULT '',
    project text NOT NULL DEFAULT '',
    subject text NOT NULL DEFAULT '',
    body text NOT NULL,
    claim_id text NOT NULL DEFAULT '',
    expects text NOT NULL DEFAULT '',
    due_at timestamptz,
    re_id text NOT NULL DEFAULT '',
    outcome text NOT NULL DEFAULT '',
    message_id text,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX peer_inbox_peer_idx ON peer_inbox (peer, id);

CREATE UNIQUE INDEX peer_inbox_message_idx
    ON peer_inbox (peer, message_id)
    WHERE message_id IS NOT NULL;
