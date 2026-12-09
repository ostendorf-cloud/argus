import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { DecisionRecord } from '../api/types'
import { setLocale } from '../i18n'
import { createAppRouter } from '../router'
import { clearErrors } from '../state'
import { stubFetch, type Recorded } from '../test/fetch'
import DecisionRecordView from './DecisionRecordView.vue'

function record(fields: Partial<DecisionRecord> = {}): DecisionRecord {
  return {
    id: 'a1',
    scope: 'repository',
    repository_id: 'r1',
    repository_name: 'acme/app',
    number: 3,
    title: 'Use a queue',
    status: 'accepted',
    superseded_by: 0,
    date: '2026-12-01',
    summary: 'Put a queue in front.',
    body: '# Use a queue\n\n## Context and Problem Statement\n\nLoad is **bursty**.\n\n## Decision Outcome\n\nPut a queue in front.\n\n### Consequences\n\nOne more part.\n',
    path: 'docs/decisions/0003-use-a-queue.md',
    source_url: 'https://github.com/acme/app/blob/3f9c1d2a8b7e/docs/decisions/0003-use-a-queue.md',
    version: '3f9c1d2a8b7e',
    problem: '',
    duplicate: false,
    ...fields,
  }
}

let wrapper: VueWrapper | null = null
let router: Router
let requests: Recorded[]

async function mountView(stored: DecisionRecord): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    const target = new URL(request.url, 'http://test.local')
    if (target.pathname === '/api/v1/repositories') {
      return { body: [{ id: 'r1', name: 'acme/app', default_branch: 'main', paused: false, concept_updated_at: null, created_at: '2026-11-01T00:00:00Z' }] }
    }
    if (request.method === 'POST' && target.pathname === '/api/v1/decision-records') return { status: 201, body: { work_item_id: 'wi-new' } }
    if (target.pathname === `/api/v1/decision-records/${stored.id}`) return { body: stored }
    return { status: 404, body: { error: 'not found' } }
  })
  requests = stub.requests
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push('/')
  wrapper = mount(DecisionRecordView, { props: { id: stored.id }, attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  clearErrors()
  setLocale('en-US')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('DecisionRecordView', () => {
  it('shows the number, the status, the scope and the text of the file', async () => {
    const view = await mountView(record())
    expect(view.text()).toContain('ADR-0003 Use a queue')
    expect(view.find('[data-test="record-status"]').text()).toBe('Accepted')
    expect(view.text()).toContain('acme/app')
    expect(view.find('[data-test="record-body"] strong').text()).toBe('bursty')
    expect(view.text()).toContain('Put a queue in front.')
    // The title stands in the header, so the body does not repeat it.
    expect(view.find('[data-test="record-body"] h1').exists()).toBe(false)
  })

  it('links the file at GitHub and shows a link elsewhere as text', async () => {
    const view = await mountView(record())
    const link = view.get('[data-test="record-source"]')
    expect(link.attributes('href')).toBe('https://github.com/acme/app/blob/3f9c1d2a8b7e/docs/decisions/0003-use-a-queue.md')
    expect(link.attributes('rel')).toContain('noopener')
    view.unmount()
    wrapper = null
    const hostile = await mountView(record({ source_url: 'javascript:alert(1)' }))
    expect(hostile.find('[data-test="record-source"]').exists()).toBe(false)
    expect(hostile.find('[href^="javascript"]').exists()).toBe(false)
    expect(hostile.text()).toContain('docs/decisions/0003-use-a-queue.md')
  })

  it('links the record that replaced this one', async () => {
    const view = await mountView(record({ status: 'superseded', superseded_by: 5, superseded_by_id: 'a5' }))
    expect(view.find('[data-test="record-superseded-by"] a').attributes('href')).toBe('/en-US/knowledge/decisions/a5')
    expect(view.find('[data-test="record-supersede"]').exists()).toBe(false)
  })

  it('names the number of a replacing record that the index does not hold', async () => {
    const view = await mountView(record({ status: 'superseded', superseded_by: 5 }))
    expect(view.find('[data-test="record-superseded-by"]').text()).toContain('ADR-0005')
    expect(view.find('[data-test="record-superseded-by"] a').exists()).toBe(false)
  })

  it('shows the problem of a file as text and offers no replacement', async () => {
    const view = await mountView(record({ status: '', body: '', problem: '<b>no front matter</b>', duplicate: true }))
    expect(view.find('[data-test="record-problem"]').text()).toContain('<b>no front matter</b>')
    expect(view.find('[data-test="record-problem"] b').exists()).toBe(false)
    expect(view.find('[data-test="record-duplicate"]').exists()).toBe(true)
    expect(view.find('[data-test="record-supersede"]').exists()).toBe(false)
  })

  it('has no button that changes the text of the record', async () => {
    const view = await mountView(record({ status: 'proposed' }))
    expect(view.find('[data-test="adr-edit"]').exists()).toBe(false)
    expect(view.find('[data-test="adr-accept"]').exists()).toBe(false)
    expect(view.find('[data-test="record-supersede"]').exists()).toBe(false)
  })

  it('replaces an accepted record with a work item that adds a new file', async () => {
    const view = await mountView(record())
    await view.get('[data-test="record-supersede"]').trigger('click')
    // The scope is the scope of the old record.
    expect(view.get<HTMLSelectElement>('#record-supersede-scope').element.disabled).toBe(true)
    await view.get('#record-supersede-title').setValue('Use a stream')
    await view.get('#record-supersede-context').setValue('Queues lose order.')
    await view.get('#record-supersede-decision').setValue('Use a stream.')
    await view.get('#record-supersede-consequences').setValue('A new component.')
    await view.get('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/decision-records')
    expect(post?.body).toEqual({
      title: 'Use a stream',
      context: 'Queues lose order.',
      decision: 'Use a stream.',
      consequences: 'A new component.',
      repository_id: 'r1',
      supersedes: 3,
    })
    expect(view.get('[data-test="record-created-link"]').attributes('href')).toBe('/en-US/work/wi-new')
    expect(view.find('[data-test="record-supersede"]').exists()).toBe(false)
  })

  it('leaves the scope of a global record global', async () => {
    const view = await mountView(record({ scope: 'global', repository_id: '', repository_name: 'acme/config' }))
    await view.get('[data-test="record-supersede"]').trigger('click')
    await view.get('#record-supersede-title').setValue('T')
    await view.get('#record-supersede-context').setValue('c')
    await view.get('#record-supersede-decision').setValue('d')
    await view.get('#record-supersede-consequences').setValue('q')
    await view.get('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    expect(requests.find((r) => r.method === 'POST')?.body).toMatchObject({ scope: 'global', supersedes: 3 })
  })
})

describe('the old address of a record', () => {
  it('redirects to the record in the Knowledge view', async () => {
    const real = createAppRouter(createMemoryHistory())
    await real.push('/en-US/decisions/adrs/abc')
    expect(real.currentRoute.value.path).toBe('/en-US/knowledge/decisions/abc')
    expect(real.currentRoute.value.name).toBe('decision-record')
  })
})
