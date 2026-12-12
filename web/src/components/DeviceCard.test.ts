import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Check, Device } from '../api/types'
import { setLocale } from '../i18n'
import { confirmation } from '../lib/confirm'
import { clearErrors, errors } from '../state'
import { stubFetch } from '../test/fetch'
import DeviceCard from './DeviceCard.vue'

function device(fields: Partial<Device> = {}, checks?: Check[]): Device {
  return {
    id: 'd1',
    name: 'studio',
    slots: 4,
    busy: 2,
    online: true,
    revoked: false,
    last_seen_at: new Date().toISOString(),
    created_at: '2026-12-01T00:00:00Z',
    rate_limits: [],
    protocol: { state: 'ok', runner: 1, min_runner: 1, server: 1, server_version: '0.2.0' },
    inventory: {
      protocol: 1,
      os: 'darwin',
      arch: 'arm64',
      cpu_cores: 12,
      runner_version: '0.2.0',
      claude_version: '2.1.332',
      git_version: '2.52.0',
      mise_version: '2026.12.0',
      ...(checks ? { checks } : {}),
    },
    ...fields,
  }
}

const healthy: Check[] = [
  { id: 'git', required: true, ok: true, version: '2.52.0' },
  { id: 'claude', required: true, ok: true, version: '2.1.332' },
  { id: 'claude_login', required: true, ok: true },
  { id: 'sandbox', required: true, ok: true, version: 'seatbelt' },
  { id: 'mise', required: true, ok: true, version: '2026.12.0' },
  { id: 'container_runtime', required: false, ok: true, version: 'podman 5.6.1' },
]

let wrapper: VueWrapper | null = null

function mountCard(value: Device): VueWrapper {
  wrapper = mount(DeviceCard, { props: { device: value }, attachTo: document.body })
  return wrapper
}

const row = (card: VueWrapper, id: string) => card.find(`[data-check="${id}"]`)

beforeEach(() => {
  clearErrors()
  setLocale('en')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setLocale('en')
})

