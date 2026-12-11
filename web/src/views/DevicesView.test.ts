import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { Device } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors } from '../state'
import { stubFetch } from '../test/fetch'
import DevicesView from './DevicesView.vue'

function device(id: string, fields: Partial<Device> = {}): Device {
  return {
    id,
    name: id,
    slots: 2,
    busy: 0,
    online: true,
    revoked: false,
    revoked_at: null,
    last_seen_at: null,
    created_at: '2026-12-01T00:00:00Z',
    rate_limits: [],
    protocol: { state: 'ok', runner: 1, min_runner: 1, server: 1, server_version: '0.2.0' },
    inventory: { protocol: 1, os: 'linux', arch: 'amd64', cpu_cores: 4, runner_version: '0.2.0', claude_version: '', git_version: '', mise_version: '' },
    ...fields,
  }
}

const mixed = [
  device('active', {}),
  device('old', { revoked: true, online: false, revoked_at: '2026-12-05T10:00:00Z' }),
]

let wrapper: VueWrapper | null = null
let router: Router

async function mountView(url: string, devices: Device[]): Promise<VueWrapper> {
  stubFetch((request) => {
    if (request.url === '/api/v1/devices') return { body: devices }
    if (request.url === '/api/v1/enrolment-tokens') {
      return { body: { token: 'tok', expires_at: '2026-12-08T12:00:00Z', command: '' } }
    }
    return { status: 404, body: { error: 'not found' } }
  })
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push(url)
  wrapper = mount(DevicesView, { attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

const names = (view: VueWrapper): string[] => view.findAll('article h2').map((h) => h.text())

beforeEach(() => {
  clearErrors()
  setLocale('en')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  document.body.innerHTML = ''
  setLocale('en')
})

describe('DevicesView revoked devices', () => {
  it('hides revoked devices by default and offers the switch with a count', async () => {
    const view = await mountView('/en-US/devices', mixed)
    expect(names(view)).toEqual(['active'])
    expect(view.get('[data-test="show-revoked"]').element.closest('label')?.textContent).toContain(
      'Show revoked devices (1)',
    )
  })

  it('shows them dimmed with the date when the query says so', async () => {
    const view = await mountView('/en-US/devices?revoked=1', mixed)
    expect(names(view)).toEqual(['active', 'old'])
    expect((view.get('[data-test="show-revoked"]').element as HTMLInputElement).checked).toBe(true)
    expect(view.get('article.revoked [data-test="revoked-on"]').text()).toContain('2026')
  })

  it('writes the switch to the URL and keeps the locale', async () => {
    const view = await mountView('/de-DE/devices', mixed)
    await view.get('[data-test="show-revoked"]').setValue(true)
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/de-DE/devices')
    expect(router.currentRoute.value.query).toEqual({ revoked: '1' })
    expect(names(view)).toEqual(['active', 'old'])

    await view.get('[data-test="show-revoked"]').setValue(false)
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
    expect(names(view)).toEqual(['active'])
  })

  it('has no switch without a revoked device', async () => {
    const view = await mountView('/en-US/devices', [device('active')])
    expect(view.find('[data-test="show-revoked"]').exists()).toBe(false)
  })

  it('explains how to enrol when no device is active, in both languages', async () => {
    const view = await mountView('/en-US/devices', [mixed[1]!])
    expect(names(view)).toEqual([])
    expect(view.get('[data-test="empty"]').text()).toContain('No active device')
    expect(view.get('[data-test="empty"]').text()).toContain('Add device')
    wrapper?.unmount()

    setLocale('de')
    const german = await mountView('/de-DE/devices', [])
    expect(german.get('[data-test="empty"]').text()).toContain('Kein Gerät angemeldet')
    expect(german.get('[data-test="empty"]').text()).toContain('Gerät hinzufügen')
  })
})

describe('DevicesView enrol command', () => {
  async function openDialog(view: VueWrapper): Promise<void> {
    await view.get('[data-test="add-device"]').trigger('click')
    await flushPromises()
  }

  it('gives the focus back to the button that opened the dialog', async () => {
    const view = await mountView('/en-US/devices', [device('active')])
    const button = view.get('[data-test="add-device"]').element as HTMLButtonElement
    button.focus()
    await openDialog(view)
    // The browser drops the focus of a control that is disabled while the token loads.
    button.blur()
    const done = [...document.body.querySelectorAll('dialog button')].find((el) => el.textContent?.trim() === 'Done')
    ;(done as HTMLButtonElement).click()
    await flushPromises()
    expect(document.activeElement).toBe(button)
  })

  it('has no --force without a revoked device', async () => {
    const view = await mountView('/en-US/devices', [device('active')])
    await openDialog(view)
    expect(document.body.querySelector('[data-test="manual-command"]')?.textContent).not.toContain('--force')
    expect(document.body.querySelector('[data-test="force-note"]')).toBeNull()
  })

  it('adds --force and a note when a device is revoked', async () => {
    const view = await mountView('/en-US/devices', mixed)
    await openDialog(view)
    expect(document.body.querySelector('[data-test="manual-command"]')?.textContent).toMatch(/enrol --server \S+ --force$/)
    expect(document.body.querySelector('[data-test="install-command"]')?.textContent).toMatch(/--force$/)
    expect(document.body.querySelector('[data-test="force-note"]')?.textContent).toContain('--force')
  })
})
