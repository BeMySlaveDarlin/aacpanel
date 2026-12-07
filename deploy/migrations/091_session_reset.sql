ALTER TABLE session_restarts DROP CONSTRAINT IF EXISTS session_restarts_finish_check;
ALTER TABLE session_restarts ADD CONSTRAINT session_restarts_finish_check
    CHECK (finish IN ('restart', 'close', 'finalize', 'convert', 'reset'));

CREATE TABLE session_switches (
    host_id           integer NOT NULL REFERENCES hosts(id),
    from_conversation text NOT NULL CHECK (from_conversation <> ''),
    to_conversation   text NOT NULL CHECK (to_conversation <> ''),
    switched_at       timestamptz NOT NULL,
    PRIMARY KEY (host_id, from_conversation, to_conversation)
);
