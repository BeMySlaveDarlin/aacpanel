CREATE TABLE session_converts (
    conversation text PRIMARY KEY CHECK (conversation <> ''),
    target_agent text NOT NULL CHECK (target_agent IN ('claude', 'codex', 'agy')),
    anyway boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);
