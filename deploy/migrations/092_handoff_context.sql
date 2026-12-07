ALTER TABLE project_handoffs ADD COLUMN stamp jsonb NOT NULL DEFAULT 'null';
ALTER TABLE project_handoffs ADD COLUMN journal text NOT NULL DEFAULT '';
