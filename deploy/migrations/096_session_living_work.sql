-- Activity captured in each session census so reboot recovery can tell a
-- conversation interrupted mid-turn or with background work running what was
-- lost, and whether a coordinated shutdown let it finish saving.
ALTER TABLE session_living
    ADD COLUMN busy           boolean NOT NULL DEFAULT false,
    ADD COLUMN waiting        boolean NOT NULL DEFAULT false,
    ADD COLUMN active_step    text    NOT NULL DEFAULT '',
    ADD COLUMN work           text[]  NOT NULL DEFAULT '{}',
    ADD COLUMN shutdown_saved boolean;
