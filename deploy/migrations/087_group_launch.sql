-- Groups are a level of the launch between a contour and its projects:
-- a parameter set on a group applies to every project inside it unless
-- the project overrides it.
ALTER TABLE profile_groups
    ADD COLUMN launch jsonb NOT NULL DEFAULT '{}'::jsonb;
