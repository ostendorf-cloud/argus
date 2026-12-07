// Internationalisation of the app, on vue-i18n.
//
// A locale is one file under ./locales, named by its full BCP 47 tag: en-US, de-DE.
// en-US is the schema. A file with all texts is typed against it, so a missing or
// misspelt key fails the type check. A regional file such as en-GB holds only what
// differs: vue-i18n falls back to the other locale of the same language, then to en-US.
// A new locale is one more file there. The glob below, the router and the language
// switch pick it up.
//
// The helpers t and tn below are thin wrappers that take only keys of the schema, so a
// key that does not exist fails the type check as well.
import { createI18n } from 'vue-i18n'
import { readPref, writePref } from '../lib/prefs'
import schema from './locales/en-US'

export type MessageSchema = typeof schema
/** A counted text. Its key starts with "count." and its message holds the plural forms. */
export type PluralKey = Extract<keyof MessageSchema, `count.${string}`>
export type MessageKey = Exclude<keyof MessageSchema, PluralKey>

export type Params = Record<string, string | number>

/** The locale of the schema, and the default when the server names none. */
export const DEFAULT_LOCALE = 'en-US'
export const LOCALE_KEY = 'argus.locale'

const files = import.meta.glob<Partial<MessageSchema>>('./locales/*.ts', {
  eager: true,
  import: 'default',
})

const messages: Record<string, Partial<MessageSchema>> = {}
for (const [path, content] of Object.entries(files)) {
  const tag = /([^/]+)\.ts$/.exec(path)?.[1]
  if (tag) messages[tag] = content
}

const language = (tag: string): string => tag.toLowerCase().split('-')[0] ?? ''
const tags = Object.keys(messages).sort((a, b) =>
  a === DEFAULT_LOCALE ? -1 : b === DEFAULT_LOCALE ? 1 : a.localeCompare(b),
)

/**
 * The name of a locale in its own language. The language alone is enough, "Deutsch",
 * unless two locales share it. Then the region is part of the name.
 */
function nativeName(tag: string): string {
  const shared = tags.filter((other) => language(other) === language(tag)).length > 1
  try {
    const names = new Intl.DisplayNames([tag], { type: 'language' })
    const name = names.of(shared ? tag : language(tag)) ?? tag
    return name.charAt(0).toLocaleUpperCase(tag) + name.slice(1)
  } catch {
    return tag
  }
}

/** Every locale the app has, the schema locale first, the others by tag. */
export const locales: { code: string; name: string }[] = tags.map((code) => ({ code, name: nativeName(code) }))

// A regional locale inherits from the other locales of its language, then from the schema.
const fallbackLocale: Record<string, string[]> = { default: [DEFAULT_LOCALE] }
for (const tag of tags) {
  fallbackLocale[tag] = [...tags.filter((other) => other !== tag && language(other) === language(tag)), DEFAULT_LOCALE]
}

// The index of the plural form: the forms of a message stand in the order of the plural
// categories of the language, as Intl lists them. English and German have "one | other".
const pluralSelectors = new Map<string, (count: number, forms: number) => number>()
function pluralRule(tag: string): (count: number, forms: number) => number {
  let rule = pluralSelectors.get(tag)
  if (!rule) {
    const rules = new Intl.PluralRules(tag)
    const categories = rules.resolvedOptions().pluralCategories
    rule = (count, forms) => Math.min(Math.max(categories.indexOf(rules.select(count)), 0), forms - 1)
    pluralSelectors.set(tag, rule)
  }
  return rule
}

export const i18n = createI18n({
  legacy: false,
  locale: DEFAULT_LOCALE,
  fallbackLocale,
  // The keys are flat, "nav.inbox", and a dot in a key is no path.
  flatJson: true,
  messages: messages as Record<string, Record<string, string>>,
  pluralRules: Object.fromEntries(tags.map((tag) => [tag, pluralRule(tag)])),
  missingWarn: false,
  fallbackWarn: false,
})

/** The active locale. Texts and formatters read it, so a change re-renders them. */
export const locale = i18n.global.locale

/** True for a tag exactly as the app writes it: "de-DE", not "de" or "de-de". */
export function isLocale(code: unknown): code is string {
  return typeof code === 'string' && Object.hasOwn(messages, code)
}

const TAG = /^[a-z]{2,3}(-[a-z0-9]{2,8})*$/

/** True for anything that reads like a locale tag, supported or not: "fr", "fr-FR", "de_de". */
export function looksLikeLocale(text: unknown): text is string {
  return typeof text === 'string' && TAG.test(text.replace(/_/g, '-').toLowerCase())
}

/**
 * The locale of the app for any spelling of a tag, or null when the language is not
 * there. "de-de", "DE_de" and "de-DE" are de-DE. A bare "de" and a region the app does
 * not have, such as "de-AT", go to the locale of that language.
 */
export function canonicalLocale(tag: unknown): string | null {
  if (!looksLikeLocale(tag)) return null
  const wanted = tag.replace(/_/g, '-').toLowerCase()
  return (
    tags.find((code) => code.toLowerCase() === wanted) ??
    tags.find((code) => language(code) === language(wanted)) ??
    null
  )
}

/** The text of a key in the active locale, with {name} placeholders filled in. */
export function t(key: MessageKey, params?: Params): string {
  return params ? i18n.global.t(key, params) : i18n.global.t(key)
}

/** A counted text. {count} is the number, formatted for the active locale. */
export function tn(key: PluralKey, count: number, params?: Params): string {
  const shown = new Intl.NumberFormat(locale.value).format(count)
  return i18n.global.t(key, { count: shown, ...params }, count)
}

/** Makes a locale the active one and tells the document. */
export function setLocale(code: string): void {
  locale.value = canonicalLocale(code) ?? defaultLocale
  if (typeof document !== 'undefined') document.documentElement.lang = locale.value
}

/** Keeps the choice of the owner for the next visit without a locale in the path. */
export function rememberLocale(code: string): void {
  if (isLocale(code)) writePref(LOCALE_KEY, code)
}

let defaultLocale = DEFAULT_LOCALE

/** The locale of last resort. It is en-US until the server names another one. */
export function getDefaultLocale(): string {
  return defaultLocale
}

/**
 * Takes the default the server configured. Only a tag exactly as the app writes it
 * counts. Anything else is refused, and the caller says so.
 */
export function setDefaultLocale(code: unknown): boolean {
  if (!isLocale(code)) return false
  defaultLocale = code
  return true
}

/**
 * The locale for a path that names none: the stored choice, else the best match of the
 * languages the browser asks for, else the default. An exact tag wins over a tag that
 * only shares the language. An old stored value such as "de" is mapped to its locale.
 */
export function preferredLocale(): string {
  const stored = canonicalLocale(readPref(LOCALE_KEY))
  if (stored) return stored
  const raw = typeof navigator === 'undefined' ? [] : (navigator.languages ?? [navigator.language])
  const wanted = raw.filter((tag): tag is string => typeof tag === 'string')
  for (const tag of wanted) {
    const exact = tags.find((code) => code.toLowerCase() === tag.replace(/_/g, '-').toLowerCase())
    if (exact) return exact
  }
  for (const tag of wanted) {
    const match = canonicalLocale(tag)
    if (match) return match
  }
  return defaultLocale
}

/** An in-app path with the active locale in front: "/work" becomes "/de-DE/work". */
export function lp(path: string): string {
  return `/${locale.value}${path.startsWith('/') ? path : `/${path}`}`
}
