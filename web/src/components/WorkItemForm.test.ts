import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Repository, WorkItem } from '../api/types'
import { clearErrors, errors } from '../state'
import { stubFetch } from '../test/fetch'
import { defaultPolicy, noKnowledge } from '../test/knowledge'
import WorkItemForm from './WorkItemForm.vue'

const noHook: Repository['webhook'] = {
  state: 'off',
  reason_code: '',
  reason: '',
  token_kind: 'classic',
  verified_at: null,
  last_delivery_at: null,
}
const repositories: Repository[] = [
  { id: 'r1', name: 'acme/app', default_branch: 'main', paused: false, created_at: '2026-12-01T00:00:00Z', profile_id: 'p1', profile_label: 'Personal', webhook: noHook, knowledge: noKnowledge, policy: defaultPolicy },
  { id: 'r2', name: 'acme/infra', default_branch: 'main', paused: true, created_at: '2026-12-01T00:00:00Z', profile_id: 'p1', profile_label: 'Personal', webhook: noHook, knowledge: noKnowledge, policy: defaultPolicy },
]

const created = { id: 'wi-new', title: 'Add a thing' } as WorkItem

// A limit field that stays empty is sent as zero, which means the default of the server.
const noLimits = {
  max_changed_lines: 0,
  max_context_tokens: 0,
  max_rework_rounds: 0,
  max_attempts: 0,
  max_ci_reruns: 0,
  max_plan_rounds: 0,
}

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
  it('explains the mark of a required field once at the top', () => {
    const form = mountForm()
    expect(form.findAll('[data-test="required-note"]')).toHaveLength(1)
    expect(form.get('[data-test="required-note"]').text()).toBe('* marks a required field.')
    expect(form.get('form').element.firstElementChild).toBe(form.get('[data-test="required-note"]').element)
  })

  it('lists the repositories and marks a paused one', () => {
    stubFetch(() => ({ body: created }))
    const form = mountForm()
    const options = form.findAll('#wi-repository option').map((option) => option.text())
    expect(options).toEqual(['Choose a repository', 'acme/app', 'acme/infra (paused)'])
  })

  it('starts with the repository when there is only one', () => {
    stubFetch(() => ({ body: created }))
    wrapper = mount(WorkItemForm, { props: { repositories: [repositories[0]!] }, attachTo: document.body })
    expect((wrapper.get('#wi-repository').element as HTMLSelectElement).value).toBe('r1')
  })

  it('posts an idea with defaults: the plan step works it out', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('  Add a thing  ')
    await form.find('#wi-body').setValue('Make it faster.')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests).toHaveLength(1)
    expect(requests[0]?.method).toBe('POST')
    expect(requests[0]?.url).toBe('/api/v1/work-items')
    expect(requests[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(requests[0]?.body).toEqual({
      repository_id: 'r1',
      title: 'Add a thing',
      body: 'Make it faster.',
      priority: 1,
      ready_slice: false,
      commit_type: '',
      branch: '',
      planned_paths: [],
      generated_paths: [],
      plan_references: [],
      limits: { ...noLimits },
    })
    expect(form.emitted('created')?.[0]).toEqual([created])
  })

  it('names up to two reference repositories for the plan, never the target', async () => {
    const three: Repository[] = [
      ...repositories,
      { ...repositories[0]!, id: 'r3', name: 'acme/auth' },
      { ...repositories[0]!, id: 'r4', name: 'acme/web' },
    ]
    wrapper = mount(WorkItemForm, { props: { repositories: three }, attachTo: document.body })
    const form = wrapper
    const { requests } = stubFetch(() => ({ body: created }))

    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('Add passkeys')
    const select = form.find('[data-test="plan-reference-select"]')
    // The target is not offered.
    expect(select.findAll('option').map((option) => option.text())).toEqual(['Add a repository', 'acme/infra', 'acme/auth', 'acme/web'])
    await select.setValue('acme/auth')
    await form.find('[data-test="plan-reference-select"]').setValue('acme/web')
    expect(form.findAll('[data-test="plan-reference-chip"]')).toHaveLength(2)
    // At most two: the choice is gone.
    expect(form.find('[data-test="plan-reference-select"]').exists()).toBe(false)
    await form.find('[data-test="plan-reference-chip"] button').trigger('click')
    expect(form.findAll('[data-test="plan-reference-chip"]')).toHaveLength(1)

    await form.find('form').trigger('submit')
    await flushPromises()
    expect(requests[0]?.body).toMatchObject({ plan_references: [{ repository: 'acme/web', why: '' }] })
  })

  it('a ready slice has no reference repositories for the plan', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()
    await form.find('#wi-repository').setValue('r1')
    await form.find('[data-test="plan-reference-select"]').setValue('acme/infra')
    await form.find('#wi-ready-slice').setValue(true)
    expect(form.find('[data-test="plan-references-field"]').exists()).toBe(false)
    await form.find('#wi-title').setValue('Ready')
    await form.find('#wi-body').setValue('Plan')
    await form.find('form').trigger('submit')
    await flushPromises()
    expect(requests[0]?.body).toMatchObject({ ready_slice: true, plan_references: [] })
  })

  it('takes an idea without any text', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('Only a title')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests[0]?.body).toMatchObject({ title: 'Only a title', body: '', ready_slice: false })
  })

  it('a ready slice shows the plan fields and skips the plan step', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()
    expect(form.find('label[for="wi-body"]').text()).toBe('Idea')
    expect(form.find('#wi-planned').exists()).toBe(false)
    expect(form.find('#wi-generated').exists()).toBe(false)

    await form.find('#wi-ready-slice').setValue(true)
    expect(form.find('label[for="wi-body"]').text()).toBe('Plan')
    expect(form.find('#wi-planned').exists()).toBe(true)
    expect(form.find('#wi-generated').exists()).toBe(true)

    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('Add a thing')
    await form.find('#wi-body').setValue('## Goal\n\nDo it.\n')
    await form.find('#wi-planned').setValue('internal/a/')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests[0]?.body).toMatchObject({ ready_slice: true, body: '## Goal\n\nDo it.\n', planned_paths: ['internal/a/'] })
  })

  it('tells that the title of a ready slice goes to GitHub, and blocks nothing', async () => {
    stubFetch(() => ({ body: created }))
    const form = mountForm()
    expect(form.find('[data-test="title-github-hint"]').exists()).toBe(false)
    await form.find('#wi-ready-slice').setValue(true)
    expect(form.get('[data-test="title-github-hint"]').text()).toBe(
      'This title becomes the pull request title. Write it in English.',
    )
    await form.find('#wi-ready-slice').setValue(false)
    expect(form.find('[data-test="title-github-hint"]').exists()).toBe(false)
  })

  it('a ready slice picks the type and derives the branch from the title until it is edited', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()
    expect(form.find('#wi-commit-type').exists()).toBe(false)
    expect(form.find('#wi-branch').exists()).toBe(false)

    await form.find('#wi-ready-slice').setValue(true)
    expect(form.findAll('#wi-commit-type option').map((option) => option.text())).toEqual([
      'feat', 'fix', 'docs', 'refactor', 'test', 'chore', 'ci', 'build', 'perf', 'style',
    ])
    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('Fix the CI cache!')
    await form.find('#wi-commit-type').setValue('fix')
    expect((form.find('#wi-branch').element as HTMLInputElement).value).toBe('fix-the-ci-cache')
    expect(form.find('[data-test="branch-preview"]').text()).toBe('The branch is fix/fix-the-ci-cache. A number is added when the name is taken.')

    // Once the owner edits the name, the title no longer changes it.
    await form.find('#wi-branch').setValue('ci-cache')
    await form.find('#wi-title').setValue('Something else entirely')
    expect((form.find('#wi-branch').element as HTMLInputElement).value).toBe('ci-cache')
    await form.find('#wi-body').setValue('Plan')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests[0]?.body).toMatchObject({ ready_slice: true, commit_type: 'fix', branch: 'ci-cache' })
  })

  it.each([
    ['too short', 'ab'],
    ['upper case', 'Add-It'],
    ['a slash', 'a/b-c'],
    ['a trailing dash', 'add-it-'],
  ])('does not send a ready slice with a branch name that is %s', async (_name, branch) => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-ready-slice').setValue(true)
    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('Add a thing')
    await form.find('#wi-body').setValue('Plan')
    await form.find('#wi-branch').setValue(branch)
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests).toHaveLength(0)
    expect(form.find('[role="alert"]').text()).toContain('The branch name needs 3 to 50 characters')
  })

  it('does not send a ready slice whose title gives no branch name', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-ready-slice').setValue(true)
    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('!!')
    await form.find('#wi-body').setValue('Plan')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests).toHaveLength(0)
    expect(form.find('[role="alert"]').text()).toContain('The branch name needs')
  })

  it('sends no paths for an idea, also when they were typed before the box was cleared', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-ready-slice').setValue(true)
    await form.find('#wi-planned').setValue('internal/a/')
    await form.find('#wi-ready-slice').setValue(false)
    await form.find('#wi-repository').setValue('r1')
    await form.find('#wi-title').setValue('Idea')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests[0]?.body).toMatchObject({ ready_slice: false, planned_paths: [], generated_paths: [] })
  })

  it('sends priority, paths one per line and the advanced limits', async () => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    await form.find('#wi-repository').setValue('r2')
    await form.find('#wi-priority').setValue('2')
    await form.find('#wi-title').setValue('Bigger thing')
    await form.find('#wi-ready-slice').setValue(true)
    await form.find('#wi-body').setValue('Plan')
    await form.find('#wi-planned').setValue('internal/a/\n\n  web/src/ \n')
    await form.find('#wi-generated').setValue('internal/store/queries.sql.go')
    await form.find('#wi-max_changed_lines').setValue('800')
    await form.find('#wi-max_context_tokens').setValue('120000')
    await form.find('#wi-max_rework_rounds').setValue('3')
    await form.find('#wi-max_plan_rounds').setValue('5')
    await form.find('form').trigger('submit')
    await flushPromises()

    expect(requests[0]?.body).toEqual({
      repository_id: 'r2',
      title: 'Bigger thing',
      body: 'Plan',
      priority: 2,
      ready_slice: true,
      commit_type: 'feat',
      branch: 'bigger-thing',
      planned_paths: ['internal/a/', 'web/src/'],
      generated_paths: ['internal/store/queries.sql.go'],
      plan_references: [],
      limits: {
        ...noLimits,
        max_changed_lines: 800,
        max_context_tokens: 120000,
        max_rework_rounds: 3,
        max_plan_rounds: 5,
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
    ['no title', { repository: 'r1', body: 'B' }, 'A title is required.'],
    ['no title for a ready slice', { repository: 'r1', body: 'B', ready: true }, 'Title and plan are required.'],
    ['a blank plan', { repository: 'r1', title: 'T', body: '   ', ready: true }, 'Title and plan are required.'],
  ])('does not send with %s', async (_name, input: { repository?: string; title?: string; body?: string; ready?: boolean }, message) => {
    const { requests } = stubFetch(() => ({ body: created }))
    const form = mountForm()

    if (input.ready) await form.find('#wi-ready-slice').setValue(true)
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
