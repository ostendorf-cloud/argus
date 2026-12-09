// What the app asks the server before anyone is logged in.
import { reactive } from 'vue'
import type { PublicConfig } from '../api/types'
import { DEFAULT_LOCALE, setDefaultLocale } from '../i18n'

/** What the server said about the installation. The values are the safe ones until it answers. */
export const serverFeatures = reactive({ webhooks: false })

/** The start of the app waits for the server this long and no longer. */
export const CONFIG_TIMEOUT_MS = 2000

async function fetchConfig(timeoutMs: number): Promise<PublicConfig> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeoutMs)
  try {
    const response = await fetch('/api/v1/config', {
      headers: { Accept: 'application/json' },
      credentials: 'same-origin',
      signal: controller.signal,
    })
    if (!response.ok) throw new Error(`status ${response.status}`)
    return (await response.json()) as PublicConfig
  } finally {
    clearTimeout(timer)
  }
}

/**
 * Takes the default locale from the server. It runs once, before the router decides
 * where a path without a locale goes. The app never fails on it: when the request fails,
 * takes too long or names a locale the app does not have, the default stays en-US and
 * one warning says why.
 */
export async function loadPublicConfig(timeoutMs = CONFIG_TIMEOUT_MS): Promise<void> {
  let reason: string
  try {
    const config: unknown = await fetchConfig(timeoutMs)
    const wanted =
      config && typeof config === 'object' ? (config as { default_locale?: unknown }).default_locale : undefined
    serverFeatures.webhooks =
      !!config && typeof config === 'object' && (config as { webhooks?: unknown }).webhooks === true
    if (setDefaultLocale(wanted)) return
    reason = `the server names the default locale ${JSON.stringify(wanted)}, which this app does not have`
  } catch (cause) {
    serverFeatures.webhooks = false
    reason = `the configuration of the server could not be loaded (${cause instanceof Error ? cause.message : String(cause)})`
  }
  setDefaultLocale(DEFAULT_LOCALE)
  console.warn(`Argus: ${reason}. The default locale is ${DEFAULT_LOCALE}.`)
}
