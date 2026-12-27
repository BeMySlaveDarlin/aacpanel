-- When the session was told that the person dismissed the brief. The mark is
-- there only while the document could not be taken off the shelf: dismissing it
-- again takes it off without a second letter.
ALTER TABLE brief_draft ADD COLUMN dismissed_at timestamptz;
