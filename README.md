# Argus

Argus runs AI development work in parallel and calls its owner only when a decision is needed.

A scheduler written in code holds the state of all work in PostgreSQL.
Each pipeline step runs as one short agent session on a registered device.
The owner adds work, answers inbox cards and confirms releases.

## Status

Stage 1 is under construction. Nothing is released yet.

## Run it

Argus has two parts that deploy apart: the server and the web app.
The server answers `/api`, `/auth` and `/runner`. The web app is static files behind nginx.
The browser needs both behind one origin. The compose file and the chart below do that.

Build the server and the runner.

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
# GitHub App. The private key comes from a file ...
export ARGUS_GITHUB_APP_ID='123456'
export ARGUS_GITHUB_APP_PRIVATE_KEY_FILE='/path/to/app.pem'
# ... or as PEM text in ARGUS_GITHUB_APP_PRIVATE_KEY. Setting both is an error.
bin/argus-server
```

The server serves no web app. During development `pnpm dev` in `web/` serves it and proxies the three prefixes to `localhost:8080`.

For a local trial, `ARGUS_OWNER_TOKEN` (at least 32 characters) replaces OIDC and `ARGUS_GITHUB_TOKEN` replaces the App.
Optional settings: `ARGUS_LISTEN`, `ARGUS_MODEL_IMPLEMENT`, `ARGUS_MODEL_REVIEW`, `ARGUS_TICK`, `ARGUS_LEASE`, `ARGUS_MAX_WALL_TIME`, `ARGUS_CI_GRACE`, `ARGUS_PUSH_SUBJECT`.

### Local trial with compose

```sh
cp .env.example .env   # then fill in the token login and the GitHub access
docker compose up --build
```

The web app is at http://localhost:8080. Enrol the runner on the same machine with `--server http://localhost:8080`.
The web container is the only published one. It proxies `/api`, `/auth` and `/runner` to the server, because `ARGUS_API_UPSTREAM` is set.
With a GitHub App, compose takes the key as text in `ARGUS_GITHUB_APP_PRIVATE_KEY`, see `.env.example`.

### Kubernetes

Every push to `main` publishes two images, each as `:sha-<commit>` and `:main`:
`ghcr.io/ostendorf-cloud/argus-server` and `ghcr.io/ostendorf-cloud/argus-web`.
The chart in `charts/argus` runs the server as one replica and the web app as `web.replicas`.
Its Ingress routes `/api`, `/auth` and `/runner` to the server and everything else to the web app.
It needs an existing Secret, see `values.yaml` for its keys.

```sh
helm upgrade --install argus charts/argus \
  --set publicURL=https://argus.example \
  --set existingSecret=argus \
  --set imageTag=sha-<commit> \
  --set oidc.issuer=https://keycloak.example/realms/main \
  --set oidc.clientID=argus \
  --set oidc.ownerEmail=owner@example.com \
  --set github.appID=123456 \
  --set ingress.enabled=true \
  --set ingress.host=argus.example
```

The private key of the GitHub App is the key `ARGUS_GITHUB_APP_PRIVATE_KEY` of the Secret, as PEM text.
With `github.privateKeyFile` the server reads it from that path instead, for example a file the Vault agent injects.
Then set the injector annotations in `server.podAnnotations`.

The OIDC redirect URI is the public URL plus `/auth/callback`.
A new package on ghcr.io may be private. Then make it public or set `imagePullSecrets`.

### Devices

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
