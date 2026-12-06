-- Codex permissions use a single scale (plan, ask, acceptEdits, auto) plus
-- held off-scale values. Translate projects before groups and contours so a
-- project storing only one of codexApproval or codexSandbox resolves its
-- missing half from the levels above instead of silently dropping it.
UPDATE profile_projects AS p
SET launch = (p.launch - 'codexApproval' - 'codexSandbox') || jsonb_build_object(
    'codexPermissionMode',
    CASE
        WHEN eff.sandbox = 'danger-full-access' AND eff.approval = 'never' THEN 'danger-full-access:never'
        WHEN eff.sandbox = 'danger-full-access' THEN 'danger-full-access'
        WHEN eff.approval = 'never' AND eff.sandbox = 'read-only' THEN 'read-only:never'
        WHEN eff.approval = 'never' THEN 'never'
        WHEN eff.approval = 'untrusted' AND eff.sandbox = 'read-only' THEN 'untrusted:read-only'
        WHEN eff.approval = 'untrusted' THEN 'untrusted'
        WHEN eff.sandbox = 'read-only' THEN 'ask'
        ELSE 'acceptEdits'
    END
)
FROM (
    SELECT
        p2.id,
        COALESCE(p2.launch->>'codexSandbox', g.launch->>'codexSandbox', c.launch->>'codexSandbox') AS sandbox,
        COALESCE(p2.launch->>'codexApproval', g.launch->>'codexApproval', c.launch->>'codexApproval') AS approval
    FROM profile_projects p2
    JOIN profile_groups g ON g.id = p2.group_id
    JOIN profiles c ON c.id = g.profile_id
    WHERE (p2.launch ? 'codexApproval' OR p2.launch ? 'codexSandbox')
      AND NOT (p2.launch ? 'codexPermissionMode')
) AS eff
WHERE p.id = eff.id;

UPDATE profile_projects
SET launch = launch - 'codexApproval' - 'codexSandbox'
WHERE launch ? 'codexApproval' OR launch ? 'codexSandbox';

UPDATE profile_groups AS g
SET launch = (g.launch - 'codexApproval' - 'codexSandbox') || jsonb_build_object(
    'codexPermissionMode',
    CASE
        WHEN eff.sandbox = 'danger-full-access' AND eff.approval = 'never' THEN 'danger-full-access:never'
        WHEN eff.sandbox = 'danger-full-access' THEN 'danger-full-access'
        WHEN eff.approval = 'never' AND eff.sandbox = 'read-only' THEN 'read-only:never'
        WHEN eff.approval = 'never' THEN 'never'
        WHEN eff.approval = 'untrusted' AND eff.sandbox = 'read-only' THEN 'untrusted:read-only'
        WHEN eff.approval = 'untrusted' THEN 'untrusted'
        WHEN eff.sandbox = 'read-only' THEN 'ask'
        ELSE 'acceptEdits'
    END
)
FROM (
    SELECT
        g2.id,
        COALESCE(g2.launch->>'codexSandbox', c.launch->>'codexSandbox') AS sandbox,
        COALESCE(g2.launch->>'codexApproval', c.launch->>'codexApproval') AS approval
    FROM profile_groups g2
    JOIN profiles c ON c.id = g2.profile_id
    WHERE (g2.launch ? 'codexApproval' OR g2.launch ? 'codexSandbox')
      AND NOT (g2.launch ? 'codexPermissionMode')
) AS eff
WHERE g.id = eff.id;

UPDATE profile_groups
SET launch = launch - 'codexApproval' - 'codexSandbox'
WHERE launch ? 'codexApproval' OR launch ? 'codexSandbox';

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
