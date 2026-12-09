import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { IdentityProfile, Profile, Repository } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch, type Reply } from '../test/fetch'
import RepositoriesView from './RepositoriesView.vue'

function repository(id: string, name: string, profileId = 'p1'): Repository {
  return {
    id,
    name,
    default_branch: 'main',
    paused: false,
    concept_updated_at: null,
    created_at: '2026-12-01T00:00:00Z',
    profile_id: profileId,
    profile_label: profileId === 'p1' ? 'Personal' : 'Work',
  }
}

function identity(id: string, label: string, isDefault: boolean): IdentityProfile {
  return {
    id,
    label,
    git_name: 'Ada',
    git_email: `${id}@example.org`,
    signing_key: '',
    fingerprint: '',
    default: isDefault,
    confirmed: true,
    repositories: 0,
  }
}

// The Work profile comes first in the list on purpose: the default is not the first entry.
const profile: Profile = {
  git_name: 'Ada',
  git_email: 'p1@example.org',
  token: null,
  profiles: [identity('p2', 'Work', false), identity('p1', 'Personal', true)],
}

let wrapper: VueWrapper | null = null

function mountView(): VueWrapper {
  wrapper = mount(RepositoriesView, {
    attachTo: document.body,
    global: { components: { RouterLink: RouterLinkStub } },
  })
  return wrapper
}

/** A fake server with a list of repositories. The delete answer can be overridden. */
function server(onDelete: () => Reply | undefined = () => undefined) {
  let repositories = [repository('r1', 'acme/app'), repository('r2', 'acme/site')]
  return stubFetch((request) => {
    if (request.method === 'GET' && request.url === '/api/v1/repositories') return { body: repositories }
    if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
    const match = /^\/api\/v1\/repositories\/([^/]+)$/.exec(request.url)
    if (request.method === 'DELETE' && match) {
      const override = onDelete()
      if (override) return override
      repositories = repositories.filter((r) => r.id !== match[1])
      return { status: 204 }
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

describe('RepositoriesView add', () => {
  function addServer(list: Reply) {
    return stubFetch((request) => {
      if (request.method === 'GET' && request.url === '/api/v1/repositories') return { body: [] }
      if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
      if (request.url.startsWith('/api/v1/github/repositories')) return list
      if (request.method === 'POST' && request.url === '/api/v1/repositories') {
        return { body: repository('r9', (request.body as { name: string }).name) }
      }
      return { status: 404, body: { error: 'not found' } }
    })
  }

  it('fills the name and the default branch from a picked repository', async () => {
    const { requests } = addServer({
      body: {
        repositories: [
          { name: 'acme/app', default_branch: 'trunk', private: false, archived: false, added: false },
        ],
        truncated: false,
      },
    })
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    await view.get('[data-test="repo-option"]').trigger('click')
    expect((view.get('#repo-name').element as HTMLInputElement).value).toBe('acme/app')
    expect((view.get('#repo-branch').element as HTMLInputElement).value).toBe('trunk')

    await view.get('form').trigger('submit')
    await flushPromises()
    const posts = requests.filter((r) => r.method === 'POST')
    expect(posts).toHaveLength(1)
    // The default profile is preselected, although it is the second entry of the list.
    expect(posts[0]?.body).toEqual({ name: 'acme/app', default_branch: 'trunk', profile_id: 'p1' })
  })

  it('offers the profiles with the default preselected and sends the chosen one', async () => {
    const { requests } = addServer({ body: { repositories: [], truncated: false } })
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    const select = view.get('[data-test="new-repository-profile"]')
    expect(select.findAll('option').map((option) => option.text())).toEqual(['Work', 'Personal (default)'])
    expect((select.element as HTMLSelectElement).value).toBe('p1')
    await select.setValue('p2')
    await view.get('#repo-name').setValue('acme/typed')
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST')[0]?.body).toEqual({ name: 'acme/typed', default_branch: '', profile_id: 'p2' })
  })

  it('changes the profile of a repository from its row', async () => {
    const { requests } = stubFetch((request) => {
      if (request.url === '/api/v1/repositories') return { body: [repository('r1', 'acme/app')] }
      if (request.url === '/api/v1/profile') return { body: profile }
      if (request.method === 'PATCH' && request.url === '/api/v1/repositories/r1') {
        return { body: repository('r1', 'acme/app', 'p2') }
      }
      return { status: 404, body: { error: 'not found' } }
    })
    const view = mountView()
    await flushPromises()
    const select = view.get('[data-test="repository-profile"]')
    expect((select.element as HTMLSelectElement).value).toBe('p1')
    await select.setValue('p2')
    await flushPromises()
    const patches = requests.filter((r) => r.method === 'PATCH')
    expect(patches).toHaveLength(1)
    expect(patches[0]?.body).toEqual({ profile_id: 'p2' })
    expect(errors).toHaveLength(0)
  })

  it('still adds a typed name when GitHub fails', async () => {
    const { requests } = addServer({ status: 502, body: { error: 'GitHub did not list the repositories: boom' } })
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    expect(view.get('[data-test="picker-failure"]').text()).toContain('boom')
    await view.get('#repo-name').setValue('acme/typed')
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST')[0]?.body).toEqual({ name: 'acme/typed', default_branch: '', profile_id: 'p1' })
    expect(errors).toHaveLength(0)
  })
})

describe('RepositoriesView remove', () => {
  it('removes only after a confirm and refreshes the list', async () => {
    const { requests } = server()
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    const view = mountView()
    await flushPromises()
    expect(view.findAll('[data-test="remove-repository"]')).toHaveLength(2)

    await view.findAll('[data-test="remove-repository"]')[0]?.trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(requests.some((r) => r.method === 'DELETE')).toBe(false)

    confirm.mockReturnValue(true)
    await view.findAll('[data-test="remove-repository"]')[0]?.trigger('click')
    await flushPromises()
    const deletes = requests.filter((r) => r.method === 'DELETE')
    expect(deletes).toHaveLength(1)
    expect(deletes[0]?.url).toBe('/api/v1/repositories/r1')
    expect(deletes[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(view.findAll('[data-test="remove-repository"]')).toHaveLength(1)
    expect(view.text()).not.toContain('acme/app')
    expect(errors).toHaveLength(0)
  })

  it('shows the error of the server and keeps the repository on a 409', async () => {
    const text = 'the repository has work items that are not finished, finish or cancel them first'
    server(() => ({ status: 409, body: { error: text } }))
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const view = mountView()
    await flushPromises()

    await view.findAll('[data-test="remove-repository"]')[0]?.trigger('click')
    await flushPromises()
    expect(errors.map((notice) => notice.message)).toEqual([text])
    expect(view.findAll('[data-test="remove-repository"]')).toHaveLength(2)
  })
})
