import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Repository, WorkItem } from '../api/types'
import { clearErrors, errors } from '../state'
import { stubFetch } from '../test/fetch'
import WorkItemForm from './WorkItemForm.vue'

const repositories: Repository[] = [
  { id: 'r1', name: 'acme/app', default_branch: 'main', paused: false, concept_updated_at: null, created_at: '2026-12-01T00:00:00Z' },
  { id: 'r2', name: 'acme/infra', default_branch: 'main', paused: true, concept_updated_at: null, created_at: '2026-12-01T00:00:00Z' },
]

const created = { id: 'wi-new', title: 'Add a thing' } as WorkItem

let wrapper: VueWrapper | null = null

function mountForm(): VueWrapper {
  wrapper = mount(WorkItemForm, { props: { repositories }, attachTo: document.body })
  return wrapper
}

beforeEach(() => clearErrors())

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('WorkItemForm', () => {
  it('lists the repositories and marks a paused one', () => {
    stubFetch(() => ({ body: created }))
    const form = mountForm()
    const options = form.findAll('#wi-repository option').map((option) => option.text())
    expect(options).toEqual(['Choose a repository', 'acme/app', 'acme/infra (paused)'])
  })

  it('posts a minimal work item with defaults', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('  Add a thing  ')
    await form.find('#wi-body').setValue('## Goal\n\nDo it.\n')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests).toHaveLength(1)
    expect(requests[0]?.method).toBe('POST')
    expect(requests[0]?.url).toBe('/api/v1/work-items')
    expect(requests[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(requests[0]?.body).toEqual({
      repository_id: 'r1',
      title: 'Add a thing',
      body: '## Goal\n\nDo it.\n',
      priority: 1,
      planned_paths: [],
      generated_paths: [],
      limits: {
        max_changed_lines: 0,
        max_context_tokens: 0,
        max_rework_rounds: 0,
        max_attempts: 0,
        max_ci_reruns: 0,
      },
    })
    expect(form.emitted('created')?.[0]).toEqual([created])
  })

  it('sends priority, paths one per line and the advanced limits', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-repository').setValue('r2')
    await form.find('#wi-priority').setValue('2')
    await form.find('#wi-title').setValue('Bigger thing')
    await form.find('#wi-body').setValue('Plan')
    await form.find('#wi-planned').setValue('internal/a/\n\n  web/src/ \n')
    await form.find('#wi-generated').setValue('internal/store/queries.sql.go')
    await form.find('#wi-max_changed_lines').setValue('800')
    await form.find('#wi-max_context_tokens').setValue('120000')
    await form.find('#wi-max_rework_rounds').setValue('3')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests[0]?.body).toEqual({
      repository_id: 'r2',
      title: 'Bigger thing',
      body: 'Plan',
      priority: 2,
      planned_paths: ['internal/a/', 'web/src/'],
      generated_paths: ['internal/store/queries.sql.go'],
      limits: {
        max_changed_lines: 800,
        max_context_tokens: 120000,
        max_rework_rounds: 3,
        max_attempts: 0,
        max_ci_reruns: 0,
      },
    })
  })

  it('clears the text fields after a success and keeps the repository', async () => {
    stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('Add a thing')
    await form.find('#wi-body').setValue('Plan')
    await form.find('#wi-max_attempts').setValue('2')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect((form.find('#wi-title').element as HTMLInputElement).value).toBe('')
    expect((form.find('#wi-body').element as HTMLTextAreaElement).value).toBe('')
    expect((form.find('#wi-max_attempts').element as HTMLInputElement).value).toBe('')
    expect((form.find('#wi-repository').element as HTMLSelectElement).value).toBe('r1')
  })

  it.each([
    ['no repository', { title: 'T', body: 'B' }, 'Choose a repository.'],
    ['no title', { repository: 'r1', body: 'B' }, 'Title and plan are required.'],
    ['a blank plan', { repository: 'r1', title: 'T', body: '   ' }, 'Title and plan are required.'],
  ])('does not send with %s', async (_name, input: { repository?: string; title?: string; body?: string }, message) => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    if (input.repository) await form.find('#wi-repository').setValue(input.repository)
    if (input.title) await form.find('#wi-title').setValue(input.title)
    if (input.body) await form.find('#wi-body').setValue(input.body)
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests).toHaveLength(0)
    expect(form.find('[role="alert"]').text()).toBe(message)
    expect(form.emitted('created')).toBeUndefined()
  })

  it('keeps the input and shows the error of the server', async () => {
    stubFetch(() => ({ status: 400, body: { error: 'repository_id is unknown' } }))
    const form = mountForm()

    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('Add a thing')
    await form.find('#wi-body').setValue('Plan')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(form.emitted('created')).toBeUndefined()
    expect((form.find('#wi-title').element as HTMLInputElement).value).toBe('Add a thing')
    expect(errors.map((notice) => notice.message)).toEqual(['repository_id is unknown'])
  })
})
