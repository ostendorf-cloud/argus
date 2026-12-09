import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Card, CardKey } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch } from '../test/fetch'
import InboxCard from './InboxCard.vue'

const KEY = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleExampleExampleExampleExampleExample'
const recheck = 'I registered the key, check again'

function signatureCard(registerKey: CardKey | null, fields: Partial<Card> = {}): Card {
  return {
    id: 'c1',
    work_item_id: 'wi-1',
    work_item_title: 'Make it faster',
    repository_name: 'acme/app',
    reason: 'commit_signature',
    question: 'GitHub does not verify the signature of a commit.',
    options: [
      { key: 'recheck', label: recheck },
      { key: 'cancel', label: 'Cancel the work item' },
    ],
    recommend: 0,
    answer: null,
    opened_at: '2026-12-08T08:00:00Z',
    answered_at: null,
    withdrawn_at: null,
    register_key: registerKey,
    ...fields,
  }
}

const offer: CardKey = { key: KEY, fingerprint: 'SHA256:abc', profile_id: 'p2', profile_label: 'Work', can_register: true }

let wrapper: VueWrapper | null = null

function mountCard(card: Card): VueWrapper {
  wrapper = mount(InboxCard, {
    props: { card },
    attachTo: document.body,
    global: { components: { RouterLink: RouterLinkStub } },
  })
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

describe('InboxCard register the key', () => {
  it('registers the key of the profile, then answers with the check again option', async () => {
    const { requests } = stubFetch((request) => {
      if (request.url === '/api/v1/signing-keys') return { body: { key: KEY, fingerprint: 'SHA256:abc', state: 'registered', can_register: false } }
      if (request.url === '/api/v1/cards/c1/answer') return { body: signatureCard(null, { answer: recheck, answered_at: '2026-12-08T09:00:00Z' }) }
      return { status: 404, body: { error: 'not found' } }
    })
    const view = mountCard(signatureCard(offer))
    expect(view.get('[data-test="register-key"]').text()).toContain('Register the key and check again')
    // The button names the key it would add and the profile it belongs to.
    expect(view.get('[data-test="register-key-detail"]').text()).toBe('Key SHA256:abc of the profile "Work"')
    // The other options stay.
    expect(view.findAll('[data-test="option"]')).toHaveLength(2)

    await view.get('[data-test="register-key"]').trigger('click')
    await flushPromises()
    expect(requests.map((r) => `${r.method} ${r.url}`)).toEqual(['POST /api/v1/signing-keys', 'POST /api/v1/cards/c1/answer'])
    expect(requests[0]?.body).toEqual({ key: KEY, profile_id: 'p2' })
    expect(requests[1]?.body).toEqual({ answer: recheck })
    expect(view.emitted('answered')).toHaveLength(1)
  })

  it('does not answer the card when GitHub refuses the key', async () => {
    const { requests } = stubFetch(() => ({ status: 422, body: { error: 'GitHub refuses the key: key is already in use' } }))
    const view = mountCard(signatureCard(offer))
    await view.get('[data-test="register-key"]').trigger('click')
    await flushPromises()
    expect(requests).toHaveLength(1)
    expect(errors.map((notice) => notice.message)).toEqual(['GitHub refuses the key: key is already in use'])
    expect(view.emitted('answered')).toBeUndefined()
  })

  it('offers nothing without a key of a profile', () => {
    const view = mountCard(signatureCard(null))
    expect(view.find('[data-test="register-key"]').exists()).toBe(false)
    expect(view.find('[data-test="register-key-unavailable"]').exists()).toBe(false)
  })

  it('says why it cannot register when the scope is missing', () => {
    const view = mountCard(signatureCard({ ...offer, can_register: false }))
    expect(view.find('[data-test="register-key"]').exists()).toBe(false)
    expect(view.get('[data-test="register-key-unavailable"]').text()).toContain('write:ssh_signing_key')
  })

  it('is in German', () => {
    setLocale('de-DE')
    const view = mountCard(signatureCard(offer))
    expect(view.get('[data-test="register-key"]').text()).toContain('Schlüssel registrieren und erneut prüfen')
    expect(view.get('[data-test="register-key-detail"]').text()).toBe('Schlüssel SHA256:abc des Profils „Work“')
  })
})
