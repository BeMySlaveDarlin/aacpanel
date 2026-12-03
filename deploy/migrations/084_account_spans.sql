-- When a conversation ran on the home of an account of the map, as the census
-- of the live sessions saw it: the transcripts of the accounts of a contour lie
-- in one shared directory, so the transcript alone does not tell which account
-- spent its tokens. A span runs from the first census that saw the
-- conversation on the account to one census period past the last; a
-- conversation that went on on another account starts a span of its own there,
-- and the old span stays the old account's.
CREATE TABLE account_spans (
    conversation text NOT NULL CHECK (conversation <> ''),
    since        timestamptz NOT NULL,
    until        timestamptz NOT NULL,
    account_id   integer NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    -- The name of the session the conversation ran under, as it last ran on
    -- the account.
    session      text NOT NULL DEFAULT '',
    PRIMARY KEY (conversation, since),
    CHECK (until >= since)
);

CREATE INDEX account_spans_account ON account_spans (account_id, until);
CREATE INDEX account_spans_session ON account_spans (session, until);
