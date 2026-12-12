import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { PipelineEdit, PipelineList, PipelineProblem, PipelineSource } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch, type Recorded, type Reply } from '../test/fetch'
import PipelineEditView from './PipelineEditView.vue'

const fileText = 'version: 1\nname: docs\ndescription: Docs only.\nkind: development\nsteps:\n'

function source(fields: Partial<PipelineSource> = {}): PipelineSource {
  return {
    pipeline: {
      name: 'docs',
      kind: 'development',
      description: 'Docs only.',
      built_in: false,
      path: 'pipeline/docs.yaml',
      steps: [
        { id: 'write', kind: 'implement', model: 'claude-sonnet-5-5', effort: 'low' },
        { id: 'checks', kind: 'precheck' },
        { id: 'review', kind: 'review' },
        { id: 'ship', kind: 'merge' },
      ],
    },
    text: fileText,
    base: 'base-1',
    commit: '9a8b7c6d5e4f30211203948576a6b5c4d3e2f101',
    config_repository: 'acme/config',
    open_work_item_id: '',
    newer_than_active: false,
    ...fields,
  }
}

const list: PipelineList = {
  pipelines: [{ name: 'docs', kind: 'development', description: 'Docs.', built_in: false, steps: [] }],
  built_in: false,
  config_repository: 'acme/config',
  commit: '9a8b7c6d5e4f30211203948576a6b5c4d3e2f101',
}

let wrapper: VueWrapper | null = null
let requests: Recorded[]
let problems: PipelineProblem[]
let saveReply: Reply

async function settle(): Promise<void> {
  await flushPromises()
  await new Promise((resolve) => setTimeout(resolve, 20))
  await flushPromises()
}

async function mountEditor(name: string | undefined, current: PipelineSource = source()): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    if (request.url === '/api/v1/pipelines' && request.method === 'GET') return { body: list }
    if (request.url.endsWith('/source')) return { body: current }
    if (request.url === '/api/v1/pipelines/preview') {
      const edit = request.body as PipelineEdit
      return { body: { text: `description: ${edit.description}\nsteps: ${edit.steps.length}\n`, problems } }
    }
    if (request.url === '/api/v1/pipelines/edit') return saveReply
    return { status: 404, body: { error: 'not found' } }
  })
  requests = stub.requests
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push('/en-US/pipelines')
  wrapper = mount(PipelineEditView, { props: { name }, attachTo: document.body, global: { plugins: [router] } })
  await settle()
  return wrapper
}

beforeEach(() => {
  setLocale('en-US')
  clearErrors()
  problems = []
  saveReply = { status: 201, body: { work_item_id: 'wi-7' } }
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
})

