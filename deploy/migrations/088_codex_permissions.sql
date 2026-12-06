-- Codex permissions use a single scale (plan, ask, acceptEdits, auto) plus
-- held off-scale values for legacy choices. Translate stored codexApproval
-- and codexSandbox pairs into codexPermissionMode without dropping any
-- off-scale setting.
UPDATE profiles
SET launch = (launch - 'codexApproval' - 'codexSandbox') || jsonb_build_object(
    'codexPermissionMode',
    CASE
        WHEN launch->>'codexSandbox' = 'danger-full-access' AND launch->>'codexApproval' = 'never' THEN 'danger-full-access:never'
        WHEN launch->>'codexSandbox' = 'danger-full-access' THEN 'danger-full-access'
        WHEN launch->>'codexApproval' = 'never' AND launch->>'codexSandbox' = 'read-only' THEN 'read-only:never'
        WHEN launch->>'codexApproval' = 'never' THEN 'never'
        WHEN launch->>'codexApproval' = 'untrusted' AND launch->>'codexSandbox' = 'read-only' THEN 'untrusted:read-only'
        WHEN launch->>'codexApproval' = 'untrusted' THEN 'untrusted'
        WHEN launch->>'codexSandbox' = 'read-only' THEN 'ask'
        ELSE 'acceptEdits'
    END
)
WHERE (launch ? 'codexApproval' OR launch ? 'codexSandbox')
  AND NOT (launch ? 'codexPermissionMode');

UPDATE profiles
SET launch = launch - 'codexApproval' - 'codexSandbox'
WHERE launch ? 'codexApproval' OR launch ? 'codexSandbox';

UPDATE profile_groups
SET launch = (launch - 'codexApproval' - 'codexSandbox') || jsonb_build_object(
    'codexPermissionMode',
    CASE
        WHEN launch->>'codexSandbox' = 'danger-full-access' AND launch->>'codexApproval' = 'never' THEN 'danger-full-access:never'
        WHEN launch->>'codexSandbox' = 'danger-full-access' THEN 'danger-full-access'
        WHEN launch->>'codexApproval' = 'never' AND launch->>'codexSandbox' = 'read-only' THEN 'read-only:never'
        WHEN launch->>'codexApproval' = 'never' THEN 'never'
        WHEN launch->>'codexApproval' = 'untrusted' AND launch->>'codexSandbox' = 'read-only' THEN 'untrusted:read-only'
        WHEN launch->>'codexApproval' = 'untrusted' THEN 'untrusted'
        WHEN launch->>'codexSandbox' = 'read-only' THEN 'ask'
        ELSE 'acceptEdits'
    END
)
WHERE (launch ? 'codexApproval' OR launch ? 'codexSandbox')
  AND NOT (launch ? 'codexPermissionMode');

UPDATE profile_groups
SET launch = launch - 'codexApproval' - 'codexSandbox'
WHERE launch ? 'codexApproval' OR launch ? 'codexSandbox';

UPDATE profile_projects
SET launch = (launch - 'codexApproval' - 'codexSandbox') || jsonb_build_object(
    'codexPermissionMode',
    CASE
        WHEN launch->>'codexSandbox' = 'danger-full-access' AND launch->>'codexApproval' = 'never' THEN 'danger-full-access:never'
        WHEN launch->>'codexSandbox' = 'danger-full-access' THEN 'danger-full-access'
        WHEN launch->>'codexApproval' = 'never' AND launch->>'codexSandbox' = 'read-only' THEN 'read-only:never'
        WHEN launch->>'codexApproval' = 'never' THEN 'never'
        WHEN launch->>'codexApproval' = 'untrusted' AND launch->>'codexSandbox' = 'read-only' THEN 'untrusted:read-only'
        WHEN launch->>'codexApproval' = 'untrusted' THEN 'untrusted'
        WHEN launch->>'codexSandbox' = 'read-only' THEN 'ask'
        ELSE 'acceptEdits'
    END
)
WHERE (launch ? 'codexApproval' OR launch ? 'codexSandbox')
  AND NOT (launch ? 'codexPermissionMode');

UPDATE profile_projects
SET launch = launch - 'codexApproval' - 'codexSandbox'
WHERE launch ? 'codexApproval' OR launch ? 'codexSandbox';
