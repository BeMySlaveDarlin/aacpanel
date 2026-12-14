CREATE TABLE peer_contacts (
    peer text NOT NULL,
    session_name text NOT NULL,
    last_message_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (peer, session_name)
);

CREATE INDEX peer_contacts_peer_at_idx ON peer_contacts (peer, last_message_at);
