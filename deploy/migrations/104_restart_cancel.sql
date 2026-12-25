-- When the person called a preparation off. A restart at the cap cancelled so
-- never starts on its conversation by itself again; a new preparation the
-- person asks for clears the mark.
ALTER TABLE session_restarts ADD COLUMN cancelled_at timestamptz;
