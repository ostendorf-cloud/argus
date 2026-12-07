import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  DEFAULT_LOCALE,
  locale,
  LOCALE_KEY,
  locales,
  lp,
  preferredLocale,
  rememberLocale,
  setLocale,
  t,
  tn,
  type LocaleModule,
  type MessageKey,
} from './index'
import en from './locales/en'

const modules = import.meta.glob<{ default: LocaleModule }>('./locales/*.ts', { eager: true })
const all = Object.values(modules).map((module) => module.default)

const placeholders = (text: string): string[] => [...text.matchAll(/\{(\w+)\}/g)].map((m) => m[1] ?? '').sort()

function browserLanguages(tags: string[]): void {
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(tags)
}

beforeEach(() => {
  window.localStorage.clear()
  setLocale('en')
})

afterEach(() => {
  vi.restoreAllMocks()
  setLocale('en')
})

describe('catalogue', () => {
  it('has English and German, English first', () => {
    expect(locales.map((entry) => entry.code)).toEqual(['en', 'de'])
    expect(locales.map((entry) => entry.name)).toEqual(['English', 'Deutsch'])
  })

  // The type check already refuses a language with a missing key. This guards the
  // content the types cannot see: empty texts and placeholders that got lost.
  it.each(all.map((module) => [module.code, module] as const))(
    '%s has a text for every key, with the placeholders of the English one',
    (_code, module) => {
      for (const key of Object.keys(en.messages) as MessageKey[]) {
        expect(module.messages[key], key).toBeTruthy()
        expect(placeholders(module.messages[key]), key).toEqual(placeholders(en.messages[key]))
      }
      expect(Object.keys(module.messages).sort()).toEqual(Object.keys(en.messages).sort())
      expect(Object.keys(module.plurals).sort()).toEqual(Object.keys(en.plurals).sort())
      for (const forms of Object.values(module.plurals)) expect(forms.other).toBeTruthy()
    },
  )

  it('refuses an unknown key at compile time', () => {
    // @ts-expect-error a key that is not in the English file does not type check
    expect(t('nav.doesNotExist')).toBe('nav.doesNotExist')
    // @ts-expect-error neither does an unknown counted text
    expect(() => tn('nav.inbox', 2)).toBeDefined()
  })
})

describe('t and tn', () => {
  it('returns the text of the active language', () => {
    expect(t('nav.inbox')).toBe('Inbox')
    setLocale('de')
    expect(t('nav.inbox')).toBe('Posteingang')
    expect(t('nav.work')).toBe('Aufgaben')
    expect(t('nav.devices')).toBe('Geräte')
    expect(t('nav.usage')).toBe('Verbrauch')
    expect(t('nav.decisions')).toBe('Entscheidungen')
    expect(t('nav.settings')).toBe('Einstellungen')
  })

  it('fills in placeholders and leaves an unknown one alone', () => {
    expect(t('phase.runningStep', { step: 'review' })).toBe('Running review')
    expect(t('phase.runningStep')).toBe('Running {step}')
    setLocale('de')
    expect(t('device.nameTaken', { name: 'studio' })).toBe('Der Name „studio“ ist schon vergeben.')
  })

  it('picks the plural form by the rules of the language', () => {
    expect(tn('inbox.openCards', 1)).toBe('1 open card')
    expect(tn('inbox.openCards', 2)).toBe('2 open cards')
    expect(tn('inbox.openCards', 0)).toBe('0 open cards')
    setLocale('de')
    expect(tn('inbox.openCards', 1)).toBe('1 offene Karte')
    expect(tn('inbox.openCards', 4)).toBe('4 offene Karten')
  })

  it('formats the count for the language and takes more parameters', () => {
    expect(tn('usage.tokens', 150000)).toBe('150,000 tokens')
    expect(tn('usage.contextOver', 1, { limit: '150,000' })).toBe('1 is over the line of 150,000 tokens.')
    setLocale('de')
    expect(tn('usage.tokens', 150000)).toBe('150.000 Tokens')
  })
})

describe('active language', () => {
  it('sets the language of the document', () => {
    setLocale('de')
    expect(locale.value).toBe('de')
    expect(document.documentElement.lang).toBe('de')
  })

  it('falls back to English for a language it does not have', () => {
    setLocale('fr')
    expect(locale.value).toBe(DEFAULT_LOCALE)
    expect(document.documentElement.lang).toBe('en')
  })

  it('puts the language in front of an in-app path', () => {
    expect(lp('/work/42')).toBe('/en/work/42')
    setLocale('de')
    expect(lp('/inbox')).toBe('/de/inbox')
    expect(lp('settings')).toBe('/de/settings')
  })
})

describe('preferredLocale', () => {
  it('takes the stored choice first', () => {
    browserLanguages(['en-US'])
    rememberLocale('de')
    expect(window.localStorage.getItem(LOCALE_KEY)).toBe('de')
    expect(preferredLocale()).toBe('de')
  })

  it('takes the best match of the browser languages when nothing is stored', () => {
    browserLanguages(['fr-FR', 'de-AT', 'en'])
    expect(preferredLocale()).toBe('de')
    browserLanguages(['DE'])
    expect(preferredLocale()).toBe('de')
  })

  it('falls back to English', () => {
    browserLanguages(['fr-FR', 'ja'])
    expect(preferredLocale()).toBe('en')
    browserLanguages([])
    expect(preferredLocale()).toBe('en')
  })

  it('ignores a stored language it does not have and does not store one', () => {
    window.localStorage.setItem(LOCALE_KEY, 'xx')
    browserLanguages(['en'])
    expect(preferredLocale()).toBe('en')
    rememberLocale('yy')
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
    expect(() => rememberLocale('en')).not.toThrow()
    expect(preferredLocale()).toBe('de')
  })
})
