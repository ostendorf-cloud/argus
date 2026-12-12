import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Card } from '../api/types'
import { clearErrors, errors, intakeNewCount, openCardCount } from '../state'
import { stubFetch, type Recorded, type Reply } from '../test/fetch'
import InboxView from './InboxView.vue'

function card(id: string, reason: string, fields: Partial<Card> = {}): Card {
  return {
    id,
    work_item_id: `wi-${id}`,
    work_item_title: `Title of ${id}`,
    repository_name: 'acme/app',
    reason,
    question: `Question of ${id}\n  second line`,
    answer: null,
    opened_at: '2026-12-07T10:00:00Z',
    answered_at: null,
    withdrawn_at: null,
    ...fields,
  }
}

let wrapper: VueWrapper | null = null

function mountInbox(): VueWrapper {
  wrapper = mount(InboxView, {
    attachTo: document.body,
    // No router is installed, so the stub is registered as the component itself.
    global: { components: { RouterLink: RouterLinkStub } },
  })
  return wrapper
}

/** A fake server with a list of cards that accepts answers. */
function server(initial: Card[], onAnswer?: (request: Recorded) => Reply | undefined) {
  const cards = initial.map((c) => ({ ...c }))
  return stubFetch((request) => {
    const url = new URL(request.url, 'http://test.local')
    if (request.method === 'GET' && url.pathname === '/api/v1/cards') {
      const all = url.searchParams.get('state') === 'all'
      return { body: cards.filter((c) => all || c.answered_at === null) }
    }
    const match = /^\/api\/v1\/cards\/([^/]+)\/answer$/.exec(url.pathname)
    if (request.method === 'POST' && match) {
      const override = onAnswer?.(request)
      if (override) return override
      const found = cards.find((c) => c.id === match[1])
      if (!found) return { status: 404, body: { error: 'card not found' } }
      found.answer = (request.body as { answer: string }).answer
      found.answered_at = '2026-12-07T11:00:00Z'
      return { body: found }
    }
    return { status: 404, body: { error: `no route ${request.method} ${url.pathname}` } }
  })
}

