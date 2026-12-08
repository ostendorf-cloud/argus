import { describe, expect, it } from 'vitest'
import { enrolCommands, INSTALL_SCRIPT_URL, RELEASE_REPOSITORY, shellQuote } from './project'

describe('enrolCommands', () => {
  it('builds both commands from the server and the token', () => {
    const commands = enrolCommands('https://argus.example.org', 'tok123')
    expect(commands.install).toBe(
      `curl -fsSL ${INSTALL_SCRIPT_URL} | ARGUS_ENROL_TOKEN=tok123 sh -s -- --server https://argus.example.org`,
    )
    expect(commands.manual).toBe('ARGUS_ENROL_TOKEN=tok123 argus-runner enrol --server https://argus.example.org')
  })

  it('keeps the token out of the arguments', () => {
    const commands = enrolCommands('https://argus.example.org', 'tok123', 'studio')
    expect(commands.install).not.toContain('--token')
    expect(commands.manual).not.toContain('--token')
  })

  it('adds --name to both commands when a name is given', () => {
    const commands = enrolCommands('https://argus.example.org', 'tok123', '  studio  ')
    expect(commands.install.endsWith('--server https://argus.example.org --name studio')).toBe(true)
    expect(commands.manual.endsWith('--server https://argus.example.org --name studio')).toBe(true)
  })

  it('quotes a name the shell would split or expand', () => {
    const commands = enrolCommands('https://argus.example.org', 'tok123', `Ada's mac; rm -rf $HOME`)
    expect(commands.manual).toBe(
      `ARGUS_ENROL_TOKEN=tok123 argus-runner enrol --server https://argus.example.org --name 'Ada'\\''s mac; rm -rf $HOME'`,
    )
  })

  it('adds --force to both commands when asked, after the name', () => {
    const commands = enrolCommands('https://argus.example.org', 'tok123', 'studio', true)
    expect(commands.install.endsWith('--server https://argus.example.org --name studio --force')).toBe(true)
    expect(commands.manual).toBe(
      'ARGUS_ENROL_TOKEN=tok123 argus-runner enrol --server https://argus.example.org --name studio --force',
    )
    expect(enrolCommands('https://argus.example.org', 'tok123').manual).not.toContain('--force')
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
    ['=ls', `'=ls'`],
    ['-rf', `'-rf'`],
    ['a=b', 'a=b'],
  ])('%s becomes %s', (value, quoted) => {
    expect(shellQuote(value)).toBe(quoted)
  })
})
