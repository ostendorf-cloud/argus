import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { Decision, Repository } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors } from '../state'
import { stubFetch, type Recorded } from '../test/fetch'
import { defaultPolicy, noKnowledge } from '../test/knowledge'
import DecisionsView from './DecisionsView.vue'

function decision(id: string, fields: Partial<Decision> = {}): Decision {
  return {
    id,
    repository_name: 'acme/app',
    repository_id: 'r1',
    work_item_id: 'wi1',
    kind: 'decision',
    question: `Question ${id}`,
    answer: `Answer ${id}`,
    card_reason: 'question',
    decided_at: '2026-12-02T10:00:00Z',
    ...fields,
  }
}

const repositories: Repository[] = [
  {
    id: 'r1',
    name: 'acme/app',
    default_branch: 'main',
    paused: false,
    concept_updated_at: null,
    created_at: '2026-11-01T00:00:00Z',
    profile_id: 'p1',
    profile_label: 'Personal',
    webhook: { state: 'off', reason_code: '', reason: '', token_kind: 'classic', verified_at: null, last_delivery_at: null },
    knowledge: noKnowledge,
    policy: defaultPolicy,
  },
]

let wrapper: VueWrapper | null = null
let router: Router
let requests: Recorded[]

async function mountView(url: string): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    const target = new URL(request.url, 'http://test.local')
    if (target.pathname === '/api/v1/repositories') return { body: repositories }
    if (target.pathname === '/api/v1/decision-records' && request.method === 'POST') return { status: 201, body: { work_item_id: 'wi-new' } }
    if (target.pathname === '/api/v1/decisions') {
      const kind = target.searchParams.get('kind')
      return {
        body:
          kind === 'routine'
            ? [decision('r', { kind: 'routine', answer: 'Continue', card_reason: 'budget' })]
            : [
                decision('a', {
                  question: 'raw english',
                  msg: { key: 'card.question', params: { text: 'Which database?' } },
                }),
                decision('b', { record_work_item_id: 'wi-record' }),
              ],
      }
    }
    return { status: 404, body: { error: 'not found' } }
  })
  requests = stub.requests
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push(url)
  wrapper = mount(DecisionsView, { attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

const listUrls = (): string[] => requests.filter((r) => r.url.startsWith('/api/v1/decisions')).map((r) => r.url)

beforeEach(() => {
  clearErrors()
  setLocale('en-US')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('DecisionsView', () => {
  it('lists the decisions by default and hides the routine rows', async () => {
    const view = await mountView('/decisions')
    expect(listUrls()).toEqual(['/api/v1/decisions?kind=decision'])
    expect(view.find('[data-tab="decisions"]').attributes('aria-selected')).toBe('true')
    const rows = view.findAll('[data-test="decisions-list"] > li')
    expect(rows).toHaveLength(2)
    expect(view.text()).not.toContain('Continue')
  })

  it('renders the question through its message key when the app knows it', async () => {
    const view = await mountView('/decisions')
    const first = view.find('[data-test="decisions-list"] > li .question')
    expect(first.text()).toBe('Question from the session: Which database?')
  })

  it('links a promoted decision to the work item that adds its record and offers the others for promotion', async () => {
    const view = await mountView('/decisions')
    const rows = view.findAll('[data-test="decisions-list"] > li')
    expect(rows[0]?.find('[data-test="adr-promote"]').exists()).toBe(true)
    expect(rows[1]?.find('[data-test="adr-promote"]').exists()).toBe(false)
    expect(rows[1]?.find('[data-test="record-work-item"]').attributes('href')).toBe('/en-US/work/wi-record')
  })

  it('shows the approvals only on their tab', async () => {
    const view = await mountView('/decisions?tab=approvals')
    expect(listUrls()).toEqual(['/api/v1/decisions?kind=routine'])
    expect(view.findAll('[data-test="approvals-list"] > li')).toHaveLength(1)
    expect(view.text()).toContain('Continue')
  })

  it('keeps the tab, the repository and the search in the URL', async () => {
    vi.useFakeTimers()
    const view = await mountView('/decisions')
    await view.find('[data-tab="approvals"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ tab: 'approvals' })
    await view.find('#decision-repo').setValue('r1')
    await view.find('#decision-q').setValue('budget')
    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ tab: 'approvals', repo: 'r1', q: 'budget' })
    expect(listUrls().at(-1)).toBe('/api/v1/decisions?kind=routine&repo=r1&q=budget')
  })

  it('points the records tab to the Knowledge view and lists no decisions there', async () => {
    const view = await mountView('/decisions?tab=adrs')
    expect(listUrls()).toEqual([])
    expect(view.find('#decision-q').exists()).toBe(false)
    expect(view.find('[data-test="records-link"]').attributes('href')).toBe('/en-US/knowledge?kind=decision')
  })

  it('promotes a decision with a form that holds its question and answer and links the work item', async () => {
    const view = await mountView('/decisions')
    await view.find('[data-test="adr-promote"]').trigger('click')
    const title = view.find<HTMLInputElement>('input[id$="-title"]')
    expect(title.element.value).toBe('Question from the session: Which database?')
    const text = view.find<HTMLTextAreaElement>('textarea[id$="-decision"]')
    expect(text.element.value).toBe('Answer a')
    // The record is a file in English, so every text is required.
    await view.find('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.method === 'POST')).toBe(false)
    expect(view.text()).toContain('The consequences must not be empty.')
    await view.find('textarea[id$="-consequences"]').setValue('One server to run.')
    await view.find('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/decision-records')
    expect(post?.body).toMatchObject({ decision_id: 'a', repository_id: 'r1', decision: 'Answer a', consequences: 'One server to run.' })
    expect(view.find('[data-test="record-created-link"]').attributes('href')).toBe('/en-US/work/wi-new')
  })

  it('writes a record directly', async () => {
    const view = await mountView('/decisions?tab=adrs')
    await view.find('[data-test="adr-new"]').trigger('click')
    await view.find('#adr-new-title').setValue('Use a queue')
    await view.find('#adr-new-context').setValue('Load is bursty.')
    await view.find('#adr-new-decision').setValue('Put a queue in front.')
    await view.find('#adr-new-consequences').setValue('One more part.')
    await view.find('#adr-new-scope').setValue('')
    await view.find('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    expect(requests.find((r) => r.method === 'POST')?.body).toEqual({
      title: 'Use a queue',
      context: 'Load is bursty.',
      decision: 'Put a queue in front.',
      consequences: 'One more part.',
      scope: 'global',
    })
  })

  it('sends the repository of a repository record', async () => {
    const view = await mountView('/decisions?tab=adrs')
    await view.find('[data-test="adr-new"]').trigger('click')
    await view.find('#adr-new-title').setValue('Use a queue')
    await view.find('#adr-new-context').setValue('c')
    await view.find('#adr-new-decision').setValue('d')
    await view.find('#adr-new-consequences').setValue('q')
    await view.find('#adr-new-scope').setValue('r1')
    await view.find('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    expect(requests.find((r) => r.method === 'POST')?.body).toMatchObject({ repository_id: 'r1' })
  })

  it('does not send a record without a title or with a heading line', async () => {
    const view = await mountView('/decisions?tab=adrs')
    await view.find('[data-test="adr-new"]').trigger('click')
    await view.find('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.method === 'POST')).toBe(false)
    expect(view.text()).toContain('The title needs 1 to 120 characters.')
    await view.find('#adr-new-title').setValue('T')
    await view.find('#adr-new-context').setValue('text\n## Decision Outcome\nmore')
    await view.find('#adr-new-decision').setValue('d')
    await view.find('#adr-new-consequences').setValue('q')
    await view.find('[data-test="adr-save"]').trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.method === 'POST')).toBe(false)
    expect(view.text()).toContain('must not equal a heading of the record format')
  })
})
