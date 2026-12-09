import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { GitHubRepository } from '../api/types'
import { setLocale } from '../i18n'
import { stubFetch, type Reply } from '../test/fetch'
import RepositoryPicker from './RepositoryPicker.vue'

function offered(name: string, extra: Partial<GitHubRepository> = {}): GitHubRepository {
  return { name, default_branch: 'main', private: false, archived: false, added: false, ...extra }
}

const list = [
  offered('acme/app'),
  offered('acme/old', { archived: true, default_branch: 'master' }),
  offered('acme/site', { added: true }),
  offered('other/tool', { private: true, default_branch: 'trunk' }),
]

let wrapper: VueWrapper | null = null

async function mountPicker(reply: Reply = { body: { repositories: list, truncated: false } }) {
  const stub = stubFetch(() => reply)
  wrapper = mount(RepositoryPicker, { attachTo: document.body })
  await flushPromises()
  return { view: wrapper, ...stub }
}

beforeEach(() => setLocale('en'))

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('RepositoryPicker', () => {
  it('loads the list once and shows every entry with its marks', async () => {
    const { view, requests } = await mountPicker()
    expect(requests.map((r) => r.url)).toEqual(['/api/v1/github/repositories'])
    const options = view.findAll('[data-test="repo-option"]')
    expect(options).toHaveLength(4)
    expect(options[1]?.text()).toContain('Archived')
    expect(options[2]?.text()).toContain('Added')
    expect(options[3]?.text()).toContain('Private')
    expect(options[1]?.attributes('aria-disabled')).toBe('true')
    expect(options[2]?.attributes('aria-disabled')).toBe('true')
    expect(options[0]?.attributes('aria-disabled')).toBe('false')
  })

  it('filters as you type', async () => {
    const { view } = await mountPicker()
    await view.get('[data-test="repo-search"]').setValue('TOOL')
    const options = view.findAll('[data-test="repo-option"]')
    expect(options.map((o) => o.text())).toEqual([expect.stringContaining('other/tool')])
    await view.get('[data-test="repo-search"]').setValue('nothing')
    expect(view.findAll('[data-test="repo-option"]')).toHaveLength(0)
    expect(view.text()).toContain('No repository matches')
  })

  it('picks with a click and reports name and default branch', async () => {
    const { view } = await mountPicker()
    await view.findAll('[data-test="repo-option"]')[3]?.trigger('click')
    expect(view.emitted('pick')).toEqual([[list[3]]])
  })

  it('cannot pick an archived or an added repository', async () => {
    const { view } = await mountPicker()
    await view.findAll('[data-test="repo-option"]')[1]?.trigger('click')
    await view.findAll('[data-test="repo-option"]')[2]?.trigger('click')
    expect(view.emitted('pick')).toBeUndefined()
  })

  it('lets a repository that Argus has be picked when the form allows it, but never an archived one', async () => {
    stubFetch(() => ({ body: { repositories: list, truncated: false } }))
    wrapper = mount(RepositoryPicker, { attachTo: document.body, props: { allowAdded: true } })
    await flushPromises()
    const options = wrapper.findAll('[data-test="repo-option"]')
    expect(options[2]?.attributes('aria-disabled')).toBe('false')
    await options[1]?.trigger('click')
    await options[2]?.trigger('click')
    expect(wrapper.emitted('pick')).toEqual([[list[2]]])
  })

  it('works with the keyboard and skips entries that cannot be picked', async () => {
    const { view } = await mountPicker()
    const input = view.get('[data-test="repo-search"]')
    // The first entry that can be picked is active at the start.
    expect(input.attributes('aria-activedescendant')).toBe('repo-picker-list-0')
    await input.trigger('keydown', { key: 'ArrowDown' })
    expect(input.attributes('aria-activedescendant')).toBe('repo-picker-list-3')
    await input.trigger('keydown', { key: 'ArrowDown' })
    expect(input.attributes('aria-activedescendant')).toBe('repo-picker-list-0')
    await input.trigger('keydown', { key: 'ArrowUp' })
    expect(input.attributes('aria-activedescendant')).toBe('repo-picker-list-3')
    await input.trigger('keydown', { key: 'Enter' })
    expect(view.emitted('pick')).toEqual([[list[3]]])
  })

  it('clears the search on Escape and keeps the event from the dialog', async () => {
    const { view } = await mountPicker()
    const input = view.get('[data-test="repo-search"]')
    await input.setValue('acme')
    const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    const stop = vi.spyOn(event, 'stopPropagation')
    input.element.dispatchEvent(event)
    await flushPromises()
    expect(stop).toHaveBeenCalled()
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('reloads with refresh=1', async () => {
    const { view, requests } = await mountPicker()
    await view.get('[data-test="repo-reload"]').trigger('click')
    await flushPromises()
    expect(requests.map((r) => r.url)).toEqual([
      '/api/v1/github/repositories',
      '/api/v1/github/repositories?refresh=1',
    ])
  })

  it('says so when the list is cut', async () => {
    const { view } = await mountPicker({ body: { repositories: list, truncated: true } })
    expect(view.text()).toContain('1000')
  })

  it('shows the reason and keeps the form usable when GitHub fails', async () => {
    const { view } = await mountPicker({ status: 502, body: { error: 'GitHub did not list the repositories: Bad credentials' } })
    expect(view.get('[data-test="picker-failure"]').text()).toContain('Bad credentials')
    expect(view.findAll('[data-test="repo-option"]')).toHaveLength(0)
    expect(view.get('[data-test="repo-reload"]').attributes('disabled')).toBeUndefined()
  })
})
