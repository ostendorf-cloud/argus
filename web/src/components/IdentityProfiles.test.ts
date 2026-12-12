import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { IdentityProfile, Profile, SigningKeyStatus } from '../api/types'
import { setLocale } from '../i18n'
import { confirmation } from '../lib/confirm'
import { clearErrors, errors } from '../state'
import { stubFetch, type Recorded, type Reply } from '../test/fetch'
import IdentityProfiles from './IdentityProfiles.vue'

const KEY = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleExampleExampleExampleExampleExample'

function entry(id: string, label: string, fields: Partial<IdentityProfile> = {}): IdentityProfile {
  return {
    id,
    label,
    git_name: 'Ada Lovelace',
    git_email: `${id}@example.org`,
    signing_key: '',
    fingerprint: '',
    default: false,
    confirmed: true,
    repositories: 1,
    ...fields,
  }
}

const personal = entry('p1', 'Personal', { default: true })
const work = entry('p2', 'Work', { signing_key: KEY, fingerprint: 'SHA256:abc' })

function saved(profiles: IdentityProfile[]): Profile {
  return { git_name: 'Ada Lovelace', git_email: 'p1@example.org', token: null, profiles }
}

let wrapper: VueWrapper | null = null

function mountList(github = false, profiles = [personal, work]): VueWrapper {
  wrapper = mount(IdentityProfiles, { props: { profiles, github }, attachTo: document.body })
  return wrapper
}

function server(statuses: SigningKeyStatus[], reply: (request: Recorded) => Reply | undefined = () => undefined) {
  return stubFetch((request) => {
    const custom = reply(request)
    if (custom) return custom
    if (request.url === '/api/v1/signing-keys' && request.method === 'GET') return { body: { keys: statuses } }
    if (request.url === '/api/v1/profile/emails') {
      return { body: { emails: [{ email: 'octocat@example.org', primary: true, noreply: false }] } }
    }
    return { status: 404, body: { error: 'not found' } }
  })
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

describe('IdentityProfiles list', () => {
  it('marks the default and offers delete and make default only for the others', async () => {
    server([])
    const view = mountList()
    await flushPromises()
    const rows = view.findAll('[data-test="profile-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.find('[data-test="profile-default"]').exists()).toBe(true)
    expect(rows[0]?.find('[data-test="profile-delete"]').exists()).toBe(false)
    expect(rows[0]?.find('[data-test="profile-make-default"]').exists()).toBe(false)
    expect(rows[1]?.find('[data-test="profile-delete"]').exists()).toBe(true)
    expect(rows[1]?.find('[data-test="profile-make-default"]').exists()).toBe(true)
    expect(rows[0]?.get('[data-test="profile-key"]').text()).toContain('own key of the device')
    expect(rows[1]?.get('[data-test="profile-key"]').text()).toContain('SHA256:abc')
  })

  it('makes a profile the default', async () => {
    const { requests } = server([], (request) =>
      request.method === 'POST' && request.url === '/api/v1/profile/identities/p2/default'
        ? { body: saved([{ ...personal, default: false }, { ...work, default: true }]) }
        : undefined,
    )
    const view = mountList()
    await flushPromises()
    await view.findAll('[data-test="profile-make-default"]')[0]?.trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.method === 'POST' && r.url.endsWith('/p2/default'))).toBe(true)
    const changed = view.emitted('changed')
    expect(changed).toHaveLength(1)
    expect((changed?.[0]?.[0] as Profile).profiles.find((p) => p.id === 'p2')?.default).toBe(true)
  })

  it('deletes only after a confirm', async () => {
    const { requests } = server([], (request) =>
      request.method === 'DELETE' ? { body: saved([personal]) } : undefined,
    )
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
    const view = mountList()
    await flushPromises()
    await view.get('[data-test="profile-delete"]').trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.method === 'DELETE')).toBe(false)
    confirm.mockResolvedValue(true)
    await view.get('[data-test="profile-delete"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'DELETE').map((r) => r.url)).toEqual(['/api/v1/profile/identities/p2'])
  })

  it('shows the error of the server when the delete fails', async () => {
    server([], (request) => (request.method === 'DELETE' ? { status: 409, body: { error: 'the default profile cannot be deleted' } } : undefined))
    vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
    const view = mountList()
    await flushPromises()
    await view.get('[data-test="profile-delete"]').trigger('click')
    await flushPromises()
    expect(errors.map((notice) => notice.message)).toEqual(['the default profile cannot be deleted'])
  })
})

