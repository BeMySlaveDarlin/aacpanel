-- Panel display preferences shared across every device: one row.
CREATE TABLE panel_prefs (
    id smallint PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    prefs jsonb NOT NULL DEFAULT '{}'::jsonb,
    updated_at timestamptz NOT NULL DEFAULT now()
);
