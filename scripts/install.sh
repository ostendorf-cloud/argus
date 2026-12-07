#!/bin/sh
# Installs the Argus runner on a device: macOS or Linux, amd64 or arm64.
#
#   curl -fsSL https://github.com/<owner>/<repo>/releases/latest/download/install.sh | sh -s -- [options]
#   scripts/install.sh [options]
#
# The script never uses sudo. Every step that changes the machine has a flag to skip it,
# and --dry-run prints the steps instead of taking them. Run with --help for the options.
set -eu

REPO="${ARGUS_REPO:-ostendorf-cloud/argus}"
VERSION="${ARGUS_VERSION:-latest}"
# ARGUS_DOWNLOAD_BASE replaces the release URL, for a mirror or a test. The directory it
# names holds argus-runner_<os>_<arch> and checksums.txt.
DOWNLOAD_BASE="${ARGUS_DOWNLOAD_BASE:-}"
BIN_DIR="${ARGUS_BIN_DIR:-$HOME/.local/bin}"
# The enrolment token. The environment keeps it out of the process list.
TOKEN="${ARGUS_ENROL_TOKEN:-}"

# The official installers, from https://mise.jdx.dev/installing-mise.html and
# https://code.claude.com/docs/en/setup
MISE_INSTALLER="https://mise.run"
CLAUDE_INSTALLER="https://claude.ai/install.sh"

SERVER=""
NAME=""
SLOTS=""
BINARY=""
DRY_RUN=0
SKIP_MISE=0
SKIP_CLAUDE=0
SKIP_DOWNLOAD=0
SKIP_ENROL=0
SKIP_SERVICE=0
TMP=""

usage() {
  cat <<EOF
Installs the Argus runner for the current user.

Options:
  --server <url>     URL of the Argus server. With a token it enrols this device.
  --token <token>    Enrolment token from the web app. Safer: set ARGUS_ENROL_TOKEN instead,
                     because an argument shows in the process list while the script runs.
  --name <name>      Device name. Default is the hostname.
  --slots <n>        Parallel sessions. Default is half the CPU cores.
  --bin-dir <dir>    Where argus-runner is installed. Default: $BIN_DIR
  --binary <file>    Install this argus-runner binary instead of downloading a release.
  --skip-mise        Do not install mise when it is missing.
  --skip-claude      Do not install Claude Code when it is missing.
  --skip-download    Do not install argus-runner. Use the one in the bin directory.
  --skip-enrol       Do not enrol, even with --server and a token.
  --skip-service     Do not install the autostart service after the enrolment.
  --dry-run          Print what would be done. Change nothing and download nothing.
  --help             Show this text.

Environment:
  ARGUS_REPO           GitHub repository of the release. Default: ostendorf-cloud/argus
  ARGUS_VERSION        Release tag such as v1.2.3. Default: latest
  ARGUS_BIN_DIR        Same as --bin-dir.
  ARGUS_ENROL_TOKEN    Same as --token.
  ARGUS_DOWNLOAD_BASE  URL of a directory with the release files, instead of GitHub.
  ARGUS_HOME           State directory of the runner, if not the default.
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
  ASSET="argus-runner_${OS}_${ARCH}"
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

install_mise() {
  if have mise || [ -x "$HOME/.local/bin/mise" ]; then
    say "mise: found"
  elif [ "$SKIP_MISE" = 1 ]; then
    say "mise: missing, skipped. Install it later with: curl -fsSL $MISE_INSTALLER | sh"
  elif [ "$DRY_RUN" = 1 ]; then
    say "would run: curl -fsSL $MISE_INSTALLER | sh"
  else
    say "mise: missing. Installing it with its official installer, $MISE_INSTALLER"
    curl -fsSL "$MISE_INSTALLER" | sh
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
    say "would run: curl -fsSL $CLAUDE_INSTALLER | bash"
  else
    say "claude: missing. Installing Claude Code with its official installer, $CLAUDE_INSTALLER"
    curl -fsSL "$CLAUDE_INSTALLER" | bash
    say "Log in once with: claude auth login"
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
    curl -fsSL -o "$TMP/$ASSET" "$url" || die "the download failed. Check ARGUS_REPO ($REPO) and ARGUS_VERSION ($VERSION): does that release have $ASSET?"
    curl -fsSL -o "$TMP/checksums.txt" "$sums_url" || die "the release has no checksums.txt, so the download cannot be verified"
    want="$(awk -v name="$ASSET" '$2 == name || $2 == "*" name { print $1 }' "$TMP/checksums.txt")"
    [ -n "$want" ] || die "checksums.txt has no entry for $ASSET"
    got="$(sha256_of "$TMP/$ASSET")"
    [ "$want" = "$got" ] || die "checksum mismatch for $ASSET: expected $want, got $got. Nothing was installed"
    say "Checksum verified"
    source_file="$TMP/$ASSET"
  fi
  mkdir -p "$BIN_DIR"
  # Copy next to the target first, so a running runner is replaced in one step.
  cp "$source_file" "$RUNNER.new"
  chmod 755 "$RUNNER.new"
  mv "$RUNNER.new" "$RUNNER"
  say "Installed $RUNNER"
}

check_path() {
  case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *) warn "$BIN_DIR is not on your PATH. Add it in your shell profile: export PATH=\"$BIN_DIR:\$PATH\"" ;;
  esac
}

