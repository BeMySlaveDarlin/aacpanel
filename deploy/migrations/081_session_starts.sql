-- The model and the effort a Claude session was opened with over its
-- project's launch, for itself alone. A restart, a move between tmux and the
-- stream and an automatic resume lay them over the map again. The session's
-- name is the key: it is what the panel keeps across all of those, while a
-- restart starts another conversation, and a conversation in tmux is not
-- known until the census sees it. A new session, and a resume someone asks
-- for, under the name drop the row of the session that held it before.
CREATE TABLE session_starts (
    host_id  integer NOT NULL REFERENCES hosts(id),
    session  text NOT NULL CHECK (session <> ''),
    model    text NOT NULL DEFAULT '',
    effort   text NOT NULL DEFAULT '',
    kept_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (host_id, session),
    CHECK (model <> '' OR effort <> '')
);
