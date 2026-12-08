#!/bin/sh
# Installs the Argus runner on a device: macOS or Linux, amd64 or arm64.
#
#   curl -fsSL https://github.com/<owner>/<repo>/releases/latest/download/install.sh |
#     ARGUS_ENROL_TOKEN=<token> sh -s -- --server <url> [--name <name>]
#   scripts/install.sh [options]
#
# The script never uses sudo. Every step that changes the machine has a flag to skip it,
# and --dry-run prints the steps instead of taking them. Run with --help for the options.
set -eu

# The enrolment token lives in a shell variable only. It is taken out of the environment
# first, so no installer, service or check that this script starts inherits it.
TOKEN="${ARGUS_ENROL_TOKEN:-}"
unset ARGUS_ENROL_TOKEN

REPO="${ARGUS_REPO:-ostendorf-cloud/argus}"
VERSION="${ARGUS_VERSION:-latest}"
# ARGUS_DOWNLOAD_BASE replaces the release URL, for a mirror or a test. The directory it
# names holds argus-runner_<os>_<arch> and checksums.txt.
DOWNLOAD_BASE="${ARGUS_DOWNLOAD_BASE:-}"
BIN_DIR="${ARGUS_BIN_DIR:-$HOME/.local/bin}"

# The official installers, from https://mise.jdx.dev/installing-mise.html and
# https://code.claude.com/docs/en/setup
MISE_INSTALLER="https://mise.run"
CLAUDE_INSTALLER="https://claude.ai/install.sh"

SERVER=""
NAME=""
SLOTS=""
BINARY=""
FORCE=0
DRY_RUN=0
SKIP_MISE=0
SKIP_CLAUDE=0
SKIP_DOWNLOAD=0
SKIP_ENROL=0
SKIP_SERVICE=0
TMP=""
# STAGED is the binary while it is being put into place. ENROLLED says that the device
# has an enrolment when the script ends.
STAGED=""
ENROLLED=0
# PROBLEM is set when a step failed that the script could go on from. The exit code says so.
PROBLEM=0

usage() {
  cat <<EOF
Installs the Argus runner for the current user.

The web app shows the two usual forms under Devices:

  curl -fsSL <release>/install.sh | ARGUS_ENROL_TOKEN=<token> sh -s -- --server <url> [--name <name>]
  ARGUS_ENROL_TOKEN=<token> argus-runner enrol --server <url> [--name <name>]

Options:
  --server <url>     URL of the Argus server. With a token it enrols this device.
  --token <token>    Enrolment token. Prefer ARGUS_ENROL_TOKEN as above: an argument shows
                     in the process list while the script runs.
  --name <name>      Device name. Default is the hostname.
  --slots <n>        Parallel sessions. Default is half the CPU cores.
  --bin-dir <dir>    Where argus-runner is installed. Default: $BIN_DIR
  --binary <file>    Install this argus-runner binary instead of downloading a release.
  --force            Enrol again although this device already holds an enrolment. Use it
                     after the owner revoked the device.
  --skip-mise        Do not install mise when it is missing.
  --skip-claude      Do not install Claude Code when it is missing.
  --skip-download    Do not install argus-runner. Use the one in the bin directory.
  --skip-enrol       Do not enrol, even with --server and a token.
  --skip-service     Do not install the autostart service after the enrolment.
  --dry-run          Print what would be done. Change nothing and download nothing.
  --help             Show this text.

Environment:
  ARGUS_ENROL_TOKEN    The enrolment token. Only the enrol step gets it.
  ARGUS_REPO           GitHub repository of the release. Default: ostendorf-cloud/argus
  ARGUS_VERSION        Release tag such as v1.2.3. Default: latest
  ARGUS_BIN_DIR        Same as --bin-dir.
  ARGUS_DOWNLOAD_BASE  URL of a directory with the release files, instead of GitHub.
                       Must be https. Plain http is accepted for localhost only.
  ARGUS_HOME           State directory of the runner, if not the default.
  ARGUS_CLAUDE_CONFIG_DIR
                       Absolute path of the Claude Code configuration directory of the
                       sessions, instead of "claude" in the state directory. The script
                       signs in to it when a terminal is there. The service gets it.
  ARGUS_SIGNING_KEY_FILE
                       Absolute path of an unencrypted OpenSSH private key the runner
                       signs commits with, instead of a key it creates.
  ARGUS_SIGNING_AGENT_SOCKET
                       Absolute path of an SSH agent socket that signs commits.
                       Not together with ARGUS_SIGNING_KEY_FILE.
  ARGUS_SIGNING_KEY    Public key of the agent to use, "ssh-ed25519 AAAA...". Needed
                       when the agent holds several keys. Only with the socket.
                       The service gets the three signing variables that are set.

Downloads use https only. The binary is checked against checksums.txt of the same
release. That proves the download is complete and unbroken. It does not prove who built
it: whoever can replace the binary of a release can replace its checksums too.
EOF
}

