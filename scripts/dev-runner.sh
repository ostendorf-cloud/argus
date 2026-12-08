#!/bin/sh
# Starts a runner for the local trial with `docker compose up`.
#
#   scripts/dev-runner.sh [device name]
#
# It logs in with ARGUS_OWNER_TOKEN from the .env file of the repository, creates an
# enrolment token, enrols into the throwaway state directory .argus-dev/ and runs the
# runner from source. A later start reuses the enrolment. To start over, delete .argus-dev/.
# When the sessions have no login yet and a terminal is there, it signs in first.
#
# ARGUS_DEV_SERVER names the server. Default: http://localhost:8080
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SERVER="${ARGUS_DEV_SERVER:-http://localhost:8080}"
NAME="${1:-dev}"
ARGUS_HOME="$ROOT/.argus-dev"
export ARGUS_HOME

die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

# owner_token prints the value of ARGUS_OWNER_TOKEN in .env, without quotes.
owner_token() {
  sed -n 's/^[[:space:]]*ARGUS_OWNER_TOKEN[[:space:]]*=[[:space:]]*//p' "$ROOT/.env" | tail -n 1 |
    sed -e 's/[[:space:]]*$//' -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'\$/\1/"
}

enrol() {
  command -v curl >/dev/null 2>&1 || die "curl is missing"
  [ -f "$ROOT/.env" ] || die "$ROOT/.env does not exist. Copy .env.example to .env and set ARGUS_OWNER_TOKEN"
  token="$(owner_token)"
  [ -n "$token" ] || die "ARGUS_OWNER_TOKEN is empty in $ROOT/.env"
  case "$token" in
    *\"* | *\\*) die "ARGUS_OWNER_TOKEN must not contain a double quote or a backslash" ;;
  esac

  # The cookie jar is the only place the session lands. It is removed on exit.
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  trap 'exit 1' INT TERM

  # The token goes to curl on standard input, so it shows in no process list.
  printf '{"token":"%s"}' "$token" |
    curl -fsS -o /dev/null -c "$tmp/cookies" -H 'Content-Type: application/json' -H 'X-Argus-CSRF: 1' \
      --data-binary @- "$SERVER/auth/token" ||
    die "login at $SERVER failed. Is the server up (docker compose up) and does ARGUS_OWNER_TOKEN in .env match it?"
  unset token

  answer="$(curl -fsS -b "$tmp/cookies" -X POST -H 'X-Argus-CSRF: 1' "$SERVER/api/v1/enrolment-tokens")" ||
    die "the server did not issue an enrolment token"
  enrol_token="$(printf '%s' "$answer" | sed -n 's/.*"token"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
  unset answer
  [ -n "$enrol_token" ] || die "the answer of the server holds no enrolment token"

  (cd "$ROOT" && ARGUS_ENROL_TOKEN="$enrol_token" go run ./cmd/argus-runner enrol --server "$SERVER" --name "$NAME")
  unset enrol_token
  rm -rf "$tmp"
  trap - EXIT INT TERM
}

command -v go >/dev/null 2>&1 || die "go is missing. Install the tools of the repository with: mise install"
if [ -f "$ARGUS_HOME/config.json" ]; then
  printf 'Using the enrolment in %s\n' "$ARGUS_HOME"
else
  enrol
fi
cd "$ROOT"
# Sessions use a configuration directory of their own, in .argus-dev/, and it needs its
# own login. The sign in is interactive.
if ! go run ./cmd/argus-runner login --check >/dev/null 2>&1; then
  if [ -t 0 ]; then
    go run ./cmd/argus-runner login || die "the sign in did not finish"
  else
    printf 'Sessions need a login of their own. Sign in with: ARGUS_HOME=%s go run ./cmd/argus-runner login\n' "$ARGUS_HOME" >&2
  fi
fi
exec go run ./cmd/argus-runner run
