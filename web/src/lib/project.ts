// The one place that names where releases of the runner come from.
// A fork changes this line and nothing else.
export const RELEASE_REPOSITORY = 'ostendorf-cloud/argus'

export const INSTALL_SCRIPT_URL = `https://github.com/${RELEASE_REPOSITORY}/releases/latest/download/install.sh`

/** Quotes a value for a POSIX shell. Plain words stay as they are. */
export function shellQuote(value: string): string {
  if (/^[A-Za-z0-9._@%+=:,/-]+$/.test(value)) return value
  return `'${value.replace(/'/g, `'\\''`)}'`
}

export interface EnrolCommands {
  /** Downloads the install script and enrols the device in one line. */
  install: string
  /** For a device that already has the runner. */
  manual: string
}

/** The two commands that enrol a device. A name adds --name to both. */
export function enrolCommands(server: string, token: string, name = ''): EnrolCommands {
  const trimmed = name.trim()
  const flags = `--server ${shellQuote(server)} --token ${shellQuote(token)}${
    trimmed === '' ? '' : ` --name ${shellQuote(trimmed)}`
  }`
  return {
    install: `curl -fsSL ${INSTALL_SCRIPT_URL} | sh -s -- ${flags}`,
    manual: `argus-runner enrol ${flags}`,
  }
}