say() { printf '%s\n' "$*"; }
warn() { printf 'warning: %s\n' "$*" >&2; }
die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}
have() { command -v "$1" >/dev/null 2>&1; }

need_value() {
  [ "$#" -ge 2 ] || die "$1 needs a value"
}

parse_args() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --server) need_value "$@"; SERVER="$2"; shift 2 ;;
      --token) need_value "$@"; TOKEN="$2"; shift 2 ;;
      --name) need_value "$@"; NAME="$2"; shift 2 ;;
      --slots) need_value "$@"; SLOTS="$2"; shift 2 ;;
      --bin-dir) need_value "$@"; BIN_DIR="$2"; shift 2 ;;
      --binary) need_value "$@"; BINARY="$2"; shift 2 ;;
      --force) FORCE=1; shift ;;
      --skip-mise) SKIP_MISE=1; shift ;;
      --skip-claude) SKIP_CLAUDE=1; shift ;;
      --skip-download) SKIP_DOWNLOAD=1; shift ;;
      --skip-enrol) SKIP_ENROL=1; shift ;;
      --skip-service) SKIP_SERVICE=1; shift ;;
      --dry-run) DRY_RUN=1; shift ;;
      --help | -h) usage; exit 0 ;;
      *) die "unknown option $1, see --help" ;;
    esac
  done
}

detect_platform() {
  case "$(uname -s)" in
    Darwin) OS=darwin ;;
    Linux) OS=linux ;;
    *) die "unsupported system $(uname -s): the runner supports macOS and Linux" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) ARCH=amd64 ;;
    arm64 | aarch64) ARCH=arm64 ;;
    *) die "unsupported architecture $(uname -m): the runner supports amd64 and arm64" ;;
  esac
  # A shell under Rosetta reports x86_64 on Apple silicon. The machine wants arm64.
  if [ "$OS" = darwin ] && [ "$ARCH" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
    ARCH=arm64
  fi
  ASSET="argus-runner_${OS}_${ARCH}"
}

# check_download_base allows plain http for a server on this machine only.
check_download_base() {
  INSECURE_LOCAL=0
  case "$DOWNLOAD_BASE" in
    "" | https://*) ;;
    *@*) die "ARGUS_DOWNLOAD_BASE must not hold user information" ;;
    http://localhost | http://localhost/* | http://localhost:* | http://127.0.0.1 | http://127.0.0.1/* | http://127.0.0.1:*)
      INSECURE_LOCAL=1 ;;
    *) die "ARGUS_DOWNLOAD_BASE must be an https URL. Plain http is accepted for localhost and 127.0.0.1 only" ;;
  esac
}

# fetch downloads URL $1 into file $2 over https and fails when the download fails.
fetch() {
  if [ "$INSECURE_LOCAL" = 1 ] && [ "$3" = release ]; then
    curl -fsSL -o "$2" "$1"
  else
    curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 -o "$2" "$1"
  fi
}

