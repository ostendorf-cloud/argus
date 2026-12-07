# Argus

Argus runs AI development work in parallel and calls its owner only when a decision is needed.

A scheduler written in code holds the state of all work in PostgreSQL.
Each pipeline step runs as one short agent session on a registered device.
The owner adds work, answers inbox cards and confirms releases.

## Status

Stage 1 is under construction. Nothing is released yet.

## Run it

Argus has two parts that deploy apart: the API and the frontend.
The API is the binary `argus-server`. It answers `/api`, `/auth` and `/runner`.
The frontend is the web app in `web/`, static files behind nginx.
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
The services are `postgres`, `api` and `frontend`, built from this checkout.
Only `frontend` publishes a port. It proxies `/api`, `/auth` and `/runner` to `api`, because `ARGUS_API_UPSTREAM` is set.
With a GitHub App, compose takes the key as text in `ARGUS_GITHUB_APP_PRIVATE_KEY`, see `.env.example`.

### Kubernetes

Only a release publishes. Images and chart exist from the first release on, nothing is built from `main`.
A release `v1.2.3` publishes all three with the version `1.2.3`:

- API image: `ghcr.io/ostendorf-cloud/argus/api`
- frontend image: `ghcr.io/ostendorf-cloud/argus/frontend`
- chart, as an OCI artifact: `oci://ghcr.io/ostendorf-cloud/argus/charts/argus`

A stable release also moves the image tag `latest`.

The chart runs the API as one replica and the frontend as `frontend.replicas`.
Its Ingress routes `/api`, `/auth` and `/runner` to the API and everything else to the frontend.
A chart installs the images of its own version, so `--version` picks all three.
It needs an existing Secret, see `values.yaml` for its keys.

```sh
helm upgrade --install argus oci://ghcr.io/ostendorf-cloud/argus/charts/argus \
  --version 1.2.3 \
  --set publicURL=https://argus.example \
  --set existingSecret=argus \
  --set oidc.issuer=https://keycloak.example/realms/main \
  --set oidc.clientID=argus \
  --set oidc.ownerEmail=owner@example.com \
  --set github.appID=123456 \
  --set ingress.enabled=true \
  --set ingress.host=argus.example
```

The private key of the GitHub App is the key `ARGUS_GITHUB_APP_PRIVATE_KEY` of the Secret, as PEM text.
With `github.privateKeyFile` the API reads it from that path instead, for example a file the Vault agent injects.
Then set the injector annotations in `api.podAnnotations`.

The OIDC redirect URI is the public URL plus `/auth/callback`.
A new package on ghcr.io may be private. Then make it public, or set `imagePullSecrets` and log in with `helm registry login ghcr.io`.
To try a checkout instead of a release, install from `charts/argus` and set `imageTag` to a released version.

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
