-- A boot's revival list is persisted at claim time so a boot cut short before
-- recovery completes passes its unraised conversations on to the next boot.
ALTER TABLE session_boots
    ADD COLUMN revival_finished_at timestamptz;

-- A boot claimed before its revival list was kept has nothing left to resume:
-- without the mark the service would take it for a recovery cut short.
UPDATE session_boots SET revival_finished_at = now() WHERE claimed;

CREATE TABLE session_revivals (
    host_id        integer NOT NULL,
    boot_id        text    NOT NULL,
    conversation   text    NOT NULL CHECK (conversation <> ''),
    source_boot_id text    NOT NULL CHECK (source_boot_id <> ''),
    attempted_at   timestamptz,
    PRIMARY KEY (host_id, boot_id, conversation),
    FOREIGN KEY (host_id, boot_id) REFERENCES session_boots(host_id, boot_id) ON DELETE CASCADE,
    FOREIGN KEY (host_id, source_boot_id, conversation) REFERENCES session_living(host_id, boot_id, conversation) ON DELETE CASCADE
);
