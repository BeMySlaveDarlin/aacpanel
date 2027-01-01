-- The feed of a conversation goes on above its start with the one the session
-- ran before it, so the pair of every handover is read by its second half and
-- says what made it. A pair without a reason is an earlier conversation and
-- nothing more.
ALTER TABLE session_switches ADD COLUMN reason text NOT NULL DEFAULT '';
CREATE INDEX session_switches_to ON session_switches (host_id, to_conversation);

-- A restart already done left no pair. Its replacement is the conversation the
-- census last saw soonest after it under the same name in the same place. A
-- cycle called off or ended with no attempt replaced nothing, and a
-- conversation seen long after its cycle was resumed since: what followed it
-- then is another start, so none of them gets a pair.
WITH latest AS (
    SELECT DISTINCT ON (host_id, conversation) host_id, conversation, session, cwd, seen_at
      FROM session_living
     ORDER BY host_id, conversation, seen_at DESC
)
INSERT INTO session_switches (host_id, from_conversation, to_conversation, switched_at, reason)
SELECT old.host_id, old.conversation, next.conversation, old.seen_at, r.finish
  FROM session_restarts r
  JOIN latest old ON old.conversation = r.conversation
  JOIN LATERAL (
      SELECT n.conversation
        FROM latest n
       WHERE n.host_id = old.host_id AND n.session = old.session AND n.cwd = old.cwd
         AND n.seen_at > old.seen_at
       ORDER BY n.seen_at
       LIMIT 1
  ) next ON true
 WHERE r.done AND r.cancelled_at IS NULL AND r.attempts > 0
   AND r.finish IN ('restart', 'reset')
   AND old.seen_at < greatest(r.commanded_at, r.reminded_at, r.ready_at) + interval '1 hour'
   AND NOT EXISTS (
       SELECT 1 FROM session_switches s
        WHERE s.host_id = old.host_id AND s.from_conversation = old.conversation
   )
ON CONFLICT DO NOTHING;
