// Texts the server sends as a key with parameters. The server stores the English text beside
// the key. The app renders the key in the active locale and shows the stored text when it
// cannot: a row from before the keys, or a key this version of the app does not know.
import type { Msg } from '../api/types'
import { DEFAULT_LOCALE, i18n, locale } from '../i18n'

const PREFIX = 'srv.'

/** A parameter of the server: text, a number, a message, or a list of those. */
type Param = unknown

function isMsg(value: unknown): value is Msg {
  return typeof value === 'object' && value !== null && typeof (value as Msg).key === 'string'
}

/** True when the app has a text for the key. The schema locale holds every key. */
function known(key: string): boolean {
  return i18n.global.te(PREFIX + key, DEFAULT_LOCALE)
}

/** A parameter as text, or null when it holds a message the app does not know. */
function paramText(value: Param): string | null {
  if (typeof value === 'string') return value
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  if (value === null || value === undefined) return ''
  if (isMsg(value)) return render(value)
  if (Array.isArray(value)) {
    const parts: string[] = []
    for (const item of value) {
      const text = paramText(item)
      if (text === null) return null
      parts.push(text)
    }
    return parts.join('\n')
  }
  return null
}

/**
 * The message in the active locale, or null when its key or the key of a message inside it
 * is unknown. A message with a number named count or slices holds plural forms.
 */
export function render(msg: Msg): string | null {
  if (!known(msg.key)) return null
  const named: Record<string, string | number> = {}
  let plural: number | undefined
  for (const [name, value] of Object.entries(msg.params ?? {})) {
    const text = paramText(value)
    if (text === null) return null
    named[name] = text
    if ((name === 'count' || name === 'slices') && typeof value === 'number') plural = value
  }
  // The locale is read here, so a change of language renders the text again.
  void locale.value
  return plural === undefined
    ? i18n.global.t(PREFIX + msg.key, named)
    : i18n.global.t(PREFIX + msg.key, { count: plural, ...named }, plural)
}

/** The text of a message of the server in the active locale, else the stored text. */
export function serverText(msg: Msg | null | undefined, fallback: string): string {
  if (!msg) return fallback
  return render(msg) ?? fallback
}

/** The name of an event of the timeline in the active locale, else the event as it is. */
export function eventLabel(event: string): string {
  const key = `event.${event.replace(':', '.')}`
  return known(key) ? i18n.global.t(PREFIX + key) : event
}