describe('DeviceCard states', () => {
  it('shows a healthy device: name, state, slots, system and every check as ok', () => {
    const card = mountCard(device({}, healthy))
    expect(card.find('h2').text()).toBe('studio')
    expect(card.find('[data-test="state"]').text()).toBe('Online')
    expect(card.text()).toContain('2 of 4 slots')
    expect(card.text()).toContain('darwin, arm64, 12 cores')
    expect(card.text()).toContain('0.2.0')

    const rows = card.findAll('[data-check]')
    expect(rows.map((r) => r.attributes('data-check'))).toEqual(healthy.map((check) => check.id))
    for (const r of rows) {
      expect(r.find('.mark').classes()).toContain('ok')
      expect(r.classes()).not.toContain('failed')
    }
    expect(card.find('[data-test="requirements-missing"]').exists()).toBe(false)
    expect(card.find('[data-test="requirements-notice"]').exists()).toBe(false)
    expect(card.find('article').classes()).not.toContain('warning')
    expect(card.find('[data-test="legacy-note"]').exists()).toBe(false)
  })

  it('shows update needed with both protocols and versions when the runner is too old', () => {
    const card = mountCard(
      device(
        { protocol: { state: 'runner_too_old', runner: 0, min_runner: 2, server: 3, server_version: '1.4.0' } },
        healthy,
      ),
    )
    expect(card.find('[data-test="update-needed"]').text()).toBe('Update needed')
    expect(card.find('[data-test="update-notice"]').text()).toContain('too old for the server')
    expect(card.find('[data-test="update-runner"]').text()).toBe('Runner: protocol none, version 0.2.0')
    expect(card.find('[data-test="update-server"]').text()).toBe('Server: protocol 2 to 3, version 1.4.0')
    expect(card.find('article').classes()).toContain('warning')
  })

  it('says to update the server when the runner is newer, in German too', () => {
    const value = device(
      { protocol: { state: 'server_too_old', runner: 4, min_runner: 1, server: 3, server_version: '' } },
      healthy,
    )
    const card = mountCard(value)
    expect(card.find('[data-test="update-notice"]').text()).toContain('newer than the server')
    expect(card.find('[data-test="update-server"]').text()).toBe('Server: protocol 1 to 3, version unknown')
    wrapper?.unmount()

    setLocale('de')
    const german = mountCard(value)
    expect(german.find('[data-test="update-needed"]').text()).toBe('Update nötig')
    expect(german.find('[data-test="update-notice"]').text()).toContain('neuer als der Server')
    expect(german.find('[data-test="update-runner"]').text()).toBe('Runner: Protokoll 4, Version 0.2.0')
    expect(german.find('[data-test="update-server"]').text()).toBe('Server: Protokoll 1 bis 3, Version unbekannt')
  })

  it('shows no update note for a revoked device', () => {
    const card = mountCard(
      device({ revoked: true, protocol: { state: 'runner_too_old', runner: 0, min_runner: 1, server: 1, server_version: '' } }, healthy),
    )
    expect(card.find('[data-test="update-needed"]').exists()).toBe(false)
  })

  it('shows the weekly limit of the subscription and leaves the section out without one', () => {
    expect(mountCard(device({}, healthy)).find('[data-test="limits"]').exists()).toBe(false)
    wrapper?.unmount()

    const resets = '2026-12-15T12:00:00Z'
    const card = mountCard(
      device(
        {
          rate_limits: [
            {
              type: 'seven_day', status: 'allowed', utilization: 0.24, resets_at: resets, seen_at: new Date().toISOString(),
              model: '', window_seconds: 604_800, verdict: 'unknown', runs_out_from: null, runs_out_to: null,
              lasts_until_reset: null, may_run_out: false, seen_on: 'mac', devices: ['mac'],
            },
          ],
        },
        healthy,
      ),
    )
    const limit = card.find('[data-limit="seven_day"]')
    expect(limit.exists()).toBe(true)
    expect(limit.text()).toContain('Weekly limit')
    expect(limit.find('[data-test="limit-value"]').text()).toBe('24% used')
    expect(limit.find('[role="meter"]').attributes('aria-valuenow')).toBe('24')
    expect(limit.find('[data-test="limit-status"]').exists()).toBe(false)
    expect(limit.text()).toContain('just now')
  })

  it('translates the label from the id and shows the version', () => {
    const card = mountCard(device({}, healthy))
    expect(row(card, 'git').text()).toContain('Git')
    expect(row(card, 'git').text()).toContain('2.52.0')
    expect(row(card, 'claude_login').find('strong').text()).toBe('Claude login')
    expect(row(card, 'container_runtime').find('strong').text()).toBe('Container runtime')

    setLocale('de')
    return flushPromises().then(() => {
      expect(row(card, 'claude_login').find('strong').text()).toBe('Claude-Anmeldung')
      expect(row(card, 'container_runtime').find('strong').text()).toBe('Container-Laufzeit')
    })
  })

  it('marks an optional check as optional', () => {
    const card = mountCard(device({}, healthy))
    expect(row(card, 'container_runtime').find('.tag').text()).toBe('optional')
    expect(row(card, 'git').find('.tag').exists()).toBe(false)
  })

  it('warns when a required check failed and shows its detail', () => {
    const checks: Check[] = [
      { id: 'git', required: true, ok: true, version: '2.47.1' },
      { id: 'claude_login', required: true, ok: false, detail: 'Claude Code is not logged in.' },
    ]
    const card = mountCard(device({}, checks))

    expect(card.find('[data-test="requirements-missing"]').text()).toBe('Requirements missing')
    expect(card.find('[data-test="requirements-notice"]').exists()).toBe(true)
    expect(card.find('article').classes()).toContain('warning')
    // The server does not hold jobs back today, so the card must not say that it does.
    expect(card.text().toLowerCase()).not.toContain('no jobs')

    const failed = row(card, 'claude_login')
    expect(failed.classes()).toContain('failed')
    expect(failed.find('.mark').classes()).toContain('bad')
    expect(failed.text()).toContain('missing')
    expect(failed.find('.detail').text()).toBe('Claude Code is not logged in.')
    expect(row(card, 'git').find('.detail').exists()).toBe(false)
  })

  it('does not warn when only an optional check failed', () => {
    const checks: Check[] = [
      { id: 'git', required: true, ok: true },
      { id: 'container_runtime', required: false, ok: false, detail: 'Neither podman nor docker was found.' },
    ]
    const card = mountCard(device({}, checks))
    expect(card.find('[data-test="requirements-missing"]').exists()).toBe(false)
    expect(card.find('article').classes()).not.toContain('warning')

    const optional = row(card, 'container_runtime')
    expect(optional.classes()).toContain('absent')
    expect(optional.find('.mark').classes()).toContain('off')
    expect(optional.find('.detail').text()).toBe('Neither podman nor docker was found.')
  })

  it('shows the id of a check it does not know', () => {
    const card = mountCard(device({}, [{ id: 'disk_space', required: false, ok: true, version: '212 GB free' }]))
    expect(row(card, 'disk_space').find('strong').text()).toBe('disk_space')
    expect(row(card, 'disk_space').text()).toContain('212 GB free')
  })

  it('shows the version fields of an older runner, stacked the same way', () => {
    const old = device()
    old.inventory.mise_version = ''
    const card = mountCard(old)

    expect(card.find('[data-test="legacy-note"]').exists()).toBe(true)
    expect(card.findAll('[data-check]').map((r) => r.attributes('data-check'))).toEqual(['git', 'claude', 'mise'])
    expect(row(card, 'git').text()).toContain('2.52.0')
    expect(row(card, 'git').find('.mark').classes()).toContain('ok')
    expect(row(card, 'mise').find('.mark').classes()).toContain('bad')
    expect(row(card, 'mise').text()).toContain('missing')
    // Without checks the app cannot say that a requirement is missing.
    expect(card.find('[data-test="requirements-missing"]').exists()).toBe(false)
  })

  it('treats an empty list of checks like an older runner', () => {
    const card = mountCard(device({}, []))
    expect(card.find('[data-test="legacy-note"]').exists()).toBe(true)
  })

  it('offers no rename, slots or revoke on a revoked device and no warning', () => {
    const card = mountCard(
      device({ revoked: true, online: false }, [{ id: 'git', required: true, ok: false, detail: 'not found' }]),
    )
    expect(card.find('[data-test="state"]').text()).toBe('Revoked')
    expect(card.find('[data-test="rename"]').exists()).toBe(false)
    expect(card.find('[data-test="slots"]').exists()).toBe(false)
    expect(card.find('[data-test="revoke"]').exists()).toBe(false)
    expect(card.find('[data-test="requirements-missing"]').exists()).toBe(false)
  })

  it('shows an offline device', () => {
    const card = mountCard(device({ online: false }, healthy))
    expect(card.find('[data-test="state"]').text()).toBe('Offline')
  })
})

