-- A contour may have no configuration directory of its own: one of accounts
-- alone, whose homes lie under the panel's root by its name, and the codex or
-- agy contour the installer puts on the map, whose homes the host lists by its
-- name. It keeps '' — the column stays NOT NULL, so "none" is one value to
-- every reader — and anything else is still an absolute path: the service in
-- the container has a working directory of its own, and a relative path would
-- resolve against it. The constraint is the one 029 declared on the column,
-- named by Postgres after the table and the column.
ALTER TABLE profiles DROP CONSTRAINT profiles_config_dir_check;
ALTER TABLE profiles ADD CONSTRAINT profiles_config_dir_check CHECK (config_dir = '' OR config_dir LIKE '/%');
