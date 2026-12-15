-- Record when an open claim's recipient was last seen live or sleeping so the
-- orphan timeout survives service restarts.
ALTER TABLE acts ADD COLUMN peer_seen_at timestamptz;
UPDATE acts SET peer_seen_at = created_at
WHERE kind = 'claim' AND state = 'open' AND peer_seen_at IS NULL;
