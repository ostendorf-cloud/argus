import { describe, expect, it } from 'vitest'
import { enrolCommands, INSTALL_SCRIPT_URL, RELEASE_REPOSITORY, shellQuote } from './project'

describe('enrolCommands', () => {
  it('builds both commands from the server and the token', () => {
    const commands = enrolCommands('https://argus.example.org', 'tok123')
    expect(commands.install).toBe(
      `curl -fsSL ${INSTALL_SCRIPT_URL} | sh -s -- --server https://argus.example.org --token tok123`,
    )
    expect(commands.manual).toBe('argus-runner enrol --server https://argus.example.org --token tok123')
  })

  it('adds --name to both commands when a name is given', () => {
    const commands = enrolCommands('https://argus.example.org', 'tok123', '  studio  ')
    expect(commands.install.endsWith('--token tok123 --name studio')).toBe(true)
    expect(commands.manual.endsWith('--token tok123 --name studio')).toBe(true)
  })

  it('quotes a name the shell would split or expand', () => {
    const commands = enrolCommands('https://argus.example.org', 'tok123', `Ada's mac; rm -rf $HOME`)
    expect(commands.manual).toBe(
      `argus-runner enrol --server https://argus.example.org --token tok123 --name 'Ada'\\''s mac; rm -rf $HOME'`,
    )
  })

  it('takes the release repository from the one constant', () => {
    expect(INSTALL_SCRIPT_URL).toBe(
      `https://github.com/${RELEASE_REPOSITORY}/releases/latest/download/install.sh`,
    )
  })
})

describe('shellQuote', () => {
  it.each([
    ['studio', 'studio'],
    ['nuc-basement.2', 'nuc-basement.2'],
    ['https://argus.example.org:8443', 'https://argus.example.org:8443'],
    ['two words', `'two words'`],
    ['$(id)', `'$(id)'`],
    ['', `''`],
  ])('%s becomes %s', (value, quoted) => {
    expect(shellQuote(value)).toBe(quoted)
  })
})
