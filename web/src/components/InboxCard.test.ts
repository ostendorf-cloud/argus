import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Card } from '../api/types'
import { setLocale } from '../i18n'
import { confirmation } from '../lib/confirm'
import { clearErrors } from '../state'
import { stubFetch } from '../test/fetch'
import InboxCard from './InboxCard.vue'

function card(fields: Partial<Card> = {}): Card {
  return {
    id: 'c1',
    work_item_id: 'wi-1',
    work_item_title: 'Make it faster',
    repository_name: 'acme/app',
    reason: 'question',
    question: 'Which database?',
    options: [],
    recommend: 0,
    answer: null,
    opened_at: '2026-12-08T08:00:00Z',
    answered_at: null,
    withdrawn_at: null,
    ...fields,
  }
}

let wrapper: VueWrapper | null = null

function mountCard(c: Card): VueWrapper {
  wrapper = mount(InboxCard, {
    props: { card: c },
    attachTo: document.body,
    global: { components: { RouterLink: RouterLinkStub } },
  })
  return wrapper
}

beforeEach(() => clearErrors())

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('InboxCard text of the server', () => {
  const msg = { key: 'card.overBudget', params: { step: { key: 'step.implement' }, reason: 'token limit' } }
  const stored = 'step implement exceeded its budget: token limit'

  afterEach(() => setLocale('en-US'))

  it('renders the message in the language of the app', () => {
    setLocale('de-DE')
    const w = mountCard(card({ reason: 'budget', question: stored, msg }))
    expect(w.find('.question').text()).toBe('Schritt Umsetzung hat sein Budget überschritten: token limit')
  })

  it('shows the stored text for a card without a message or with an unknown key', () => {
    setLocale('de-DE')
    expect(mountCard(card({ question: stored })).find('.question').text()).toBe(stored)
    wrapper?.unmount()
    expect(mountCard(card({ question: stored, msg: { key: 'card.fromTheFuture' } })).find('.question').text()).toBe(stored)
  })

  it('does not translate the question of a session, which is text', () => {
    setLocale('de-DE')
    const w = mountCard(card({ question: 'Which database?', msg: { key: 'card.question', params: { text: 'Welche Datenbank?' } } }))
    expect(w.find('.question').text()).toBe('Frage der Sitzung: Welche Datenbank?')
  })
})

describe('InboxCard choices', () => {
  const options = [{ label: 'PostgreSQL' }, { label: 'SQLite' }]

  it('shows one button per option and names the recommended one in text', () => {
    const w = mountCard(card({ options, recommend: 2 }))
    const buttons = w.findAll('[data-test="option"]')
    expect(buttons.map((b) => b.text())).toEqual(['PostgreSQL', 'SQLite Recommended'])
    expect(w.findAll('[data-test="recommended"]')).toHaveLength(1)
    expect(buttons[1]?.text()).toContain('Recommended')
  })

  it('answers with the label of the chosen option', async () => {
    const { requests } = stubFetch(() => ({ body: card({ answer: 'SQLite', answered_at: '2026-12-08T09:00:00Z' }) }))
    const w = mountCard(card({ options }))
    await w.findAll('[data-test="option"]')[1]?.trigger('click')
    await flushPromises()
    expect(requests).toHaveLength(1)
    expect(requests[0]?.url).toBe('/api/v1/cards/c1/answer')
    expect(requests[0]?.body).toEqual({ answer: 'SQLite' })
    expect(w.emitted('answered')).toHaveLength(1)
  })

  it('hides the free text field until Other answer is chosen', async () => {
    const w = mountCard(card({ options }))
    expect(w.find('textarea').isVisible()).toBe(false)
    await w.find('[data-test="other"]').trigger('click')
    await flushPromises()
    expect(w.find('textarea').isVisible()).toBe(true)
    expect(document.activeElement).toBe(w.find('textarea').element)
  })

  it('translates the options of the server by their key and cancels the work item', async () => {
    vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
    const { requests } = stubFetch(() => ({ body: { id: 'wi-1' } }))
    const w = mountCard(
      card({
        reason: 'budget',
        options: [
          { key: 'continue', label: 'Continue' },
          { key: 'cancel', label: 'Cancel the work item' },
        ],
      }),
    )
    const buttons = w.findAll('[data-test="option"]')
    expect(buttons.map((b) => b.text())).toEqual(['Continue', 'Cancel the work item'])
    await buttons[1]?.trigger('click')
    await flushPromises()
    expect(requests.map((r) => `${r.method} ${r.url}`)).toEqual(['POST /api/v1/work-items/wi-1/cancel'])
    const emitted = w.emitted('answered')?.[0]?.[0] as Card
    expect(emitted.withdrawn_at).not.toBeNull()
  })

  it('keeps the plain form for a card without options', () => {
    const w = mountCard(card())
    expect(w.findAll('[data-test="option"]')).toHaveLength(0)
    expect(w.find('textarea').isVisible()).toBe(true)
  })
})

describe('InboxCard of a pushed branch', () => {
  const branch = card({
    reason: 'branch_ready',
    question: 'The branch is pushed.',
    compare_url: 'https://github.com/acme/app/compare/main...feat/x',
    options: [
      { key: 'done', label: 'The work is done' },
      { key: 'cancel', label: 'Cancel the work item' },
    ],
  })

  it('links to the comparison and offers the end of the work', () => {
    setLocale('en-US')
    const w = mountCard(branch)
    const link = w.get('[data-test="compare-link"] a')
    expect(link.attributes('href')).toBe('https://github.com/acme/app/compare/main...feat/x')
    expect(link.attributes('rel')).toContain('noopener')
    expect(w.findAll('[data-test="option"]').map((o) => o.text())).toEqual(['The work is done', 'Cancel the work item'])
    expect(w.text()).toContain('Branch ready')
  })

  it('answers with the label of the done option', async () => {
    setLocale('en-US')
    const { requests } = stubFetch(() => ({ body: { ...branch, answer: 'The work is done', answered_at: '2026-12-08T09:00:00Z' } }))
    const w = mountCard(branch)
    await w.findAll('[data-test="option"]')[0]!.trigger('click')
    await flushPromises()
    expect(requests[0]!.body).toEqual({ answer: 'The work is done' })
  })

  it('shows no link once the card is closed', () => {
    const w = mountCard({ ...branch, answered_at: '2026-12-08T09:00:00Z', answer: 'The work is done' })
    expect(w.find('[data-test="compare-link"]').exists()).toBe(false)
  })
})

describe('InboxCard learning proposals', () => {
  const learning = card({
    id: 'learning-wi-1',
    reason: 'learning_proposals',
    question: '2 learning proposals wait for your decision at this finished work item.',
    msg: { key: 'card.learningProposals', params: { count: 2 } },
  })

  it('names the count and links to the finished work item without an answer form', () => {
    setLocale('en-US')
    const w = mountCard(learning)
    expect(w.text()).toContain('2 learning proposals wait for your decision')
    expect(w.text()).toContain('Learnings')
    expect(w.find('textarea').exists()).toBe(false)
    const link = w.findAllComponents(RouterLinkStub).find((l) => l.text() === 'Review the proposals')
    expect(link?.props('to')).toBe('/en-US/work/wi-1')
  })

  it('renders the singular form', () => {
    setLocale('en-US')
    const w = mountCard({ ...learning, msg: { key: 'card.learningProposals', params: { count: 1 } } })
    expect(w.text()).toContain('1 learning proposal waits for your decision')
  })
})
