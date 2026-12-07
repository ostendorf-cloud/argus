import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { loadTheme, setTheme, theme, THEME_KEY } from './theme'

const root = document.documentElement

beforeEach(() => {
  window.localStorage.clear()
  root.removeAttribute('data-theme')
  theme.value = 'system'
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('theme', () => {
  it('follows the system when nothing is stored', () => {
    expect(loadTheme()).toBe('system')
    expect(root.hasAttribute('data-theme')).toBe(false)
  })

  it.each(['light', 'dark'] as const)('applies and stores the choice %s', (choice) => {
    setTheme(choice)
    expect(theme.value).toBe(choice)
    expect(root.getAttribute('data-theme')).toBe(choice)
    expect(window.localStorage.getItem(THEME_KEY)).toBe(choice)
  })

  it('reads a stored choice on load', () => {
    window.localStorage.setItem(THEME_KEY, 'dark')
    expect(loadTheme()).toBe('dark')
    expect(theme.value).toBe('dark')
    expect(root.getAttribute('data-theme')).toBe('dark')
  })

  it('goes back to the system and forgets the stored choice', () => {
    setTheme('dark')
    setTheme('system')
    expect(root.hasAttribute('data-theme')).toBe(false)
    expect(window.localStorage.getItem(THEME_KEY)).toBeNull()
  })

  it('ignores a stored value it does not know', () => {
    window.localStorage.setItem(THEME_KEY, 'sepia')
    expect(loadTheme()).toBe('system')
    expect(root.hasAttribute('data-theme')).toBe(false)
  })

  it('still applies the theme when the storage refuses to write', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError')
    })
    expect(() => setTheme('dark')).not.toThrow()
    expect(root.getAttribute('data-theme')).toBe('dark')
  })

  it('falls back to the system when the storage refuses to read', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError')
    })
    expect(loadTheme()).toBe('system')
  })
})
