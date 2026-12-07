ALTER TABLE session_restarts DROP CONSTRAINT IF EXISTS session_restarts_finish_check;
ALTER TABLE session_restarts ADD CONSTRAINT session_restarts_finish_check
    CHECK (finish IN ('restart', 'close', 'finalize', 'convert', 'reset'));
