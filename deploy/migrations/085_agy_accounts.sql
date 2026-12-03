-- agy keeps accounts in a working contour too: the home of each is its data
-- directory under the panel's root, and every home runs on the host's
-- sign-in. The constraint is the one 080 declared on the column, named by
-- Postgres after the table and the column.
ALTER TABLE accounts DROP CONSTRAINT accounts_agent_check;
ALTER TABLE accounts ADD CONSTRAINT accounts_agent_check CHECK (agent IN ('claude', 'codex', 'agy'));
