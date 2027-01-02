-- A running step of a chain is read every two seconds, and a read that
-- answered is no action: the journal held more of them than of everything
-- people and sessions did. Only a refused read is written there now.
ALTER TABLE actions DISABLE TRIGGER actions_append_only;
DELETE FROM actions WHERE kind = 'term.peek' AND result = 'ok';
ALTER TABLE actions ENABLE TRIGGER actions_append_only;

-- The journal keeps a year. Retention deletes what is older, and the trigger
-- still refuses everybody, the owner of the table included, a younger record.
CREATE OR REPLACE FUNCTION actions_append_only() RETURNS trigger
LANGUAGE plpgsql
SET search_path = public, pg_temp
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.ts < now() - interval '1 year' THEN
            RETURN OLD;
        END IF;
        RAISE EXCEPTION 'the action log cannot be changed: record % is not deleted', OLD.id
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF OLD.result IS NOT NULL THEN
        RAISE EXCEPTION 'action % is already finished (%), the outcome is not rewritten', OLD.id, OLD.result
            USING ERRCODE = 'restrict_violation';
    END IF;
    IF NEW.id          IS DISTINCT FROM OLD.id
    OR NEW.ts          IS DISTINCT FROM OLD.ts
    OR NEW.device_id   IS DISTINCT FROM OLD.device_id
    OR NEW.device_name IS DISTINCT FROM OLD.device_name
    OR NEW.kind        IS DISTINCT FROM OLD.kind
    OR NEW.target      IS DISTINCT FROM OLD.target
    OR NEW.params      IS DISTINCT FROM OLD.params THEN
        RAISE EXCEPTION 'the action log cannot be changed: only the outcome of record % is editable', OLD.id
            USING ERRCODE = 'restrict_violation';
    END IF;
    RETURN NEW;
END;
$$;
