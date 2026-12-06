-- What a claude account runs on: the sign-in of its home, or a long-lived
-- token of claude setup-token. The token itself lives on the host alone, in a
-- file only the owner reads; the map keeps when it was put, how long it is
-- good for and a short print of it, by which a token put again reads as the
-- same one or another. An account on its token may hold none for a while —
-- taken off, or never put — and its sessions do not start until one is.
ALTER TABLE accounts ADD COLUMN auth text NOT NULL DEFAULT 'home' CHECK (auth IN ('home', 'token'));
ALTER TABLE accounts ADD COLUMN token_print text NOT NULL DEFAULT '';
ALTER TABLE accounts ADD COLUMN token_at timestamptz;
ALTER TABLE accounts ADD COLUMN token_until timestamptz;
ALTER TABLE accounts ADD CONSTRAINT accounts_auth_agent CHECK (auth = 'home' OR agent = 'claude');
ALTER TABLE accounts ADD CONSTRAINT accounts_token_check CHECK (
    (token_print = '') = (token_at IS NULL) AND (token_at IS NULL) = (token_until IS NULL)
    AND (auth = 'token' OR token_print = ''));