describe('the pipeline editor', () => {
  it('shows the definition as a form with the server preview next to it', async () => {
    const w = await mountEditor('docs')
    expect((w.get('[data-test="editor-name"]').element as HTMLInputElement).disabled).toBe(true)
    expect((w.get('[data-test="editor-name"]').element as HTMLInputElement).value).toBe('docs')
    expect(w.findAll('[data-test^="edit-step-"][data-test$="0"], [data-test="edit-step-1"], [data-test="edit-step-2"], [data-test="edit-step-3"]')).toHaveLength(4)
    expect(w.get('[data-test="editor-yaml"]').text()).toContain('description: Docs only.')
    expect(w.get('[data-test="editor-takes-effect"]').text()).toContain('activate')
  })

  it('cannot remove a fixed step and enforces their order', async () => {
    const w = await mountEditor('docs')
    for (const index of [0, 1, 2, 3]) {
      const step = w.get(`[data-test="edit-step-${index}"]`)
      expect(step.find('[data-test="edit-step-remove"]').exists()).toBe(false)
      expect(step.find('[data-test="edit-step-fixed"]').exists()).toBe(true)
    }
    expect((w.get('[data-test="edit-step-1"] [data-test="edit-step-up"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((w.get('[data-test="edit-step-3"] [data-test="edit-step-down"]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('adds an own step before the merge step, moves it and removes it', async () => {
    const w = await mountEditor('docs')
    await w.get('[data-test="editor-add-own"]').trigger('click')
    const own = w.get('[data-test="edit-step-3"]')
    expect(own.get('[data-test="edit-step-kind"]').text()).toBe('Session')
    expect(own.find('[data-test="edit-step-brief"]').exists()).toBe(true)
    expect(own.find('[data-test="edit-step-instructions"]').exists()).toBe(false)
    expect(w.get('[data-test="edit-step-4"] [data-test="edit-step-kind"]').text()).toBe('Merge')
    await w.get('[data-test="edit-step-3"] [data-test="edit-step-up"]').trigger('click')
    expect(w.get('[data-test="edit-step-2"] [data-test="edit-step-kind"]').text()).toBe('Session')
    await w.get('[data-test="edit-step-2"] [data-test="edit-step-remove"]').trigger('click')
    expect(w.find('[data-test="edit-step-4"]').exists()).toBe(false)
  })

  it('offers the rework step once', async () => {
    const w = await mountEditor('docs')
    await w.get('[data-test="editor-add-rework"]').trigger('click')
    expect(w.find('[data-test="editor-add-rework"]').exists()).toBe(false)
    expect(w.get('[data-test="edit-step-3"] [data-test="edit-step-kind"]').text()).toBe('Rework')
  })

  it('shows the problem of the server next to its field', async () => {
    problems = [
      { field: 'steps[0].model', message: 'the model name is not valid' },
      { field: 'description', message: 'the description is required' },
      { field: '', message: 'a development pipeline needs a merge step' },
    ]
    const w = await mountEditor('docs')
    expect(w.get('[data-test="edit-step-0"]').text()).toContain('the model name is not valid')
    expect(w.get('[data-test="edit-step-1"]').text()).not.toContain('the model name is not valid')
    expect(w.text()).toContain('the description is required')
    expect(w.text()).toContain('a development pipeline needs a merge step')
    await w.get('[data-test="editor-save"]').trigger('submit')
    expect(requests.some((r) => r.url === '/api/v1/pipelines/edit')).toBe(false)
    expect(w.find('[data-test="editor-fix"]').exists()).toBe(true)
  })

  it('saves with the base it started from and links the work item', async () => {
    const w = await mountEditor('docs')
    await w.get('[data-test="editor-description"]').setValue('Docs and notes.')
    await settle()
    await w.get('form').trigger('submit')
    await settle()
    const save = requests.find((r) => r.url === '/api/v1/pipelines/edit')
    const body = save?.body as PipelineEdit
    expect(body.base).toBe('base-1')
    expect(body.name).toBe('docs')
    expect(body.description).toBe('Docs and notes.')
    expect(body.steps).toHaveLength(4)
    expect(JSON.stringify(body)).not.toContain('"key"')
    expect(w.get('[data-test="editor-saved-link"]').attributes('href')).toBe('/en-US/work/wi-7')
  })

  it('offers to load the file again when the active file changed during the edit', async () => {
    saveReply = { status: 409, body: { error: 'x', msg: { key: 'err.pipelineBaseChanged' } } }
    const w = await mountEditor('docs')
    await w.get('[data-test="editor-description"]').setValue('Docs and notes.')
    await settle()
    // The server now holds another version of the file.
    stubFetch((request) => {
      if (request.url.endsWith('/source')) return { body: source({ base: 'base-2' }) }
      if (request.url === '/api/v1/pipelines/preview') return { body: { text: 'x', problems: [] } }
      if (request.url === '/api/v1/pipelines/edit') return saveReply
      return { status: 404, body: { error: 'not found' } }
    })
    await w.get('form').trigger('submit')
    await settle()
    expect(w.find('[data-test="editor-conflict"]').exists()).toBe(true)
    expect(errors).toHaveLength(1)
    await w.get('[data-test="editor-reload"]').trigger('click')
    await settle()
    expect(w.find('[data-test="editor-conflict"]').exists()).toBe(false)
    expect((w.get('[data-test="editor-description"]').element as HTMLInputElement).value).toBe('Docs only.')
  })

  it('shows the changes against the active file', async () => {
    const w = await mountEditor('docs')
    expect(w.find('[data-test="editor-diff"]').exists()).toBe(false)
    await w.get('[role="tab"]:not([aria-selected="true"])').trigger('click')
    expect(w.get('[data-test="editor-diff"]').text()).toContain('pipeline/docs.yaml')
  })

  it('names a built-in pipeline as the starting point for a file of the same name', async () => {
    const built = source({
      pipeline: { ...source().pipeline, name: 'default', built_in: true, path: undefined },
      text: '',
      base: '',
    })
    const w = await mountEditor('default', built)
    expect(w.get('[data-test="editor-built-in"]').text()).toContain('pipeline/default.yaml')
    expect(w.find('[role="tab"]').exists()).toBe(false)
  })

  it('starts a new pipeline with the fixed steps and refuses a name that is taken', async () => {
    const w = await mountEditor(undefined)
    expect(w.findAll('fieldset[data-test^="edit-step-"]')).toHaveLength(4)
    expect(w.find('[data-test="edit-error"]').exists()).toBe(false)
    await w.get('[data-test="editor-name"]').setValue('docs')
    await w.get('[data-test="editor-description"]').setValue('Docs.')
    await settle()
    expect(w.get('[data-test="editor-name"]').element.closest('.field')?.textContent).toContain('has a pipeline of this name')
    await w.get('form').trigger('submit')
    await settle()
    expect(requests.some((r) => r.url === '/api/v1/pipelines/edit')).toBe(false)
    await w.get('[data-test="editor-name"]').setValue('infra')
    await settle()
    await w.get('form').trigger('submit')
    await settle()
    const save = requests.find((r) => r.url === '/api/v1/pipelines/edit')
    expect((save?.body as PipelineEdit).base).toBe('')
    expect(w.find('[data-test="editor-saved"]').exists()).toBe(true)
  })

  it('refuses the name new, because the address pipelines/new is the editor itself', async () => {
    const w = await mountEditor(undefined)
    await w.get('[data-test="editor-name"]').setValue('new')
    await w.get('[data-test="editor-description"]').setValue('Docs.')
    await settle()
    expect(w.get('[data-test="editor-name"]').element.closest('.field')?.textContent).toContain('The name new is reserved for this page.')
    await w.get('form').trigger('submit')
    await settle()
    expect(requests.some((r) => r.url === '/api/v1/pipelines/edit')).toBe(false)
    await w.get('[data-test="editor-name"]').setValue('news')
    await settle()
    expect(w.get('[data-test="editor-name"]').element.closest('.field')?.textContent).not.toContain('reserved')
  })

  it('cannot save without a configuration repository', async () => {
    const w = await mountEditor('docs', source({ config_repository: '' }))
    expect(w.find('[data-test="editor-no-repository"]').exists()).toBe(true)
    expect((w.get('[data-test="editor-save"]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('says when the form shows a version that is not active yet', async () => {
    const plain = await mountEditor('docs', source())
    expect(plain.find('[data-test="editor-newer-version"]').exists()).toBe(false)
    const w = await mountEditor('docs', source({ newer_than_active: true }))
    expect(w.find('[data-test="editor-newer-version"]').exists()).toBe(true)
  })

  it('links the open work item that changes the file', async () => {
    const w = await mountEditor('docs', source({ open_work_item_id: 'wi-3' }))
    expect(w.get('[data-test="editor-open-change"] a').attributes('href')).toBe('/en-US/work/wi-3')
  })
})