enrol() {
  if [ -z "$SERVER" ] && [ -z "$TOKEN" ]; then
    say "No --server and token given: the device is not enrolled. Get both from the web app under Devices and run this script again, or run: argus-runner enrol --server <url> --token <token>"
    return
  fi
  if [ "$SKIP_ENROL" = 1 ]; then
    say "enrol: skipped"
    return
  fi
  [ -n "$SERVER" ] || die "a token needs --server <url>"
  [ -n "$TOKEN" ] || die "--server needs a token: pass --token or set ARGUS_ENROL_TOKEN"
  if [ -f "$(state_dir)/config.json" ]; then
    say "enrol: this device is already enrolled in $(state_dir), kept. To enrol again run: argus-runner enrol --force --server <url> --token <token>"
  elif [ "$DRY_RUN" = 1 ]; then
    say "would run: ARGUS_ENROL_TOKEN=<hidden> $RUNNER enrol --server $SERVER${NAME:+ --name $NAME}${SLOTS:+ --slots $SLOTS}"
  else
    set -- enrol --server "$SERVER"
    [ -z "$NAME" ] || set -- "$@" --name "$NAME"
    [ -z "$SLOTS" ] || set -- "$@" --slots "$SLOTS"
    # The token goes through the environment of this one command only.
    ARGUS_ENROL_TOKEN="$TOKEN" "$RUNNER" "$@"
  fi
  if [ "$SKIP_SERVICE" = 1 ]; then
    say "service: skipped. Start the runner with: argus-runner run"
  elif [ "$DRY_RUN" = 1 ]; then
    say "would run: $RUNNER service install"
  else
    "$RUNNER" service install
  fi
}

run_doctor() {
  if [ "$DRY_RUN" = 1 ]; then
    say "would run: $RUNNER doctor"
    return
  fi
  if [ ! -x "$RUNNER" ]; then
    warn "$RUNNER does not exist, so the device was not checked"
    return
  fi
  say ""
  # mise and claude install into ~/.local/bin, which a fresh shell may not have on PATH yet.
  if PATH="$BIN_DIR:$HOME/.local/bin:$PATH" "$RUNNER" doctor; then
    return
  fi
  say ""
  say "Something is missing, see the table. Fix it and check again with: argus-runner doctor"
}

main() {
  parse_args "$@"
  detect_platform
  if [ "$DRY_RUN" = 1 ]; then
    say "Dry run for $OS/$ARCH: nothing is changed."
  else
    TMP="$(mktemp -d)"
    trap 'rm -rf "$TMP"' EXIT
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
}

# main runs only when the whole script has arrived, so a broken download runs nothing.
main "$@"
