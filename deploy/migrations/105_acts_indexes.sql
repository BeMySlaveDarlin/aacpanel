-- Partial indexes for live act lookups by kind and active chain polling.
CREATE INDEX acts_open_kind ON acts (kind, created_at, id)
    WHERE state IN ('open', 'failed');

CREATE INDEX acts_chains ON acts (created_at, id)
    WHERE step IS NOT NULL;
