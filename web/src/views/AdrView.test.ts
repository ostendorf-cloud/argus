import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { ADR } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch, type Recorded, type Reply } from '../test/fetch'
import AdrView from './AdrView.vue'

function adr(fields: Partial<ADR> = {}): ADR {
  return {
    id: 'a1',
    number: 3,
    scope: 'repository',
    repository_id: 'r1',
    repository_name: 'acme/app',
    title: 'Use a queue',
    status: 'accepted',
    context: 'Load is **bursty**.',
    decision: 'Put a queue in front.',
    consequences: '',
    work_item_id: 'wi1',
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    events: [{ at: '2026-12-01T00:00:00Z', status: 'accepted' }],
    ...fields,
  }
}

let wrapper: VueWrapper | null = null
let router: Router
let requests: Recorded[]

async function mountView(stored: ADR, onWrite?: (request: Recorded) => Reply | undefined): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    const target = new URL(request.url, 'http://test.local')
    if (target.pathname === '/api/v1/repositories') {
      return { body: [{ id: 'r1', name: 'acme/app', default_branch: 'main', paused: false, concept_updated_at: null, created_at: '2026-11-01T00:00:00Z' }] }
    }
    if (request.method !== 'GET') {
      const reply = onWrite?.(request)
      if (reply) return reply
    }
    if (target.pathname === `/api/v1/adrs/${stored.id}`) return { body: stored }
    return { status: 404, body: { error: 'not found' } }
  })
  requests = stub.requests
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push('/')
  wrapper = mount(AdrView, { props: { id: stored.id }, attachTo: document.body, global: { plugins: [router] } })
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

describe('AdrView', () => {
  it('shows the number, the status, the scope and the Markdown sections', async () => {
    const view = await mountView(adr())
    expect(view.text()).toContain('ADR-0003 Use a queue')
    expect(view.find('[data-test="adr-status"]').text()).toBe('Accepted')
    expect(view.text()).toContain('acme/app')
    expect(view.find('[data-test="adr-context"] strong').text()).toBe('bursty')
    expect(view.find('[data-test="adr-decision"]').text()).toContain('Put a queue in front.')
    expect(view.find('[data-test="adr-consequences"]').exists()).toBe(false)
    expect(view.find('[data-test="adr-history"]').text()).toContain('Accepted')
  })

  it('links the source work item by its title', async () => {
    const view = await mountView(adr({ work_item_title: 'Make it faster' }))
    const link = view.find('a[href="/en-US/work/wi1"]')
    expect(link.text()).toBe('Make it faster')
  })

  it('shows a deleted source as text without a link', async () => {
    const view = await mountView(adr({ work_item_deleted: true }))
    expect(view.find('[data-test="adr-source-deleted"]').text()).toBe('deleted work item')
    expect(view.find('a[href*="/work/"]').exists()).toBe(false)
  })

  it('names a global record as global', async () => {
    const view = await mountView(adr({ scope: 'global', repository_id: '', repository_name: '' }))
    expect(view.text()).toContain('Global')
  })

  it('offers accept, reject and edit for a proposed record', async () => {
    const view = await mountView(adr({ status: 'proposed' }), (request) =>
      request.url.endsWith('/accept') ? { body: adr({ status: 'accepted' }) } : undefined,
    )
    expect(view.find('[data-test="adr-supersede"]').exists()).toBe(false)
    await view.find('[data-test="adr-accept"]').trigger('click')
    await flushPromises()
    expect(requests.find((r) => r.method === 'POST')?.url).toBe('/api/v1/adrs/a1/accept')
    expect(view.find('[data-test="adr-status"]').text()).toBe('Accepted')
    expect(view.find('[data-test="adr-accept"]').exists()).toBe(false)
  })

  it('does not let an accepted record change its decision, only its title', async () => {
    const view = await mountView(adr(), () => ({ body: adr({ title: 'Use a durable queue' }) }))
    expect(view.find('[data-test="adr-edit"]').exists()).toBe(false)
    expect(view.text()).toContain('A new record replaces it.')
    await view.find('[data-test="adr-fix-title"]').trigger('click')
    await view.find('#adr-title-fix').setValue('Use a durable queue')
    await view.find('[data-test="adr-title-save"]').trigger('click')
    await flushPromises()
    const patch = requests.find((r) => r.method === 'PATCH')
    expect(patch?.body).toEqual({ title: 'Use a durable queue' })
    expect(view.text()).toContain('ADR-0003 Use a durable queue')
  })

  it('replaces an accepted record with a new one of the same scope', async () => {
    const view = await mountView(adr(), () => ({ body: adr({ id: 'a2', number: 4 }) }))
    await view.find('[data-test="adr-supersede"]').trigger('click')
    const scope = view.find<HTMLSelectElement>('#adr-supersede-scope')
    expect(scope.element.value).toBe('r1')
    expect(scope.attributes('disabled')).toBeDefined()
    await view.find('#adr-supersede-decision').setValue('Put a durable queue in front.')
    await view.find('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/adrs')
    expect(post?.body).toMatchObject({ supersedes_id: 'a1', status: 'accepted', repository_id: 'r1', decision: 'Put a durable queue in front.' })
    expect(router.currentRoute.value.path).toBe('/en-US/decisions/adrs/a2')
  })

  it('links the record that replaced it', async () => {
    const view = await mountView(adr({ status: 'superseded', superseded_by_id: 'a9' }))
    expect(view.find('[data-test="adr-superseded-by"] a').attributes('href')).toBe('/en-US/decisions/adrs/a9')
    expect(view.find('[data-test="adr-supersede"]').exists()).toBe(false)
  })

  it('shows the error of the server', async () => {
    const view = await mountView(adr({ status: 'proposed' }), () => ({
      status: 409,
      body: { error: 'the status of the ADR does not allow this change' },
    }))
    await view.find('[data-test="adr-reject"]').trigger('click')
    await flushPromises()
    expect(errors.length).toBeGreaterThan(0)
  })
})
