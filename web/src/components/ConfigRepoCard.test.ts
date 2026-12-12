import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { ConfigOverview } from '../api/types'
import { setLocale } from '../i18n'
import { confirmation } from '../lib/confirm'
import { clearErrors } from '../state'
import { stubFetch, type Recorded } from '../test/fetch'
import ConfigRepoCard from './ConfigRepoCard.vue'

const empty: ConfigOverview = {
  repository: '',
  active: null,
  previous: null,
  candidates: [],
  checked_at: null,
  check_error: '',
  check_error_kind: '',
  history: [],
  tags_truncated: false,
  syncing: false,
}

const named: ConfigOverview = { ...empty, repository: 'acme/config' }

let wrapper: VueWrapper | null = null
let seen: Recorded[] = []

async function mountCard(start: ConfigOverview, put: (name: string) => { status?: number; body: unknown }): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    if (request.url === '/api/v1/knowledge/config' && request.method === 'GET') return { body: start }
    if (request.url === '/api/v1/github/repositories') {
      return { body: { repositories: [{ name: 'acme/config', default_branch: 'main', private: true, archived: false, added: true }], truncated: false } }
    }
    if (request.url === '/api/v1/knowledge/config/repository' && request.method === 'PUT') {
      return put(String((request.body as { repository: string }).repository))
    }
    if (request.url === '/api/v1/knowledge/config/repository' && request.method === 'DELETE') return { status: 204 }
    return { status: 404, body: { error: 'not found' } }
  })
  seen = stub.requests
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push('/en-US/profile')
  wrapper = mount(ConfigRepoCard, { attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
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
  document.body.innerHTML = ''
})

describe('ConfigRepoCard', () => {
  it('offers the picker and the name field while no repository is named', async () => {
    const view = await mountCard(empty, () => ({ body: named }))
    expect(view.get('[data-test="config-repo-none"]').text()).toBe('No configuration repository named yet.')
    expect(view.find('[data-test="repo-search"]').exists()).toBe(true)
    expect((view.get('[data-test="config-repo-save"]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('fills the name from the picker and saves it', async () => {
    const view = await mountCard(empty, () => ({ body: named }))
    await view.get('[data-test="repo-option"]').trigger('click')
    expect((view.get('[data-test="config-repo-name"]').element as HTMLInputElement).value).toBe('acme/config')
    await view.get('[data-test="config-repo-form"]').trigger('submit')
    await flushPromises()
    const put = seen.find((r) => r.method === 'PUT')
    expect(put?.body).toEqual({ repository: 'acme/config' })
    expect(view.get('[data-test="config-repo-current"]').text()).toBe('Repository: acme/config')
    expect(view.find('[data-test="config-repo-form"]').exists()).toBe(false)
    expect(view.get('[data-test="config-repo-versions"]').attributes('href')).toBe('/en-US/knowledge/config')
  })

  it('says that GitHub does not show the repository to the token and keeps the name field', async () => {
    const view = await mountCard(empty, () => ({
      status: 422,
      body: { error: 'GitHub does not show this repository to your token', msg: { key: 'err.configRepoUnreachable', params: { repository: 'acme/hidden' } } },
    }))
    await view.get('[data-test="config-repo-name"]').setValue('acme/hidden')
    await view.get('[data-test="config-repo-form"]').trigger('submit')
    await flushPromises()
    expect(view.get('[data-test="config-repo-failure"]').text()).toBe('GitHub does not show acme/hidden to your token.')
    expect(view.find('[data-test="config-repo-form"]').exists()).toBe(true)
  })

  it('asks before another repository replaces the named one', async () => {
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
    const view = await mountCard(named, () => ({ body: { ...named, repository: 'acme/other' } }))
    await view.get('[data-test="config-repo-change"]').trigger('click')
    await view.get('[data-test="config-repo-name"]').setValue('acme/other')
    await view.get('[data-test="config-repo-form"]').trigger('submit')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(seen.some((r) => r.method === 'PUT')).toBe(false)

    confirm.mockResolvedValue(true)
    await view.get('[data-test="config-repo-form"]').trigger('submit')
    await flushPromises()
    expect(seen.find((r) => r.method === 'PUT')?.body).toEqual({ repository: 'acme/other' })
  })

  it('removes the repository after a confirmation', async () => {
    vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
    const view = await mountCard(named, () => ({ body: named }))
    await view.get('[data-test="config-repo-remove"]').trigger('click')
    await flushPromises()
    expect(seen.some((r) => r.method === 'DELETE' && r.url === '/api/v1/knowledge/config/repository')).toBe(true)
  })
})
