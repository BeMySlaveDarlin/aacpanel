-- Scope each saved session start to the agent that opened it so a restart,
-- wake or revive never lays one agent's model, effort or account over another
-- after a conversion or name reuse. Existing rows belong to Claude, the only
-- agent that previously wrote this table.
ALTER TABLE session_starts ADD COLUMN agent text NOT NULL DEFAULT 'claude';
ALTER TABLE session_starts ADD CONSTRAINT session_starts_agent_check CHECK (agent IN ('claude', 'codex', 'agy'));
