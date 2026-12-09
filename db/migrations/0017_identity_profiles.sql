-- Identity profiles: a user keeps several profiles (label, git name, git email, one signing key)
-- and each repository points at one. The profile of today becomes the default profile of its
-- user. A repository without a profile of its own uses the default profile.

ALTER TABLE profile DROP CONSTRAINT profile_pkey;
ALTER TABLE profile ADD COLUMN id text NOT NULL DEFAULT gen_random_uuid()::text;
ALTER TABLE profile ADD PRIMARY KEY (id);
ALTER TABLE profile ADD COLUMN label text NOT NULL DEFAULT 'Default';
-- The public key line of the signing key. Empty means the own key of the device that runs the job.
ALTER TABLE profile ADD COLUMN signing_key text NOT NULL DEFAULT '';
-- Every row that exists is the one profile of its user, so it is the default. Later rows are not.
ALTER TABLE profile ADD COLUMN is_default boolean NOT NULL DEFAULT true;
ALTER TABLE profile ALTER COLUMN is_default SET DEFAULT false;

-- Exactly one default per user, and a label is unique per user.
CREATE UNIQUE INDEX profile_default_key ON profile (user_id) WHERE is_default;
CREATE UNIQUE INDEX profile_label_key ON profile (user_id, lower(label));

-- A deleted profile leaves the repository without one, which means the default profile.
ALTER TABLE repository ADD COLUMN profile_id text REFERENCES profile (id) ON DELETE SET NULL;
