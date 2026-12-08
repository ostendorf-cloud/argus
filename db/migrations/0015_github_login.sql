-- Sign in with GitHub: a user kind for GitHub accounts, a token kind for the OAuth token of the
-- login with its lifetime and refresh token, and a confirmation of the profile.

ALTER TABLE app_user DROP CONSTRAINT app_user_kind_check;
ALTER TABLE app_user ADD CONSTRAINT app_user_kind_check CHECK (kind IN ('oidc', 'owner', 'github'));

ALTER TABLE user_token DROP CONSTRAINT user_token_kind_check;
ALTER TABLE user_token ADD CONSTRAINT user_token_kind_check CHECK (kind IN ('classic', 'fine_grained', 'oauth'));

-- The refresh token is sealed like the access token, with an additional data string of its own.
-- A token without expires_at never expires and is never refreshed. A personal access token has
-- none of the three columns.
ALTER TABLE user_token ADD COLUMN sealed_refresh bytea;
ALTER TABLE user_token ADD COLUMN expires_at timestamptz;
ALTER TABLE user_token ADD COLUMN refresh_expires_at timestamptz;

-- The time the user confirmed the commit identity. Only a GitHub user needs it: name and email
-- come from the account, and the user checks the email once.
ALTER TABLE profile ADD COLUMN confirmed_at timestamptz;
