import { describe, expect, it } from 'vitest'
import enUS from './locales/en-US'
import deDE from './locales/de-DE'

// The Go sources as text. The test only reads them, it never runs them.
const sources = import.meta.glob<string>('../../../internal/**/*.go', { eager: true, query: '?raw', import: 'default' })

const catalogue = new Set(Object.keys(enUS).filter((key) => key.startsWith('srv.')).map((key) => key.slice(4)))
const groups = new Set([...catalogue].map((key) => key.split('.')[0]))

/** Every message key the server code names in a call of NewMsg or msg. */
function serverKeys(): Map<string, string> {
  const found = new Map<string, string>()
  for (const [path, text] of Object.entries(sources)) {
    if (path.endsWith('_test.go')) continue
    for (const match of text.matchAll(/\b(?:NewMsg|msg)\(\s*"([A-Za-z][\w]*(?:\.[\w]+)+)"/g)) {
      found.set(match[1] ?? '', path)
    }
    // A key kept in a table or a constant: any string that starts with a group of the catalogue.
    for (const match of text.matchAll(/"([a-z]+\.[A-Za-z0-9_.]*[A-Za-z0-9_])"/g)) {
      const key = match[1] ?? ''
      if (groups.has(key.split('.')[0])) found.set(key, path)
    }
  }
  return found
}

describe('message keys of the server', () => {
  const keys = serverKeys()

  it('finds the keys in the Go sources', () => {
    expect(keys.size).toBeGreaterThan(100)
    expect(groups.has('card') && groups.has('audit') && groups.has('err')).toBe(true)
  })

  it('has a text in both locales for every key', () => {
    const missing = [...keys].filter(([key]) => !catalogue.has(key)).map(([key, path]) => `${key} (${path})`)
    expect(missing).toEqual([])
    const german = new Set(Object.keys(deDE))
    expect([...keys.keys()].filter((key) => !german.has(`srv.${key}`))).toEqual([])
  })
})
