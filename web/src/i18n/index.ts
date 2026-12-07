// Internationalisation of the app, without a package.
//
// A language is one file under ./locales. The English file defines the keys. Every other
// file is typed against it, so a missing or misspelt key fails the type check. A new
// language is one more file there: it is picked up by the glob below, by the router and
// by the language switch.
import { ref } from 'vue'
import { readPref, writePref } from '../lib/prefs'
import en from './locales/en'

export type MessageKey = keyof typeof en.messages
export type PluralKey = keyof typeof en.plurals

/** The forms of a counted text. "other" is the fallback every language has. */
export type PluralForms = { other: string } & Partial<Record<Intl.LDMLPluralRule, string>>

export interface LocaleModule {
  /** The tag in the URL and in <html lang>, for example "de". */
  code: string
  /** The name of the language in that language, for the switch. */
  name: string
  messages: Record<MessageKey, string>
  plurals: Record<PluralKey, PluralForms>
}

export type Params = Record<string, string | number>

export const DEFAULT_LOCALE = 'en'
export const LOCALE_KEY = 'argus.locale'

const modules = import.meta.glob<{ default: LocaleModule }>('./locales/*.ts', { eager: true })
const catalogue = new Map<string, LocaleModule>()
for (const module of Object.values(modules)) catalogue.set(module.default.code, module.default)

/** Every language the app has, English first, the others by code. */
export const locales: { code: string; name: string }[] = [...catalogue.values()]
  .map(({ code, name }) => ({ code, name }))
  .sort((a, b) =>
    a.code === DEFAULT_LOCALE ? -1 : b.code === DEFAULT_LOCALE ? 1 : a.code.localeCompare(b.code),
  )

/** The active language. Texts read it, so a change re-renders them. */
export const locale = ref(DEFAULT_LOCALE)

export function isLocale(code: unknown): code is string {
  return typeof code === 'string' && catalogue.has(code)
}

function current(): LocaleModule {
  return catalogue.get(locale.value) ?? en
}

function fill(text: string, params?: Params): string {
  if (!params) return text
  return text.replace(/\{(\w+)\}/g, (whole, name: string) =>
    name in params ? String(params[name]) : whole,
  )
}

/** The text of a key in the active language, with {name} placeholders filled in. */
export function t(key: MessageKey, params?: Params): string {
  return fill(current().messages[key] ?? en.messages[key] ?? key, params)
}

const pluralRules = new Map<string, Intl.PluralRules>()

/** A counted text. {count} is the number, formatted for the active language. */
export function tn(key: PluralKey, count: number, params?: Params): string {
  const code = locale.value
  let rules = pluralRules.get(code)
  if (!rules) {
    rules = new Intl.PluralRules(code)
    pluralRules.set(code, rules)
  }
  const forms: PluralForms = current().plurals[key] ?? en.plurals[key]
  const text = forms[rules.select(count)] ?? forms.other
  return fill(text, { count: new Intl.NumberFormat(code).format(count), ...params })
}

/** Makes a language the active one and tells the document. */
export function setLocale(code: string): void {
  locale.value = isLocale(code) ? code : DEFAULT_LOCALE
  if (typeof document !== 'undefined') document.documentElement.lang = locale.value
}

/** Keeps the choice of the owner for the next visit without a language in the path. */
export function rememberLocale(code: string): void {
  if (isLocale(code)) writePref(LOCALE_KEY, code)
}

/**
 * The language for a path that names none: the stored choice, else the best match of the
 * languages the browser asks for, else English.
 */
export function preferredLocale(): string {
  const stored = readPref(LOCALE_KEY)
  if (isLocale(stored)) return stored
  const wanted = typeof navigator === 'undefined' ? [] : (navigator.languages ?? [navigator.language])
  for (const tag of wanted) {
    if (typeof tag !== 'string') continue
    const lower = tag.toLowerCase()
    if (catalogue.has(lower)) return lower
    const primary = lower.split('-')[0] ?? ''
    if (catalogue.has(primary)) return primary
  }
  return DEFAULT_LOCALE
}

/** An in-app path with the active language in front: "/work" becomes "/de/work". */
export function lp(path: string): string {
  return `/${locale.value}${path.startsWith('/') ? path : `/${path}`}`
}
