-- Usage rows record which agent produced each conversation so codex threads
-- can be named and shown beside claude conversations.
ALTER TABLE usage_sessions
    ADD COLUMN agent text NOT NULL DEFAULT 'claude';
