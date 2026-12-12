import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import type { Component } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { clearErrors, errors } from '../state'
import { stubFetch } from '../test/fetch'
import ConceptView from './ConceptView.vue'
import ConfigVersionView from './ConfigVersionView.vue'
import DecisionRecordView from './DecisionRecordView.vue'
import DecisionsView from './DecisionsView.vue'
import DevicesView from './DevicesView.vue'
import InboxView from './InboxView.vue'
import KnowledgeView from './KnowledgeView.vue'
import ProfileView from './ProfileView.vue'
import RepositoriesView from './RepositoriesView.vue'
import UsageView from './UsageView.vue'
import WorkItemView from './WorkItemView.vue'
import WorkView from './WorkView.vue'

// Every page that loads data has a loading state, an error state with a retry, and an empty
// state. The empty states of most pages are tested in the test of the page. This file holds
// the error state of all of them.
const pages: [string, Component, Record<string, unknown>][] = [
  ['inbox', InboxView, {}],
  ['devices', DevicesView, {}],
  ['usage', UsageView, {}],
  ['knowledge', KnowledgeView, {}],
  ['repositories', RepositoriesView, {}],
  ['work', WorkView, {}],
  ['decisions', DecisionsView, {}],
  ['concept', ConceptView, { id: 'repo1' }],
  ['decision record', DecisionRecordView, { id: 'rec1' }],
  ['configuration', ConfigVersionView, {}],
  ['work item', WorkItemView, { id: 'wi1' }],
  ['profile', ProfileView, {}],
]

let wrapper: VueWrapper | null = null

async function open(component: Component, props: Record<string, unknown>): Promise<VueWrapper> {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }],
  })
  await router.push('/')
  wrapper = mount(component, { attachTo: document.body, props, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

beforeEach(() => clearErrors())

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('error state', () => {
  it.each(pages)('%s shows a retry when the first load fails', async (_name, component, props) => {
    const server = stubFetch(() => ({ status: 500, body: { error: 'the store is down' } }))
    const view = await open(component, props)
    const failed = view.find('[data-test="load-failed"]')
    expect(failed.exists()).toBe(true)
    expect(failed.text()).toContain('Try again')
    // The text of the failure is in the banner state, the page itself shows no skeleton.
    expect(errors.length).toBeGreaterThan(0)
    expect(view.find('[role="status"]').exists()).toBe(false)

    const before = server.requests.length
    await view.get('[data-test="load-retry"]').trigger('click')
    await flushPromises()
    expect(server.requests.length).toBeGreaterThan(before)
  })

  it('shows the page after a retry that works', async () => {
    let down = true
    stubFetch(() => (down ? { status: 503, body: { error: 'down' } } : { body: [] }))
    const view = await open(InboxView, {})
    expect(view.find('[data-test="load-failed"]').exists()).toBe(true)
    down = false
    await view.get('[data-test="load-retry"]').trigger('click')
    await flushPromises()
    expect(view.find('[data-test="load-failed"]').exists()).toBe(false)
    expect(view.find('[data-test="empty"]').exists()).toBe(true)
  })
})

describe('empty state', () => {
  const device = { id: 'd1', name: 'studio', revoked: false }
  const repository = { id: 'r1', name: 'acme/app' }

  it('the inbox says what to do next', async () => {
    stubFetch((request) => ({ body: request.url.endsWith('/devices') ? [device] : request.url.endsWith('/repositories') ? [repository] : [] }))
    const view = await open(InboxView, {})
    expect(view.get('[data-test="empty"]').text()).toContain('Look at the work')
  })

  it('the inbox of a new installation leads to a device first', async () => {
    stubFetch(() => ({ body: [] }))
    const view = await open(InboxView, {})
    expect(view.get('[data-test="empty"]').text()).toContain('add a device')
    expect(view.find('[data-test="next-device"]').exists()).toBe(true)
  })

  it('the inbox leads to a repository once a device exists, and a revoked device does not count', async () => {
    const revoked = { ...device, revoked: true }
    const server = stubFetch((request) => ({ body: request.url.endsWith('/devices') ? [revoked] : [] }))
    const view = await open(InboxView, {})
    expect(view.find('[data-test="next-device"]').exists()).toBe(true)
    server.requests.length = 0
    wrapper?.unmount()
    stubFetch((request) => ({ body: request.url.endsWith('/devices') ? [device] : [] }))
    const next = await open(InboxView, {})
    expect(next.find('[data-test="next-device"]').exists()).toBe(false)
    expect(next.get('[data-test="next-repository"]').text()).toContain('Add repository')
  })
})