describe('IdentityProfiles form', () => {
  it('adds a profile with a label, a name, an email and a key', async () => {
    const { requests } = server([], (request) =>
      request.method === 'POST' && request.url === '/api/v1/profile/identities' ? { body: saved([personal, work]) } : undefined,
    )
    const view = mountList()
    await flushPromises()
    await view.get('[data-test="profile-add"]').trigger('click')
    await view.get('[data-test="profile-label-input"]').setValue('Client')
    await view.get('[data-test="profile-name-input"]').setValue('Ada Client')
    await view.get('[data-test="profile-email-input"]').setValue('ada@client.example')
    await view.get('[data-test="profile-key-input"]').setValue(KEY)
    await view.get('[data-test="profile-form"]').trigger('submit')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST' && r.url === '/api/v1/profile/identities')
    expect(post?.body).toEqual({ label: 'Client', git_name: 'Ada Client', git_email: 'ada@client.example', signing_key: KEY })
    expect(view.emitted('changed')).toHaveLength(1)
    expect(view.find('[data-test="profile-form"]').exists()).toBe(false)
  })

  it('asks for the fields before it sends anything', async () => {
    const { requests } = server([])
    const view = mountList()
    await flushPromises()
    await view.get('[data-test="profile-add"]').trigger('click')
    await view.get('[data-test="profile-form"]').trigger('submit')
    expect(view.get('[data-test="profile-problem"]').text()).toBe('Enter a label, a name and an email address.')
    expect(requests.some((r) => r.method === 'POST')).toBe(false)
  })

  it('edits a profile with the stored values in the form', async () => {
    const { requests } = server([], (request) => (request.method === 'PUT' ? { body: saved([personal, work]) } : undefined))
    const view = mountList()
    await flushPromises()
    await view.findAll('[data-test="profile-edit"]')[1]?.trigger('click')
    expect((view.get('[data-test="profile-label-input"]').element as HTMLInputElement).value).toBe('Work')
    expect((view.get('[data-test="profile-key-input"]').element as HTMLTextAreaElement).value).toBe(KEY)
    await view.get('[data-test="profile-label-input"]').setValue('Work 2')
    await view.get('[data-test="profile-form"]').trigger('submit')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')
    expect(put?.url).toBe('/api/v1/profile/identities/p2')
    expect((put?.body as { label: string }).label).toBe('Work 2')
  })

  it('shows the problem the server reports for the form', async () => {
    server([], (request) =>
      request.method === 'POST' ? { status: 400, body: { error: 'that address is not a verified address of the GitHub account' } } : undefined,
    )
    const view = mountList()
    await flushPromises()
    await view.get('[data-test="profile-add"]').trigger('click')
    await view.get('[data-test="profile-label-input"]').setValue('X')
    await view.get('[data-test="profile-name-input"]').setValue('X')
    await view.get('[data-test="profile-email-input"]').setValue('x@example.org')
    await view.get('[data-test="profile-form"]').trigger('submit')
    await flushPromises()
    expect(view.get('[data-test="profile-problem"]').text()).toContain('not a verified address')
    expect(view.find('[data-test="profile-form"]').exists()).toBe(true)
  })

  it('lets a GitHub user pick a verified address', async () => {
    server([])
    const view = mountList(true)
    await flushPromises()
    await view.get('[data-test="profile-add"]').trigger('click')
    const select = view.get('[data-test="profile-email-select"]')
    expect(select.findAll('option').map((option) => option.text())).toEqual(['octocat@example.org'])
    expect(view.find('[data-test="profile-email-input"]').exists()).toBe(false)
  })
})

describe('IdentityProfiles signing key state', () => {
  const status = (state: SigningKeyStatus['state'], canRegister: boolean): SigningKeyStatus => ({
    key: KEY,
    fingerprint: 'SHA256:abc',
    state,
    can_register: canRegister,
  })

  it('shows the state and registers the key only on the button', async () => {
    const { requests } = server([status('not_registered', true)], (request) =>
      request.method === 'POST' && request.url === '/api/v1/signing-keys'
        ? { body: { ...status('registered', false) } }
        : undefined,
    )
    const view = mountList(true)
    await flushPromises()
    expect(view.get('[data-test="profile-key-state"]').text()).toBe('Not registered at GitHub')
    // Looking at the state added nothing.
    expect(requests.some((r) => r.method === 'POST')).toBe(false)
    await view.get('[data-test="profile-register-key"]').trigger('click')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST')
    expect(post?.body).toEqual({ key: KEY, profile_id: 'p2' })
  })

  it('says so when the key is registered already', async () => {
    server([status('registered', false)])
    const view = mountList(true)
    await flushPromises()
    expect(view.get('[data-test="profile-key-state"]').text()).toBe('Registered at GitHub')
    expect(view.find('[data-test="profile-register-key"]').exists()).toBe(false)
  })

  it('shows the manual steps when the state is not available', async () => {
    server([status('unavailable', false)])
    const view = mountList(true)
    await flushPromises()
    expect(view.get('[data-test="profile-key-state"]').text()).toBe('Not available')
    expect(view.get('[data-test="profile-key-manual"]').text()).toContain('write:ssh_signing_key')
    expect(view.find('[data-test="profile-register-key"]').exists()).toBe(false)
  })

  it('shows the reason GitHub gives for a refused key', async () => {
    server([status('not_registered', true)], (request) =>
      request.method === 'POST' ? { status: 422, body: { error: 'GitHub refuses the key: key is already in use' } } : undefined,
    )
    const view = mountList(true)
    await flushPromises()
    await view.get('[data-test="profile-register-key"]').trigger('click')
    await flushPromises()
    expect(errors.map((notice) => notice.message)).toEqual(['GitHub refuses the key: key is already in use'])
  })

  it('works without the state: the list stays', async () => {
    stubFetch(() => ({ status: 500, body: { error: 'boom' } }))
    const view = mountList(false)
    await flushPromises()
    expect(view.findAll('[data-test="profile-row"]')).toHaveLength(2)
    expect(view.find('[data-test="profile-key-state"]').exists()).toBe(false)
    expect(errors).toHaveLength(0)
  })

  it('is in German', async () => {
    setLocale('de-DE')
    server([status('not_registered', true)])
    const view = mountList(true)
    await flushPromises()
    expect(view.get('[data-test="profile-key-state"]').text()).toBe('Bei GitHub nicht registriert')
    expect(view.get('[data-test="profile-register-key"]').text()).toContain('zu meinem GitHub-Konto')
  })
})