# state_dir mirrors where argus-runner keeps its enrolment.
state_dir() {
  if [ -n "${ARGUS_HOME:-}" ]; then
    printf '%s\n' "$ARGUS_HOME"
  elif [ "$OS" = darwin ]; then
    printf '%s\n' "$HOME/Library/Application Support/argus"
  else
    printf '%s\n' "${XDG_CONFIG_HOME:-$HOME/.config}/argus"
  fi
}

check_git() {
  if have git; then
    say "git: found"
    return
  fi
  if [ "$OS" = darwin ]; then
    warn "git is missing. Install it with: xcode-select --install"
  else
    warn "git is missing. Install it with your package manager, for example: sudo apt-get install git or sudo dnf install git"
  fi
}

# run_installer downloads the installer $2 of tool $1 completely, then runs it with shell
# $3. A pipe into the shell would run a truncated download and hide a failed one.
run_installer() {
  have curl || die "curl is missing. Install curl and run this script again"
  say "$1: missing. Installing it with its official installer, $2"
  if ! fetch "$2" "$TMP/$1-installer" installer; then
    warn "the installer of $1 could not be downloaded from $2. Install $1 yourself: curl -fsSL $2 | $3"
    PROBLEM=1
    return
  fi
  if ! "$3" "$TMP/$1-installer"; then
    warn "the installer of $1 failed. Install $1 yourself: curl -fsSL $2 | $3"
    PROBLEM=1
  fi
}

install_mise() {
  if have mise || [ -x "$HOME/.local/bin/mise" ]; then
    say "mise: found"
  elif [ "$SKIP_MISE" = 1 ]; then
    say "mise: missing, skipped. Install it later with: curl -fsSL $MISE_INSTALLER | sh"
  elif [ "$DRY_RUN" = 1 ]; then
    say "would download $MISE_INSTALLER and run it with sh"
  else
    run_installer mise "$MISE_INSTALLER" sh
  fi
}

install_claude() {
  if have claude || [ -x "$HOME/.local/bin/claude" ]; then
    say "claude: found"
  elif [ "$SKIP_CLAUDE" = 1 ]; then
    say "claude: missing, skipped. Install it later with: curl -fsSL $CLAUDE_INSTALLER | bash"
  elif ! have bash; then
    warn "claude is missing and its installer needs bash. Install bash, then run: curl -fsSL $CLAUDE_INSTALLER | bash"
  elif [ "$DRY_RUN" = 1 ]; then
    say "would download $CLAUDE_INSTALLER and run it with bash"
  else
    run_installer claude "$CLAUDE_INSTALLER" bash
  fi
}

# The sandbox of Claude Code needs bubblewrap and socat on Linux. Installing them needs
# root, so the script only prints the command.
check_sandbox() {
  [ "$OS" = linux ] || return 0
  if have bwrap && have socat; then
    say "sandbox packages: found"
  elif have apt-get; then
    warn "the sandbox packages are missing. Install them with: sudo apt-get install bubblewrap socat"
  elif have dnf; then
    warn "the sandbox packages are missing. Install them with: sudo dnf install bubblewrap socat"
  else
    warn "the sandbox packages are missing. Install bubblewrap and socat with your package manager."
  fi
}

sha256_of() {
  if have sha256sum; then
    sha256sum "$1" | cut -d ' ' -f 1
  elif have shasum; then
    shasum -a 256 "$1" | cut -d ' ' -f 1
  else
    die "neither sha256sum nor shasum is installed, so the download cannot be verified"
  fi
}

download_url() {
  if [ -n "$DOWNLOAD_BASE" ]; then
    printf '%s/%s\n' "${DOWNLOAD_BASE%/}" "$1"
  elif [ "$VERSION" = latest ]; then
    printf 'https://github.com/%s/releases/latest/download/%s\n' "$REPO" "$1"
  else
    printf 'https://github.com/%s/releases/download/%s/%s\n' "$REPO" "$VERSION" "$1"
  fi
}

