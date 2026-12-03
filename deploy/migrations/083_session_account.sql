-- The account a session was opened on over the one its project is bound to,
-- by the names its home is built from: a restart, a move and an automatic
-- resume start it there again while the account is still one of the project's
-- contour. Kept only where it is not the binding's, so a session opened on the
-- bound account follows the binding as every other does.
ALTER TABLE session_starts ADD COLUMN account_contour text NOT NULL DEFAULT '';
ALTER TABLE session_starts ADD COLUMN account text NOT NULL DEFAULT '';
ALTER TABLE session_starts DROP CONSTRAINT session_starts_check;
ALTER TABLE session_starts ADD CONSTRAINT session_starts_check CHECK (model <> '' OR effort <> '' OR account <> '');
ALTER TABLE session_starts ADD CONSTRAINT session_starts_account_check CHECK ((account = '') = (account_contour = ''));