beforeEach(() => {
  clearErrors()
  openCardCount.value = null
  intakeNewCount.value = null
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('InboxView', () => {
  it('shows the open cards with repository, title link, reason and question', async () => {
    server([card('c1', 'question'), card('c2', 'budget')])
    const view = mountInbox()
    await flushPromises()

    const articles = view.findAll('article')
    expect(articles).toHaveLength(2)
    const first = articles[0]!
    expect(first.text()).toContain('acme/app')
    expect(view.findAllComponents(RouterLinkStub)[0]?.props('to')).toBe('/en-US/work/wi-c1')
    expect(first.find('h2 a').text()).toBe('Title of c1')
    expect(first.find('.badge').text()).toBe('Question')
    expect(first.find('.question').text()).toBe('Question of c1\n  second line')
    expect(openCardCount.value).toBe(2)
  })

  it('says that the answer was sent and moves the focus to the message', async () => {
    server([card('c1', 'question'), card('c2', 'question')])
    const view = mountInbox()
    await flushPromises()
    expect(view.find('[data-test="answer-notice"]').exists()).toBe(false)

    const first = view.findAll('article')[0]!
    await first.find('textarea').setValue('Use the first one.')
    await first.find('form').trigger('submit')
    await flushPromises()

    const notice = view.find('[data-test="answer-notice"]')
    expect(notice.attributes('role')).toBe('status')
    expect(notice.text()).toContain('Title of c1')
    expect(document.activeElement).toBe(notice.element)
  })

  describe('the status line follows the answer the owner chose', () => {
    const options = [
      { key: 'continue', label: 'Continue' },
      { key: 'done', label: 'The work is done' },
      { key: 'recheck', label: 'I registered the key, check again' },
      { key: 'rewrote', label: 'I rewrote the history, check again' },
      { key: 'resign', label: 'Sign the commits again' },
      { key: 'drop', label: 'Drop the concept change and continue' },
    ]

    async function choose(index: number): Promise<string> {
      server([card('c1', 'branch_ready', { options })])
      const view = mountInbox()
      await flushPromises()
      await view.findAll('[data-test="option"]')[index]?.trigger('click')
      await flushPromises()
      return view.get('[data-test="answer-notice"]').text()
    }

    it('says that the work item goes on after "continue"', async () => {
      expect(await choose(0)).toContain('The work item goes on')
    })

    it('says that the work item is done after "the work is done"', async () => {
      const text = await choose(1)
      expect(text).toContain('The work item is done')
      expect(text).not.toContain('goes on')
    })

    it('says that Argus checks again after a retry', async () => {
      expect(await choose(2)).toContain('Argus checks again')
    })

    it('says the same after the history was rewritten', async () => {
      expect(await choose(3)).toContain('Argus checks again')
    })

    it('says that the commits are signed again', async () => {
      expect(await choose(4)).toContain('signed again')
    })

    it('says that the concept change is dropped', async () => {
      expect(await choose(5)).toContain('concept change is dropped')
    })

    it('says that the work item goes on after a free answer', async () => {
      server([card('c1', 'question')])
      const view = mountInbox()
      await flushPromises()
      await view.find('textarea').setValue('Use the first one.')
      await view.find('form').trigger('submit')
      await flushPromises()
      expect(view.get('[data-test="answer-notice"]').text()).toContain('The work item goes on')
    })
  })

  it('answers a card with free text and removes it from the list', async () => {
    const { requests } = server([card('c1', 'question'), card('c2', 'question')])
    const view = mountInbox()
    await flushPromises()

    const first = view.findAll('article')[0]!
    expect(first.find('button[type="submit"]').attributes('disabled')).toBeDefined()
    await first.find('textarea').setValue('  Use the first one.  ')
    await first.find('form').trigger('submit')
    await flushPromises()

    const post = requests.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/cards/c1/answer')
    expect(post?.body).toEqual({ answer: 'Use the first one.' })
    expect(post?.headers['X-Argus-CSRF']).toBe('1')

    const left = view.findAll('article')
    expect(left).toHaveLength(1)
    expect(left[0]!.text()).toContain('Title of c2')
    expect(openCardCount.value).toBe(1)
    expect(errors).toHaveLength(0)
  })

  it.each(['budget', 'attempts', 'rework_cap', 'unavailable'])(
    'offers the quick answer Continue for the reason %s',
    async (reason) => {
      const { requests } = server([card('c1', reason)])
      const view = mountInbox()
      await flushPromises()

      await view.find('[data-test="continue"]').trigger('click')
      await flushPromises()

      expect(requests.find((r) => r.method === 'POST')?.body).toEqual({ answer: 'Continue' })
      expect(view.findAll('article')).toHaveLength(0)
      expect(view.find('[data-test="empty"]').exists()).toBe(true)
    },
  )

  it('links a plan gate to the work item instead of asking for an answer', async () => {
    server([card('c1', 'plan_gate')])
    const view = mountInbox()
    await flushPromises()

    const article = view.findAll('article')[0]!
    expect(article.find('.badge').text()).toBe('Plan gate')
    expect(article.find('form').exists()).toBe(false)
    expect(article.find('textarea').exists()).toBe(false)
    // The title links to the work item, and so does the button.
    const links = article.findAllComponents(RouterLinkStub)
    expect(links).toHaveLength(2)
    expect(links[1]?.text()).toBe('Review the plan')
    expect(links[1]?.props('to')).toBe('/en-US/work/wi-c1')
  })

  it('offers no quick answer for a question', async () => {
    server([card('c1', 'question')])
    const view = mountInbox()
    await flushPromises()
    expect(view.find('[data-test="continue"]').exists()).toBe(false)
  })

  it('says that the inbox is empty', async () => {
    server([])
    const view = mountInbox()
    await flushPromises()
    expect(view.find('[data-test="empty"]').text()).toContain('The inbox is empty')
    expect(openCardCount.value).toBe(0)
  })

  it('keeps the card and its text and shows the error when the answer fails', async () => {
    server([card('c1', 'question')], () => ({ status: 409, body: { error: 'the card is already closed' } }))
    const view = mountInbox()
    await flushPromises()

    await view.find('textarea').setValue('Yes')
    await view.find('form').trigger('submit')
    await flushPromises()

    expect(view.findAll('article')).toHaveLength(1)
    expect((view.find('textarea').element as HTMLTextAreaElement).value).toBe('Yes')
    expect(errors.map((notice) => notice.message)).toEqual(['the card is already closed'])
  })

  it('shows answered cards when the toggle is on', async () => {
    const { requests } = server([
      card('c1', 'question'),
      card('c2', 'question', { answer: 'Done that way.', answered_at: '2026-12-06T09:00:00Z' }),
    ])
    const view = mountInbox()
    await flushPromises()
    expect(view.findAll('article')).toHaveLength(1)

    await view.find('input[type="checkbox"]').setValue(true)
    await flushPromises()

    expect(requests.at(-1)?.url).toBe('/api/v1/cards?state=all')
    const articles = view.findAll('article')
    expect(articles).toHaveLength(2)
    expect(articles[1]!.text()).toContain('Done that way.')
    expect(articles[1]!.find('textarea').exists()).toBe(false)
    expect(openCardCount.value).toBe(1)
  })

  it('points to the intake while items wait there, and not otherwise', async () => {
    server([card('c1', 'question')])
    intakeNewCount.value = 2
    const view = mountInbox()
    await flushPromises()
    const note = view.find('[data-test="intake-note"]')
    expect(note.text()).toContain('2 intake items wait for your decision.')
    expect(note.findComponent(RouterLinkStub).props('to')).toBe('/en-US/intake')

    intakeNewCount.value = 0
    await flushPromises()
    expect(view.find('[data-test="intake-note"]').exists()).toBe(false)
  })
})