describe('DeviceCard signing key', () => {
  const KEY = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleExampleExampleExampleExampleExample argus-runner@studio'

  function withKey(checks: Check[], key = KEY): Device {
    const value = device({}, checks)
    value.inventory.signing_key = key
    return value
  }

  const signingOk: Check[] = [...healthy, { id: 'signing', required: true, ok: true, version: 'ssh-ed25519' }]
  const signingBad: Check[] = [
    ...healthy,
    { id: 'signing', required: true, ok: false, detail: 'git could not sign a test commit.' },
  ]

  it('labels the signing check in both languages', async () => {
    const card = mountCard(withKey(signingOk))
    expect(row(card, 'signing').find('strong').text()).toBe('Commit signing')
    setLocale('de-DE')
    await flushPromises()
    expect(row(card, 'signing').find('strong').text()).toBe('Commit-Signatur')
  })

  it('shows the key behind a closed disclosure, with the explanation', () => {
    const card = mountCard(withKey(signingOk))
    const section = card.find('[data-test="signing"]')
    expect(section.element.tagName).toBe('DETAILS')
    expect((section.element as HTMLDetailsElement).open).toBe(false)
    expect(section.find('summary').text()).toBe('Signing key')
    expect(section.find('[data-test="signing-key"]').text()).toBe(KEY)

    const text = section.text()
    expect(text).toContain('The runner signs every commit with this key.')
    expect(text).toContain('"SSH and GPG keys"')
    expect(text).toContain('"New SSH key"')
    expect(text).toContain('"Signing Key"')
    expect(text).toContain('the account that owns the commit email')
    expect(text).toContain('unverified')
    expect(text).toContain('Argus will not merge them')
  })

  it('explains it in German', () => {
    setLocale('de-DE')
    const card = mountCard(withKey(signingOk))
    const section = card.find('[data-test="signing"]')
    expect(section.find('summary').text()).toBe('Signaturschlüssel')
    expect(section.text()).toContain('Der Runner signiert jeden Commit mit diesem Schlüssel.')
    expect(section.text()).toContain('„Signing Key“')
    expect(section.text()).toContain('nicht verifiziert')
  })

  it('is open when the signing check failed', () => {
    const card = mountCard(withKey(signingBad))
    expect((card.find('[data-test="signing"]').element as HTMLDetailsElement).open).toBe(true)
    expect(row(card, 'signing').classes()).toContain('failed')
    expect(card.find('[data-test="requirements-missing"]').exists()).toBe(true)
  })

  it('stays closed when another check failed', () => {
    const checks: Check[] = [...signingOk, { id: 'claude_login', required: true, ok: false, detail: 'x' }]
    const card = mountCard(withKey(checks))
    expect((card.find('[data-test="signing"]').element as HTMLDetailsElement).open).toBe(false)
  })

  it('copies the key', async () => {
    const writeText = vi.fn(async () => undefined)
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText }, language: 'en-US' })
    const card = mountCard(withKey(signingOk))

    await card.find('[data-test="signing-copy"]').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith(KEY)
    expect(card.find('[data-test="signing"] [role="status"]').text()).toBe('Copied.')
    expect(errors).toHaveLength(0)
  })

  it('says so when copying fails', async () => {
    const writeText = vi.fn(async () => {
      throw new Error('denied')
    })
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText }, language: 'en-US' })
    const card = mountCard(withKey(signingOk))

    await card.find('[data-test="signing-copy"]').trigger('click')
    await flushPromises()
    expect(card.find('[data-test="signing"] [role="status"]').exists()).toBe(false)
    expect(errors.map((notice) => notice.message)).toEqual(['Copying failed. Select the key and copy it by hand.'])
  })

  it('shows no section for a device without a key, also when the check failed', () => {
    expect(mountCard(device({}, signingOk)).find('[data-test="signing"]').exists()).toBe(false)
    wrapper?.unmount()
    expect(mountCard(withKey(signingBad, '   ')).find('[data-test="signing"]').exists()).toBe(false)
  })

  it('shows the key as text, never as markup', () => {
    const card = mountCard(withKey(signingOk, 'ssh-ed25519 AAAA <img src=x onerror=alert(1)>'))
    expect(card.find('[data-test="signing-key"] img').exists()).toBe(false)
    expect(card.find('[data-test="signing-key"]').text()).toContain('<img src=x')
  })
})

