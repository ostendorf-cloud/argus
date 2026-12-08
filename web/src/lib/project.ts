// The one place that names where releases of the runner come from.
// A fork changes this line and nothing else.
export const RELEASE_REPOSITORY = 'ostendorf-cloud/argus'

export const INSTALL_SCRIPT_URL = `https://github.com/${RELEASE_REPOSITORY}/releases/latest/download/install.sh`

/**
 * Quotes a value for a POSIX shell. Plain words stay as they are. A word that starts with
 * `=` or `-` is quoted too: zsh expands `=word` to a command path.
 */
export function shellQuote(value: string): string {
  if (/^[A-Za-z0-9._@%+:,/][A-Za-z0-9._@%+=:,/-]*$/.test(value)) return value
  return `'${value.replace(/'/g, `'\\''`)}'`
}

export interface EnrolCommands {
  /** Downloads the install script and enrols the device in one line. */
  install: string
  /** For a device that already has the runner. */
  manual: string
}

/**
 * The two commands that enrol a device. A name adds --name to both. The token travels in
 * the environment of the one command, so it never shows in the process list. With force
 * both commands replace an enrolment that the machine already holds.
 */
export function enrolCommands(server: string, token: string, name = '', force = false): EnrolCommands {
  const trimmed = name.trim()
  const env = `ARGUS_ENROL_TOKEN=${shellQuote(token)}`
  const flags =
    `--server ${shellQuote(server)}${trimmed === '' ? '' : ` --name ${shellQuote(trimmed)}`}` +
    (force ? ' --force' : '')
  return {
    install: `curl -fsSL ${INSTALL_SCRIPT_URL} | ${env} sh -s -- ${flags}`,
    manual: `${env} argus-runner enrol ${flags}`,
  }
}
