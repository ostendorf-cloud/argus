import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Device, SigningKeyStatus } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch } from '../test/fetch'
import DeviceCard from './DeviceCard.vue'

const A = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
const B = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb'

function device(): Device {
  return {
    id: 'd1',
    name: 'studio',
    slots: 4,
    busy: 0,
    online: true,
    revoked: false,
    last_seen_at: new Date().toISOString(),
    created_at: '2026-12-01T00:00:00Z',
    rate_limits: [],
    protocol: { state: 'ok', runner: 2, min_runner: 1, server: 2, server_version: '0.3.0' },
    inventory: {
      protocol: 2,
      os: 'darwin',
      arch: 'arm64',
      cpu_cores: 12,
      runner_version: '0.3.0',
      claude_version: '2.1.332',
      git_version: '2.52.0',
      mise_version: '2026.12.0',
      signing_key: A,
      signing_keys: [A, B],
    },
    keys: [
      { key: A, fingerprint: 'SHA256:aaa', profiles: ['Work', 'Client'] },
      { key: B, fingerprint: 'SHA256:bbb', profiles: [] },
    ],
  }
}

const state = (key: string, s: SigningKeyStatus['state'], canRegister: boolean): SigningKeyStatus => ({
  key,
  fingerprint: key === A ? 'SHA256:aaa' : 'SHA256:bbb',
  state: s,
  can_register: canRegister,
})

let wrapper: VueWrapper | null = null

function mountCard(keyStates?: SigningKeyStatus[]): VueWrapper {
  wrapper = mount(DeviceCard, { props: { device: device(), keyStates }, attachTo: document.body })
  return wrapper
}

beforeEach(() => {
  clearErrors()
  setLocale('en')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('DeviceCard several signing keys', () => {
  it('lists every key with its fingerprint and the profiles that use it', () => {
    const card = mountCard()
    expect(card.get('[data-test="signing"] summary').text()).toBe('Signing keys (2)')
    const rows = card.findAll('[data-test="signing-key-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.get('[data-test="signing-key"]').text()).toBe(A)
    expect(rows[0]?.get('[data-test="signing-fingerprint"]').text()).toBe('SHA256:aaa')
    expect(rows[0]?.get('[data-test="signing-profiles"]').text()).toBe('Used by: Work, Client')
    expect(rows[1]?.get('[data-test="signing-profiles"]').text()).toBe('No profile names this key.')
    expect(card.text()).toContain('This device offers all of these keys.')
  })

  it('shows the registration state of each key without adding anything', async () => {
    const { requests } = stubFetch(() => ({ status: 404, body: { error: 'not found' } }))
    const card = mountCard([state(A, 'registered', false), state(B, 'not_registered', true)])
    const rows = card.findAll('[data-test="signing-key-row"]')
    expect(rows[0]?.get('[data-test="signing-state"]').text()).toBe('Registered at GitHub')
    expect(rows[1]?.get('[data-test="signing-state"]').text()).toBe('Not registered at GitHub')
    // Only the key that is not in the account has the button.
    expect(rows[0]?.find('[data-test="signing-register"]').exists()).toBe(false)
    expect(rows[1]?.find('[data-test="signing-register"]').exists()).toBe(true)
    expect(requests).toHaveLength(0)
  })

  it('registers a key of the device after the click, with the device as the source', async () => {
    const { requests } = stubFetch(() => ({ body: state(B, 'registered', false) }))
    const card = mountCard([state(A, 'registered', false), state(B, 'not_registered', true)])
    await card.get('[data-test="signing-register"]').trigger('click')
    await flushPromises()
    expect(requests).toHaveLength(1)
    expect(requests[0]?.method).toBe('POST')
    expect(requests[0]?.url).toBe('/api/v1/signing-keys')
    expect(requests[0]?.body).toEqual({ key: B, device_id: 'd1' })
    expect(card.emitted('changed')).toHaveLength(1)
  })

  it('shows the reason when GitHub refuses the key', async () => {
    stubFetch(() => ({ status: 422, body: { error: 'GitHub refuses the key: key is already in use' } }))
    const card = mountCard([state(A, 'not_registered', true)])
    await card.get('[data-test="signing-register"]').trigger('click')
    await flushPromises()
    expect(errors.map((notice) => notice.message)).toEqual(['GitHub refuses the key: key is already in use'])
    expect(card.emitted('changed')).toBeUndefined()
  })

  it('offers no button where the state is not available', () => {
    const card = mountCard([state(A, 'unavailable', false), state(B, 'unavailable', false)])
    expect(card.findAll('[data-test="signing-state"]').map((row) => row.text())).toEqual([
      'Registration state not available',
      'Registration state not available',
    ])
    expect(card.find('[data-test="signing-register"]').exists()).toBe(false)
    // The manual steps stay in the card.
    expect(card.text()).toContain('"SSH and GPG keys"')
  })

  it('falls back to the keys the runner reported when the server sends no list', () => {
    const value = device()
    delete value.keys
    wrapper = mount(DeviceCard, { props: { device: value }, attachTo: document.body })
    expect(wrapper.findAll('[data-test="signing-key"]').map((row) => row.text())).toEqual([A, B])
  })
})
