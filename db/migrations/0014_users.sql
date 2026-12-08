-- Users, profiles, the token vault and login sessions. Every user has an own workspace.
--
-- THIS MIGRATION DELETES ALL EXISTING DATA. The old shared workspace and everything in it is
-- removed: repositories, work items, devices, enrolment tokens, runs, cards, decisions, plans,
-- records, push subscriptions and settings. Devices must be enrolled again. The server secrets
-- (the cookie key and the push keys) stay. The migration runs on an empty and on a filled
-- database.

-- The server secrets belong to the server, not to a workspace. They lose the column first, so
-- the delete below does not reach them. Until now they hung on the workspace "default", so the
-- rows of any other workspace are dropped to keep the name unique.
DELETE FROM server_secret WHERE workspace_id <> 'default';
ALTER TABLE server_secret DROP CONSTRAINT server_secret_pkey;
ALTER TABLE server_secret DROP COLUMN workspace_id;
ALTER TABLE server_secret ADD PRIMARY KEY (name);

-- Every table with a workspace_id references workspace, directly or through a composite key,
-- so one cascading truncate empties them all. It also removes the workspace "default".
-- The audit log refuses a truncate, so the guard is lifted for this one statement and put back
-- in the same transaction. The owner decided that the old audit rows go with the old data.
DROP TRIGGER audit_log_no_truncate ON audit_log;
TRUNCATE workspace CASCADE;
CREATE TRIGGER audit_log_no_truncate
    BEFORE TRUNCATE ON audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION audit_log_append_only();

CREATE TABLE app_user (
    id            text PRIMARY KEY DEFAULT gen_random_uuid()::text,
    -- How the user signs in: oidc, or owner for the owner token login.
    kind          text NOT NULL CHECK (kind IN ('oidc', 'owner')),
    -- The issuer of an OIDC user. Empty for the owner.
    issuer        text NOT NULL DEFAULT '',
    -- The "sub" claim of an OIDC user, or a fixed value for the owner. Never an email.
    subject       text NOT NULL CHECK (subject <> ''),
    display_name  text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz,
    -- A removed user cannot sign in and loses every session.
    removed_at    timestamptz,
    UNIQUE (kind, issuer, subject)
);

-- The link from a user to the one workspace the user works in. Both sides are unique.
CREATE TABLE user_workspace (
    user_id      text PRIMARY KEY REFERENCES app_user (id) ON DELETE CASCADE,
    workspace_id text NOT NULL UNIQUE REFERENCES workspace (id)
);

-- The name and email of the commits Argus makes for the user.
CREATE TABLE profile (
    user_id    text PRIMARY KEY REFERENCES app_user (id) ON DELETE CASCADE,
    git_name   text NOT NULL DEFAULT '',
    git_email  text NOT NULL DEFAULT '',
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- The personal access token of the user for GitHub. The token is sealed (AES-256-GCM, see
-- package secretbox) and never leaves the server in clear. The other columns are what GitHub
-- reported when the token was stored.
CREATE TABLE user_token (
    user_id      text PRIMARY KEY REFERENCES app_user (id) ON DELETE CASCADE,
    sealed       bytea NOT NULL,
    -- classic or fine_grained
    kind         text NOT NULL CHECK (kind IN ('classic', 'fine_grained')),
    github_login text NOT NULL,
    github_id    bigint NOT NULL,
    scopes       text[] NOT NULL DEFAULT '{}',
    repositories integer NOT NULL DEFAULT 0,
    truncated    boolean NOT NULL DEFAULT false,
    verified_at  timestamptz NOT NULL DEFAULT now(),
    -- A new random value for every stored token. A rejection by GitHub counts only for the
    -- version of the token that was rejected.
    version      text NOT NULL DEFAULT gen_random_uuid()::text
);

-- A login session. The id is random, only its hash is stored, so a copy of the database
-- gives no session.
CREATE TABLE login_session (
    id_hash    bytea PRIMARY KEY,
    user_id    text NOT NULL REFERENCES app_user (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

CREATE INDEX login_session_user_idx ON login_session (user_id);
