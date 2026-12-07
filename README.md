# Argus

Argus runs AI development work in parallel and calls its owner only when a decision is needed.

A scheduler written in code holds the state of all work in PostgreSQL.
Each pipeline step runs as one short agent session on a registered device.
The owner adds work, answers inbox cards and confirms releases.

## Status

Stage 1 is under construction. Nothing is released yet.

## Run it

Build both binaries. The server embeds the web app.

```sh
mise run build
```

Start the server. It needs PostgreSQL 17, one login method and one GitHub credential.

```sh
export ARGUS_DATABASE_URL='postgres://user:password@localhost:5432/argus?sslmode=disable'
export ARGUS_PUBLIC_URL='https://argus.example'
# Login with OIDC, bound to one account by subject or verified email.
export ARGUS_OIDC_ISSUER='https://keycloak.example/realms/main'
export ARGUS_OIDC_CLIENT_ID='argus'
export ARGUS_OIDC_CLIENT_SECRET='...'
export ARGUS_OWNER_EMAIL='owner@example.com'
# GitHub App.
export ARGUS_GITHUB_APP_ID='123456'
export ARGUS_GITHUB_APP_PRIVATE_KEY_FILE='/path/to/app.pem'
bin/argus-server
```

For a local trial, `ARGUS_OWNER_TOKEN` (at least 32 characters) replaces OIDC and `ARGUS_GITHUB_TOKEN` replaces the App.
Optional settings: `ARGUS_LISTEN`, `ARGUS_MODEL_IMPLEMENT`, `ARGUS_MODEL_REVIEW`, `ARGUS_TICK`, `ARGUS_LEASE`, `ARGUS_MAX_WALL_TIME`, `ARGUS_CI_GRACE`, `ARGUS_PUSH_SUBJECT`.

Connect a device. It needs git and a logged in `claude`.

1. Open the web app, go to Devices and add a device.
2. Run the shown `argus-runner enrol` command on the device.
3. Run `argus-runner run`.

Then add a repository and a work item in the web app.

## Development

[mise](https://mise.jdx.dev) is the only prerequisite.

```sh
mise install
mise run check
```
