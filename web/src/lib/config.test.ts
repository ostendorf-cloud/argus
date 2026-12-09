import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DEFAULT_LOCALE, getDefaultLocale, setDefaultLocale } from '../i18n'
import { stubFetch } from '../test/fetch'
import { CONFIG_TIMEOUT_MS, loadPublicConfig, serverFeatures } from './config'

let warn: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  setDefaultLocale(DEFAULT_LOCALE)
  warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setDefaultLocale(DEFAULT_LOCALE)
})

describe('loadPublicConfig', () => {
  it('asks the public route once, without a CSRF header, and takes the default locale', async () => {
    const { requests } = stubFetch(() => ({ body: { default_locale: 'de-DE' } }))
    await loadPublicConfig()
    expect(requests).toHaveLength(1)
    expect(requests[0]?.url).toBe('/api/v1/config')
    expect(requests[0]?.method).toBe('GET')
    expect(requests[0]?.headers).not.toHaveProperty('X-Argus-CSRF')
    expect(getDefaultLocale()).toBe('de-DE')
    expect(warn).not.toHaveBeenCalled()
  })

  it('takes the webhook switch from the server and keeps it off otherwise', async () => {
    stubFetch(() => ({ body: { default_locale: 'en-US', webhooks: true } }))
    await loadPublicConfig()
    expect(serverFeatures.webhooks).toBe(true)
    stubFetch(() => ({ body: { default_locale: 'en-US' } }))
    await loadPublicConfig()
    expect(serverFeatures.webhooks).toBe(false)
    stubFetch(() => ({ status: 500 }))
    await loadPublicConfig()
    expect(serverFeatures.webhooks).toBe(false)
  })

  it('keeps en-US when the server names it', async () => {
    stubFetch(() => ({ body: { default_locale: 'en-US' } }))
    await loadPublicConfig()
    expect(getDefaultLocale()).toBe('en-US')
    expect(warn).not.toHaveBeenCalled()
  })

  it.each([
    ['a locale the app does not have', { default_locale: 'fr-FR' }],
    ['a bare language', { default_locale: 'de' }],
    ['another spelling', { default_locale: 'de-de' }],
    ['no locale', {}],
    ['a locale that is no text', { default_locale: 42 }],
    ['an empty locale', { default_locale: '' }],
    ['a list', ['de-DE']],
    ['null', null],
  ])('uses en-US and warns once when the server sends %s', async (_name, body) => {
    // A default from an earlier load must not survive a bad answer.
    setDefaultLocale('de-DE')
    stubFetch(() => ({ text: JSON.stringify(body) }))
    await loadPublicConfig()
    expect(getDefaultLocale()).toBe('en-US')
    expect(warn).toHaveBeenCalledTimes(1)
    expect(String(warn.mock.calls[0]?.[0])).toContain('en-US')
  })

  it.each([404, 401, 500, 502])('uses en-US and warns once on status %d', async (status) => {
    stubFetch(() => ({ status, body: { error: 'no' } }))
    await expect(loadPublicConfig()).resolves.toBeUndefined()
    expect(getDefaultLocale()).toBe('en-US')
    expect(warn).toHaveBeenCalledTimes(1)
  })

  it('uses en-US when the answer is no JSON, as when a proxy sends the page', async () => {
    stubFetch(() => ({ text: '<!doctype html><html></html>' }))
    await loadPublicConfig()
    expect(getDefaultLocale()).toBe('en-US')
    expect(warn).toHaveBeenCalledTimes(1)
  })

  it('uses en-US when the server is not reachable', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        throw new TypeError('Failed to fetch')
      }),
    )
    await expect(loadPublicConfig()).resolves.toBeUndefined()
    expect(getDefaultLocale()).toBe('en-US')
    expect(warn).toHaveBeenCalledTimes(1)
    expect(String(warn.mock.calls[0]?.[0])).toContain('Failed to fetch')
  })

  it('gives up after a short time and uses en-US', async () => {
    vi.useFakeTimers()
    let aborted = false
    // A server that never answers. Only the abort of the request ends the wait.
    vi.stubGlobal(
      'fetch',
      vi.fn(
        (_input: RequestInfo | URL, init?: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener('abort', () => {
              aborted = true
              reject(new DOMException('The operation was aborted.', 'AbortError'))
            })
          }),
      ),
    )
    let done = false
    const loading = loadPublicConfig().then(() => {
      done = true
    })

    await vi.advanceTimersByTimeAsync(CONFIG_TIMEOUT_MS - 1)
    expect(done).toBe(false)
    await vi.advanceTimersByTimeAsync(1)
    await loading
    expect(aborted).toBe(true)
    expect(getDefaultLocale()).toBe('en-US')
    expect(warn).toHaveBeenCalledTimes(1)
    expect(CONFIG_TIMEOUT_MS).toBeLessThanOrEqual(3000)
  })
})
