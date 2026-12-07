import { ref } from 'vue'
import { readPref, writePref } from './prefs'

export type ThemeChoice = 'system' | 'light' | 'dark'

export const THEME_KEY = 'argus.theme'

/** The choice of the owner. "system" follows prefers-color-scheme. */
export const theme = ref<ThemeChoice>('system')

function isChoice(value: unknown): value is ThemeChoice {
  return value === 'system' || value === 'light' || value === 'dark'
}

/**
 * Puts the choice on the root element. The style sheet reads data-theme, and an explicit
 * value wins over prefers-color-scheme. "system" removes the attribute.
 */
function apply(choice: ThemeChoice): void {
  const root = document.documentElement
  if (choice === 'system') root.removeAttribute('data-theme')
  else root.setAttribute('data-theme', choice)
}

/** Reads the stored choice and applies it. Called once before the app mounts. */
export function loadTheme(): ThemeChoice {
  const stored = readPref(THEME_KEY)
  theme.value = isChoice(stored) ? stored : 'system'
  apply(theme.value)
  return theme.value
}

export function setTheme(choice: ThemeChoice): void {
  theme.value = choice
  apply(choice)
  writePref(THEME_KEY, choice === 'system' ? null : choice)
}
