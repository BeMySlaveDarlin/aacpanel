-- Per-device push preferences. The panel-wide row in push_prefs stays as the
-- starting choice for a device that has no row here yet.
CREATE TABLE push_prefs_device (
    device_id  integer     PRIMARY KEY REFERENCES devices(id) ON DELETE CASCADE,
    prefs      jsonb       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(prefs) = 'object'),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Copy the current panel-wide choice and any non-empty plugin instance push
-- defaults to every existing device.
WITH base AS (
    SELECT COALESCE((SELECT prefs FROM push_prefs WHERE id = 1), '{}'::jsonb) AS prefs,
           COALESCE((SELECT updated_at FROM push_prefs WHERE id = 1), now()) AS updated_at
),
plugin_defaults AS (
    SELECT COALESCE(
        jsonb_object_agg(id, push_prefs) FILTER (WHERE push_prefs <> '{}'::jsonb),
        '{}'::jsonb
    ) AS plugins
      FROM plugin_instances
)
INSERT INTO push_prefs_device (device_id, prefs, updated_at)
SELECT d.id,
       CASE
           WHEN pd.plugins <> '{}'::jsonb AND (b.prefs -> 'plugins') IS NULL
               THEN jsonb_set(b.prefs, '{plugins}', pd.plugins, true)
           ELSE b.prefs
       END,
       b.updated_at
  FROM devices d
  CROSS JOIN base b
  CROSS JOIN plugin_defaults pd
ON CONFLICT (device_id) DO NOTHING;
