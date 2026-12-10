import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  canonicalLocale,
  DEFAULT_LOCALE,
  getDefaultLocale,
  i18n,
  isLocale,
  locale,
  LOCALE_KEY,
  locales,
  looksLikeLocale,
  lp,
  preferredLocale,
  rememberLocale,
  setDefaultLocale,
  setLocale,
  t,
  tn,
  type MessageSchema,
} from './index'

// The texts as written, before the build compiles them: "?raw" gives the source.
const sources = import.meta.glob<string>('./locales/*.ts', { eager: true, query: '?raw', import: 'default' })

/** key and text of every entry of a locale file, read from its source. */
function entries(source: string): [string, string][] {
  const result: [string, string][] = []
  const pattern = /^\s*'([\w.]+)':\s*(?:\n\s*)?(['"`])((?:\\.|(?!\2).)*)\2,?\s*$/gm
  for (const match of source.matchAll(pattern)) result.push([match[1] ?? '', match[3] ?? ''])
  return result
}

const tagOf = (path: string): string => /([^/]+)\.ts$/.exec(path)?.[1] ?? path
const files = Object.entries(sources).map(([path, source]) => ({ tag: tagOf(path), entries: entries(source) }))
const schemaFile = files.find((file) => file.tag === 'en-US')
const schemaKeys = (schemaFile?.entries ?? []).map(([key]) => key).sort()

const placeholders = (text: string): string[] => [...text.matchAll(/\{(\w+)\}/g)].map((m) => m[1] ?? '').sort()

function browserLanguages(tags: string[]): void {
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(tags)
}

beforeEach(() => {
  window.localStorage.clear()
  setDefaultLocale(DEFAULT_LOCALE)
  setLocale('en-US')
})

const fallbackChain = i18n.global.fallbackLocale.value

afterEach(() => {
  vi.restoreAllMocks()
  for (const tag of ['en-GB', 'de-CH']) i18n.global.setLocaleMessage(tag, {})
  i18n.global.fallbackLocale.value = fallbackChain
  setDefaultLocale(DEFAULT_LOCALE)
  setLocale('en-US')
})

describe('catalogue', () => {
  it('has en-US and de-DE under their full tags, the schema locale first', () => {
    expect(locales.map((entry) => entry.code)).toEqual(['en-US', 'de-DE'])
    expect(locales.map((entry) => entry.name)).toEqual(['English', 'Deutsch'])
    expect(isLocale('de-DE')).toBe(true)
    expect(isLocale('de')).toBe(false)
    expect(isLocale('de-de')).toBe(false)
  })

  it('reads the source of every locale file', () => {
    expect(files.map((file) => file.tag).sort()).toEqual(['de-DE', 'en-US'])
    expect(schemaKeys.length).toBeGreaterThan(300)
  })

  // The type check already refuses a complete locale with a missing key. This guards
  // what the types cannot see: empty texts, lost placeholders, lost plural forms.
  it.each(files.map((file) => [file.tag, file] as const))(
    '%s has a text for every key, with the placeholders and plural forms of the schema',
    (_tag, file) => {
      const schema = new Map(schemaFile?.entries)
      expect(file.entries.map(([key]) => key).sort()).toEqual(schemaKeys)
      for (const [key, text] of file.entries) {
        expect(text.trim(), key).not.toBe('')
        expect([...new Set(placeholders(text))], key).toEqual([...new Set(placeholders(schema.get(key) ?? ''))])
        // Three texts of the server hold plural forms, see lib/servertext.ts.
        const counted =
          key.startsWith('count.') ||
          key === 'srv.card.planRound' ||
          key === 'srv.card.signature' ||
          key === 'srv.card.learningProposals'
        expect(text.split(' | ').length, key).toBe(counted ? 2 : 1)
      }
    },
  )

  it('uses no syntax of vue-i18n by accident', () => {
    for (const file of files) {
      for (const [key, text] of file.entries) {
        // "@" starts a linked message, and "|" outside " | " would be a broken plural.
        expect(text.includes('@'), `${file.tag} ${key}`).toBe(false)
        expect(text.replaceAll(' | ', '').includes('|'), `${file.tag} ${key}`).toBe(false)
      }
    }
  })

  it('refuses an unknown key at compile time', () => {
    // @ts-expect-error a key that is not in the schema does not type check
    expect(t('nav.doesNotExist')).toBe('nav.doesNotExist')
    // @ts-expect-error a plain text is no counted text
    expect(() => tn('nav.inbox', 2)).toBeDefined()
    // @ts-expect-error and a counted text is no plain text
    expect(() => t('count.runs')).toBeDefined()
  })

  it('refuses a complete locale with a missing or an unknown key at compile time', () => {
    const complete: MessageSchema = { ...(Object.fromEntries(schemaFile?.entries ?? []) as MessageSchema) }
    // @ts-expect-error one key alone is not a complete locale
    const missing: MessageSchema = { 'nav.inbox': 'Posteingang' }
    // @ts-expect-error a key the schema does not have is refused as well
    const unknown = { ...complete, 'nav.nowhere': 'x' } satisfies MessageSchema
    expect(Object.keys(missing)).toHaveLength(1)
    expect(Object.keys(unknown).length).toBe(schemaKeys.length + 1)
  })
})

describe('the word "agent"', () => {
  // The glossary of the owner: the runner is the Argus service on a device, a session is
  // one run of the AI CLI, and an agent is only a subagent inside a session. Argus starts
  // no agents, so no text of the app should name one.
  //
  // A key goes on this list only when its text really means a subagent inside a session.
  // The list is empty: no text does.
  //
  // The file AGENTS.md and the folder .agents/skills have these names in every repository. A
  // name is not the concept, so the two names are left out of the check.
  const allowed: string[] = []
  const fileNames = /AGENTS\.md|\.agents\/skills/g

  it.each(files.map((file) => [file.tag, file] as const))('%s names no agent', (_tag, file) => {
    const offenders = file.entries
      .filter(([key, text]) => /agent/i.test(text.replace(fileNames, '')) && !allowed.includes(key))
      .map(([key, text]) => `${key}: ${text}`)
    expect(offenders).toEqual([])
  })

  it('finds the word when it is there', () => {
    expect(/agent/i.test('Der Agent fragt')).toBe(true)
    expect(/agent/i.test('subagents')).toBe(true)
  })
})

describe('t and tn', () => {
  it('returns the text of the active locale', () => {
    expect(t('nav.inbox')).toBe('Inbox')
    setLocale('de-DE')
    expect(t('nav.inbox')).toBe('Posteingang')
    expect(t('nav.work')).toBe('Aufgaben')
    expect(t('nav.devices')).toBe('Geräte')
    expect(t('nav.usage')).toBe('Verbrauch')
    expect(t('nav.decisions')).toBe('Entscheidungen')
    expect(t('nav.settings')).toBe('Einstellungen')
  })

  it('fills in placeholders', () => {
    expect(t('phase.runningStep', { step: 'review' })).toBe('Running review')
    setLocale('de-DE')
    expect(t('device.nameTaken', { name: 'studio' })).toBe('Der Name „studio“ ist schon vergeben.')
  })

  it('does not treat a value as markup or as message syntax', () => {
    expect(t('device.nameTaken', { name: '<b>{x} | @y</b>' })).toBe('The name "<b>{x} | @y</b>" is already taken.')
  })

  it('picks the plural form by the rules of the locale', () => {
    expect(tn('count.openCards', 1)).toBe('1 open card')
    expect(tn('count.openCards', 2)).toBe('2 open cards')
    expect(tn('count.openCards', 0)).toBe('0 open cards')
    setLocale('de-DE')
    expect(tn('count.openCards', 1)).toBe('1 offene Karte')
    expect(tn('count.openCards', 4)).toBe('4 offene Karten')
    expect(tn('count.openCards', 0)).toBe('0 offene Karten')
  })

  it('formats the count for the locale and takes more parameters', () => {
    expect(tn('count.tokens', 150000)).toBe('150,000 tokens')
    expect(tn('count.contextOver', 1, { limit: '150,000' })).toBe('1 is over the line of 150,000 tokens.')
    setLocale('de-DE')
    expect(tn('count.tokens', 150000)).toBe('150.000 Tokens')
  })
})

describe('regional locales', () => {
  it('lets a regional locale override one text and inherit the rest from its language', () => {
    // What one more file "de-CH.ts" with a single key would do.
    i18n.global.setLocaleMessage('de-CH', { 'action.close': 'Zumachen' })
    i18n.global.fallbackLocale.value = { 'de-CH': ['de-DE', 'en-US'], default: ['en-US'] }
    locale.value = 'de-CH'
    expect(t('action.close')).toBe('Zumachen')
    expect(t('nav.inbox')).toBe('Posteingang')
    expect(tn('count.openCards', 2)).toBe('2 offene Karten')
  })

  it('gives every locale the others of its language as fallback, then the schema', () => {
    const chain = i18n.global.fallbackLocale.value as Record<string, string[]>
    expect(chain['de-DE']).toEqual(['en-US'])
    expect(chain['en-US']).toEqual(['en-US'])
    expect(chain.default).toEqual(['en-US'])
  })
})

describe('tags', () => {
  it.each([
    ['de-DE', 'de-DE'],
    ['de-de', 'de-DE'],
    ['DE-de', 'de-DE'],
    ['de_DE', 'de-DE'],
    ['de', 'de-DE'],
    ['de-AT', 'de-DE'],
    ['de-Latn-AT', 'de-DE'],
    ['en', 'en-US'],
    ['en-GB', 'en-US'],
    ['EN_us', 'en-US'],
  ])('%s is the locale %s', (tag, expected) => {
    expect(canonicalLocale(tag)).toBe(expected)
  })

  it.each(['fr', 'fr-FR', 'inbox', 'work', '', 'd', 'de-', '../de', 'de-DE/x', null, 42])(
    '%s is no locale of the app',
    (tag) => {
      expect(canonicalLocale(tag)).toBeNull()
    },
  )

  it('tells a tag of an unsupported language from a page name', () => {
    expect(looksLikeLocale('fr')).toBe(true)
    expect(looksLikeLocale('fr-FR')).toBe(true)
    expect(looksLikeLocale('pt_BR')).toBe(true)
    for (const page of ['inbox', 'work', 'repositories', 'devices', 'usage', 'decisions', 'settings', 'login']) {
      expect(looksLikeLocale(page), page).toBe(false)
    }
  })
})

describe('active locale', () => {
  it('sets the language of the document to the full tag', () => {
    setLocale('de-DE')
    expect(locale.value).toBe('de-DE')
    expect(document.documentElement.lang).toBe('de-DE')
  })

  it('takes any spelling and an old value without a region', () => {
    setLocale('de')
    expect(locale.value).toBe('de-DE')
    setLocale('EN_us')
    expect(locale.value).toBe('en-US')
  })

  it('falls back to the default for a language it does not have', () => {
    setLocale('fr-FR')
    expect(locale.value).toBe('en-US')
    setDefaultLocale('de-DE')
    setLocale('fr-FR')
    expect(locale.value).toBe('de-DE')
  })

  it('puts the locale in front of an in-app path', () => {
    expect(lp('/work/42')).toBe('/en-US/work/42')
    setLocale('de-DE')
    expect(lp('/inbox')).toBe('/de-DE/inbox')
    expect(lp('settings')).toBe('/de-DE/settings')
  })
})

describe('default locale', () => {
  it('is en-US until another one is set', () => {
    expect(getDefaultLocale()).toBe('en-US')
    expect(setDefaultLocale('de-DE')).toBe(true)
    expect(getDefaultLocale()).toBe('de-DE')
  })

  it.each(['de', 'de-de', 'fr-FR', '', null, undefined, 7, { tag: 'de-DE' }])('refuses %s', (value) => {
    expect(setDefaultLocale(value)).toBe(false)
    expect(getDefaultLocale()).toBe('en-US')
  })
})

describe('preferredLocale', () => {
  it('takes the stored choice first', () => {
    browserLanguages(['en-US'])
    setDefaultLocale('en-US')
    rememberLocale('de-DE')
    expect(window.localStorage.getItem(LOCALE_KEY)).toBe('de-DE')
    expect(preferredLocale()).toBe('de-DE')
  })

  it('maps an old stored value without a region', () => {
    browserLanguages(['en-US'])
    window.localStorage.setItem(LOCALE_KEY, 'de')
    expect(preferredLocale()).toBe('de-DE')
    window.localStorage.setItem(LOCALE_KEY, 'en')
    expect(preferredLocale()).toBe('en-US')
  })

  it('takes the browser languages when nothing is stored, an exact tag before a shared language', () => {
    browserLanguages(['fr-FR', 'de-AT', 'en-US'])
    expect(preferredLocale()).toBe('en-US')
    browserLanguages(['fr-FR', 'de-AT', 'en-GB'])
    expect(preferredLocale()).toBe('de-DE')
    browserLanguages(['DE'])
    expect(preferredLocale()).toBe('de-DE')
  })

  it('takes the default of the server last', () => {
    browserLanguages(['fr-FR', 'ja'])
    expect(preferredLocale()).toBe('en-US')
    setDefaultLocale('de-DE')
    expect(preferredLocale()).toBe('de-DE')
    browserLanguages([])
    expect(preferredLocale()).toBe('de-DE')
  })

  it('prefers the browser over the default and the store over the browser', () => {
    setDefaultLocale('de-DE')
    browserLanguages(['en-GB'])
    expect(preferredLocale()).toBe('en-US')
    rememberLocale('de-DE')
    expect(preferredLocale()).toBe('de-DE')
  })

  it('ignores a stored language it does not have and does not store one', () => {
    window.localStorage.setItem(LOCALE_KEY, 'xx')
    browserLanguages(['en'])
    expect(preferredLocale()).toBe('en-US')
    rememberLocale('yy')
    rememberLocale('de')
    expect(window.localStorage.getItem(LOCALE_KEY)).toBe('xx')
  })

  it('works when the storage throws', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError')
    })
    browserLanguages(['de-DE'])
    expect(() => rememberLocale('en-US')).not.toThrow()
    expect(preferredLocale()).toBe('de-DE')
  })
})