install_runner() {
  RUNNER="$BIN_DIR/argus-runner"
  if [ "$SKIP_DOWNLOAD" = 1 ]; then
    say "argus-runner: not installed by this run, expecting $RUNNER"
    return
  fi
  if [ -n "$BINARY" ]; then
    [ -f "$BINARY" ] || die "$BINARY does not exist"
    if [ "$DRY_RUN" = 1 ]; then
      say "would install $BINARY as $RUNNER"
      return
    fi
    source_file="$BINARY"
  else
    url="$(download_url "$ASSET")"
    sums_url="$(download_url checksums.txt)"
    if [ "$DRY_RUN" = 1 ]; then
      say "would download $url"
      say "would verify it against $sums_url"
      say "would install it as $RUNNER"
      return
    fi
    have curl || die "curl is missing. Install curl and run this script again"
    say "Downloading $url"
    fetch "$url" "$TMP/$ASSET" release || die "the download failed. Check ARGUS_REPO ($REPO) and ARGUS_VERSION ($VERSION): does that release have $ASSET?"
    fetch "$sums_url" "$TMP/checksums.txt" release || die "the release has no checksums.txt, so the download cannot be verified. Nothing was installed"
    want="$(awk -v name="$ASSET" '$2 == name || $2 == "*" name { print $1 }' "$TMP/checksums.txt")"
    [ -n "$want" ] || die "checksums.txt has no entry for $ASSET, so the download cannot be verified. Nothing was installed"
    got="$(sha256_of "$TMP/$ASSET")"
    [ "$want" = "$got" ] || die "checksum mismatch for $ASSET: expected $want, got $got. Nothing was installed"
    say "Checksum verified"
    source_file="$TMP/$ASSET"
  fi
  mkdir -p "$BIN_DIR"
  # A fresh file next to the target, then one rename: a running runner is replaced in one
  # step, and nothing that already lies in the directory is followed or overwritten.
  # The exit trap removes the staged file when a step below fails.
  STAGED="$(mktemp "$BIN_DIR/.argus-runner.XXXXXX")"
  cp "$source_file" "$STAGED"
  chmod 755 "$STAGED"
  mv -f "$STAGED" "$RUNNER"
  STAGED=""
  say "Installed $RUNNER"
}

check_path() {
  case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *) warn "$BIN_DIR is not on your PATH. Add it in your shell profile: export PATH=\"$BIN_DIR:\$PATH\"" ;;
  esac
}

# runner starts argus-runner with the directories on its PATH that the installers of mise
# and Claude Code use. A fresh shell does not have them yet.
runner() {
  PATH="$BIN_DIR:$HOME/.local/bin:$PATH" "$RUNNER" "$@"
}

# sign_in signs the sessions in to Claude Code. They use a configuration directory of their
# own, which needs its own login, and the login is interactive. With the script on a pipe
# (curl | sh) standard input is not a terminal, so the terminal of the user is used when
# there is one. Without any terminal the script only prints the command.
sign_in() {
  if [ "$DRY_RUN" = 1 ]; then
    say "would run: $RUNNER login, when the sessions have no login and a terminal is there"
    return
  fi
  [ -x "$RUNNER" ] || return 0
  runner login --check >/dev/null 2>&1 && return 0
  if [ -t 0 ]; then
    runner login || signin_failed
  elif [ -t 1 ] && (: </dev/tty) 2>/dev/null; then
    runner login </dev/tty || signin_failed
  else
    say "Sessions need a login of their own. Sign in with: argus-runner login"
  fi
}

signin_failed() {
  warn "the sign in did not finish. Run it again with: argus-runner login"
  PROBLEM=1
}