describe('DeviceCard rename', () => {
  async function openRename(card: VueWrapper): Promise<void> {
    await card.find('[data-test="rename"]').trigger('click')
    await flushPromises()
  }

  it('sends the new name and reports the change', async () => {
    const { requests } = stubFetch(() => ({ body: device({ name: 'atelier' }, healthy) }))
    const card = mountCard(device({}, healthy))
    await openRename(card)

    const input = card.find('[data-test="name-input"]')
    expect((input.element as HTMLInputElement).value).toBe('studio')
    await input.setValue('  atelier  ')
    await card.find('form.rename').trigger('submit')
    await flushPromises()

    expect(requests).toHaveLength(1)
    expect(requests[0]?.method).toBe('PATCH')
    expect(requests[0]?.url).toBe('/api/v1/devices/d1')
    expect(requests[0]?.body).toEqual({ name: 'atelier' })
    expect(requests[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(card.emitted('changed')).toHaveLength(1)
    expect(card.find('[data-test="name-input"]').exists()).toBe(false)
  })

  it('shows a taken name inline, keeps the field open and raises no banner', async () => {
    stubFetch(() => ({ status: 409, body: { error: 'the name nuc is taken' } }))
    const card = mountCard(device({}, healthy))
    await openRename(card)

    await card.find('[data-test="name-input"]').setValue('nuc')
    await card.find('form.rename').trigger('submit')
    await flushPromises()

    const problem = card.find('[data-test="name-error"]')
    expect(problem.text()).toBe('The name "nuc" is already taken.')
    expect(problem.attributes('role')).toBe('alert')
    const input = card.find('[data-test="name-input"]')
    expect((input.element as HTMLInputElement).value).toBe('nuc')
    expect(input.attributes('aria-invalid')).toBe('true')
    expect(input.attributes('aria-describedby')).toBe(problem.attributes('id'))
    expect(card.emitted('changed')).toBeUndefined()
    expect(errors).toHaveLength(0)
  })

  it('shows the taken name in German when that is the language', async () => {
    setLocale('de')
    stubFetch(() => ({ status: 409, body: { error: 'the name nuc is taken' } }))
    const card = mountCard(device({}, healthy))
    await openRename(card)
    await card.find('[data-test="name-input"]').setValue('nuc')
    await card.find('form.rename').trigger('submit')
    await flushPromises()
    expect(card.find('[data-test="name-error"]').text()).toBe('Der Name „nuc“ ist schon vergeben.')
  })

  it('sends another error to the banner', async () => {
    stubFetch(() => ({ status: 500, body: { error: 'database is down' } }))
    const card = mountCard(device({}, healthy))
    await openRename(card)
    await card.find('[data-test="name-input"]').setValue('atelier')
    await card.find('form.rename').trigger('submit')
    await flushPromises()

    expect(card.find('[data-test="name-error"]').exists()).toBe(false)
    expect(errors.map((notice) => notice.message)).toEqual(['database is down'])
  })

  it('refuses an empty name without asking the server', async () => {
    const { requests } = stubFetch(() => ({ body: {} }))
    const card = mountCard(device({}, healthy))
    await openRename(card)
    await card.find('[data-test="name-input"]').setValue('   ')
    await card.find('form.rename').trigger('submit')
    await flushPromises()

    expect(requests).toHaveLength(0)
    expect(card.find('[data-test="name-error"]').text()).toBe('The name has 1 to 64 characters.')
  })

  it('closes without a request when the name did not change, and on Escape', async () => {
    const { requests } = stubFetch(() => ({ body: {} }))
    const card = mountCard(device({}, healthy))
    await openRename(card)
    await card.find('form.rename').trigger('submit')
    await flushPromises()
    expect(card.find('[data-test="name-input"]').exists()).toBe(false)

    await openRename(card)
    await card.find('[data-test="name-input"]').setValue('other')
    await card.find('form.rename').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(card.find('[data-test="name-input"]').exists()).toBe(false)
    expect(card.find('h2').text()).toBe('studio')
    expect(requests).toHaveLength(0)
  })
})

describe('DeviceCard of a revoked device', () => {
  it('shows the revoke date and falls back to a plain word without one', () => {
    const dated = mountCard(device({ revoked: true, revoked_at: '2026-12-07T10:00:00Z' }, healthy))
    expect(dated.find('[data-test="revoked-on"]').text()).toMatch(/^Revoked on .*2026/)
    expect(dated.classes()).toContain('revoked')
    wrapper?.unmount()

    const undated = mountCard(device({ revoked: true, revoked_at: null }, healthy))
    expect(undated.find('[data-test="revoked-on"]').text()).toBe('Revoked')
    wrapper?.unmount()

    setLocale('de')
    const german = mountCard(device({ revoked: true, revoked_at: '2026-12-07T10:00:00Z' }, healthy))
    expect(german.find('[data-test="revoked-on"]').text()).toMatch(/^Widerrufen am /)
    expect(german.find('[data-test="remove"]').text()).toBe('Entfernen')
  })

  it('offers no remove on an active device', () => {
    expect(mountCard(device({}, healthy)).find('[data-test="remove"]').exists()).toBe(false)
  })

  it('removes only after a confirm and tells the list to reload', async () => {
    const { requests } = stubFetch(() => ({ status: 204 }))
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
    const card = mountCard(device({ revoked: true }, healthy))

    await card.find('[data-test="remove"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(confirm.mock.calls[0]?.[0].title).toBe('Remove "studio"?')
    expect(requests).toHaveLength(0)

    confirm.mockResolvedValue(true)
    await card.find('[data-test="remove"]').trigger('click')
    await flushPromises()
    expect(requests[0]?.url).toBe('/api/v1/devices/d1')
    expect(requests[0]?.method).toBe('DELETE')
    expect(card.emitted('changed')).toHaveLength(1)
  })
})

describe('DeviceCard slots and revoke', () => {
  it('saves a changed slot number', async () => {
    const { requests } = stubFetch(() => ({ body: device({ slots: 6 }, healthy) }))
    const card = mountCard(device({}, healthy))
    const save = card.find('.slots button')
    expect(save.attributes('disabled')).toBeDefined()

    await card.find('[data-test="slots"]').setValue('6')
    expect(save.attributes('disabled')).toBeUndefined()
    await save.trigger('click')
    await flushPromises()

    expect(requests[0]?.body).toEqual({ slots: 6 })
    expect(card.emitted('changed')).toHaveLength(1)
  })

  it('revokes only after a confirm', async () => {
    const { requests } = stubFetch(() => ({ body: device({ revoked: true }, healthy) }))
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
    const card = mountCard(device({}, healthy))

    await card.find('[data-test="revoke"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(requests).toHaveLength(0)

    confirm.mockResolvedValue(true)
    await card.find('[data-test="revoke"]').trigger('click')
    await flushPromises()
    expect(requests[0]?.url).toBe('/api/v1/devices/d1/revoke')
    expect(requests[0]?.method).toBe('POST')
  })
})
