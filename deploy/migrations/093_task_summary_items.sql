ALTER TABLE task_summaries
    ADD COLUMN id bigserial,
    ADD COLUMN period_key text NOT NULL DEFAULT '',
    ADD COLUMN period_mode text NOT NULL DEFAULT 'range',
    ADD COLUMN period_days text[] NOT NULL DEFAULT '{}',
    ADD COLUMN agent text NOT NULL DEFAULT 'claude',
    ADD COLUMN effort text NOT NULL DEFAULT '',
    ADD COLUMN max_event_id bigint NOT NULL DEFAULT 0;

UPDATE task_summaries
SET period_key = 'range:' || to_char(period_start AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
    || '..' || to_char(period_end AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
WHERE period_key = '';

ALTER TABLE task_summaries DROP CONSTRAINT task_summaries_pkey;
ALTER TABLE task_summaries ADD PRIMARY KEY (id);

CREATE INDEX task_summaries_cache_idx
    ON task_summaries(contour_id, period_key, fingerprint, created_at DESC, id DESC);
CREATE INDEX task_summaries_contour_period_idx
    ON task_summaries(contour_id, period_key, created_at DESC, id DESC);

CREATE TABLE task_summary_items (
    id bigserial PRIMARY KEY,
    summary_id bigint NOT NULL REFERENCES task_summaries(id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position >= 0),
    project_id integer REFERENCES profile_projects(id) ON DELETE SET NULL,
    project_name text NOT NULL,
    status text NOT NULL CHECK (status IN ('done', 'in_progress', 'waiting', 'new', 'cancelled')),
    text text NOT NULL,
    voiced_at timestamptz,
    UNIQUE (summary_id, position)
);
CREATE INDEX task_summary_items_summary_idx ON task_summary_items(summary_id, position);
CREATE INDEX task_summary_items_voiced_idx ON task_summary_items(voiced_at) WHERE voiced_at IS NOT NULL;

CREATE TABLE task_summary_item_tasks (
    item_id bigint NOT NULL REFERENCES task_summary_items(id) ON DELETE CASCADE,
    project_id integer NOT NULL REFERENCES profile_projects(id) ON DELETE CASCADE,
    task_number bigint NOT NULL CHECK (task_number > 0),
    through_event_id bigint NOT NULL DEFAULT 0,
    through_event_at timestamptz,
    PRIMARY KEY (item_id, project_id, task_number)
);
CREATE INDEX task_summary_item_tasks_task_idx
    ON task_summary_item_tasks(project_id, task_number, through_event_id DESC);