enrol() {
  if [ -z "$SERVER" ] && [ -z "$TOKEN" ]; then
    say "No --server and token given: the device is not enrolled. Get both from the web app under Devices and run this script again, or run: ARGUS_ENROL_TOKEN=<token> argus-runner enrol --server <url>"
    return
  fi
  if [ "$SKIP_ENROL" = 1 ]; then
    say "enrol: skipped"
    return
  fi
  [ -n "$SERVER" ] || die "a token needs --server <url>"
  [ -n "$TOKEN" ] || die "--server needs a token: set ARGUS_ENROL_TOKEN or pass --token"
  FORCE_TEXT=""
  [ "$FORCE" != 1 ] || FORCE_TEXT=" --force"
  if [ -f "$(state_dir)/config.json" ] && [ "$FORCE" != 1 ]; then
    say "enrol: this device is already enrolled in $(state_dir), kept. To enrol again run this script with --force, or: ARGUS_ENROL_TOKEN=<token> argus-runner enrol --server $SERVER --force"
  elif [ "$DRY_RUN" = 1 ]; then
    say "would run: ARGUS_ENROL_TOKEN=<hidden> $RUNNER enrol --server $SERVER${NAME:+ --name $NAME}${SLOTS:+ --slots $SLOTS}${FORCE_TEXT}"
  else
    set -- enrol --server "$SERVER"
    [ "$FORCE" != 1 ] || set -- "$@" --force
    [ -z "$NAME" ] || set -- "$@" --name "$NAME"
    [ -z "$SLOTS" ] || set -- "$@" --slots "$SLOTS"
    # The token goes through the environment of this one command only.
    ARGUS_ENROL_TOKEN="$TOKEN" PATH="$BIN_DIR:$HOME/.local/bin:$PATH" "$RUNNER" "$@"
  fi
  ENROLLED=1
  TOKEN=""
  # The login comes before the service: the service refuses to start without it.
  sign_in
  if [ "$SKIP_SERVICE" = 1 ]; then
    say "service: skipped. Start the runner with: argus-runner run"
  elif [ "$DRY_RUN" = 1 ]; then
    say "would run: $RUNNER service install"
  elif ! runner service install; then
    # The command has said why. It starts nothing while a required check fails.
    warn "the autostart service is not running. Fix what is listed above, then run: argus-runner service install"
    PROBLEM=1
  fi
}

run_doctor() {
  if [ "$DRY_RUN" = 1 ]; then
    say "would run: $RUNNER doctor"
    return
  fi
  if [ ! -x "$RUNNER" ]; then
    warn "$RUNNER does not exist, so the device was not checked"
    PROBLEM=1
    return
  fi
  say ""
  if runner doctor; then
    return
  fi
  PROBLEM=1
  say ""
  say "Something is missing, see the table. Fix it and check again with: argus-runner doctor"
}

# show_signing_key ends the output of an enrolled device with the key to register at
# GitHub. Until then GitHub shows the commits of the runner as unverified.
show_signing_key() {
  [ "$ENROLLED" = 1 ] || return 0
  if [ "$DRY_RUN" = 1 ]; then
    say "would run: $RUNNER signing-key"
  elif ! runner signing-key; then
    warn "the device has no signing key. Install OpenSSH, then run: argus-runner signing-key"
    PROBLEM=1
  fi
}

main() {
  parse_args "$@"
  detect_platform
  check_download_base
  if [ "$DRY_RUN" = 1 ]; then
    say "Dry run for $OS/$ARCH: nothing is changed."
  else
    TMP="$(mktemp -d)"
    trap 'rm -rf "$TMP"; [ -z "$STAGED" ] || rm -f "$STAGED"' EXIT
    trap 'exit 1' INT TERM
  fi
  check_git
  install_mise
  install_claude
  check_sandbox
  install_runner
  check_path
  enrol
  run_doctor
  show_signing_key
  if [ "$PROBLEM" = 1 ]; then
    say ""
    say "The installation is not complete. See the warnings above."
    exit 1
  fi
}

# main runs only when the whole script has arrived, so a broken download runs nothing.
main "$@"
