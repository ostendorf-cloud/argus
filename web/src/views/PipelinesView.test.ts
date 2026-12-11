import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Pipeline, PipelineList } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch, type Recorded } from '../test/fetch'
import PipelineView from './PipelineView.vue'
import PipelinesView from './PipelinesView.vue'

const docs: Pipeline = {
  name: 'docs',
  kind: 'development',
  description: 'Use for slices that change documentation only.',
  built_in: false,
  path: 'pipeline/docs.yaml',
  steps: [
    { id: 'write', kind: 'implement', provider: 'claude', model: 'claude-sonnet-5-5', effort: 'low', instructions: '<b>Docs only</b>\nNo code.' },
    { id: 'checks', kind: 'precheck' },
    { id: 'review', kind: 'review', provider: 'claude', model: 'claude-opus-5-5', effort: 'high' },
    {
      id: 'secrets',
      kind: 'session',
      provider: 'claude',
      model: 'claude-sonnet-5-5',
      effort: 'medium',
      brief: '<img src=x onerror=alert(1)>Look for secrets.',
      access: 'read',
      result: 'blocking',
    },
    { id: 'ship', kind: 'merge' },
  ],
}

const builtIn: Pipeline = { ...docs, name: 'default', built_in: true, path: undefined, instructions: undefined } as Pipeline

function list(fields: Partial<PipelineList> = {}): PipelineList {
  return {
    pipelines: [docs],
    built_in: false,
    config_repository: 'acme/config',
    commit: '9a8b7c6d5e4f30211203948576a6b5c4d3e2f101',
    ...fields,
  }
}

let wrapper: VueWrapper | null = null
let requests: Recorded[]

async function mountList(reply: PipelineList, change?: { status: number; body: unknown }): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    if (request.url === '/api/v1/pipelines') return { body: reply }
    if (request.url === '/api/v1/pipelines/change' && request.method === 'POST') return change ?? { status: 201, body: { work_item_id: 'wi-9' } }
    return { status: 404, body: { error: 'not found' } }
  })
  requests = stub.requests
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push('/en-US/pipelines')
  wrapper = mount(PipelinesView, { attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

async function mountDetail(name: string, reply: { status?: number; body: unknown }): Promise<VueWrapper> {
  const stub = stubFetch(() => reply)
  requests = stub.requests
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
  await router.push(`/en-US/pipelines/${name}`)
  wrapper = mount(PipelineView, { props: { name }, attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  setLocale('en-US')
  clearErrors()
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('PipelinesView', () => {
  it('lists the pipelines with name, kind and description', async () => {
    const view = await mountList(list())
    const rows = view.findAll('[data-test="pipeline-row"]')
    expect(rows).toHaveLength(1)
    expect(rows[0]!.text()).toContain('docs')
    expect(rows[0]!.find('[data-test="pipeline-kind"]').text()).toBe('Development')
    expect(rows[0]!.find('[data-test="pipeline-description"]').text()).toBe('Use for slices that change documentation only.')
    expect(rows[0]!.find('[data-test="pipeline-built-in"]').exists()).toBe(false)
    expect(view.find('[data-test="pipelines-empty"]').exists()).toBe(false)
    expect(view.find('[data-test="pipelines-engine-notice"]').exists()).toBe(false)
  })

  it('marks built-in pipelines and explains where the files live', async () => {
    const view = await mountList(list({ pipelines: [builtIn], built_in: true, commit: '' }))
    expect(view.find('[data-test="pipeline-built-in"]').text()).toBe('Built in')
    const hint = view.find('[data-test="pipelines-empty-hint"]').text()
    expect(hint).toContain('pipeline/')
    expect(hint).toContain('pipeline/docs.yaml')
  })

  it('points to the profile when no configuration repository is set', async () => {
    const view = await mountList(list({ pipelines: [builtIn], built_in: true, config_repository: '', commit: '' }))
    expect(view.find('[data-test="pipelines-empty-hint"]').text()).toContain('Name a configuration repository')
    expect(view.find('[data-test="change-no-repository"]').exists()).toBe(true)
    expect(view.find('[data-test="change-submit"]').attributes('disabled')).toBeDefined()
  })

  it('creates the work item from the instruction and links to it', async () => {
    const view = await mountList(list())
    await view.find('[data-test="change-text"]').setValue('  Add a pipeline for infrastructure.  ')
    await view.find('form').trigger('submit')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/pipelines/change')
    expect(post?.body).toEqual({ instruction: 'Add a pipeline for infrastructure.' })
    expect(view.find('[data-test="change-created-link"]').attributes('href')).toBe('/en-US/work/wi-9')
  })

  it('does not send an empty instruction', async () => {
    const view = await mountList(list())
    await view.find('form').trigger('submit')
    await flushPromises()
    expect(requests.some((r) => r.method === 'POST')).toBe(false)
    expect(view.text()).toContain('Describe what should change.')
  })

  it('shows the answer of the server when there is no configuration repository', async () => {
    const view = await mountList(list(), {
      status: 409,
      body: { error: 'no configuration repository is set', msg: { key: 'err.pipelineNoConfigRepo' } },
    })
    await view.find('[data-test="change-text"]').setValue('Change something')
    await view.find('form').trigger('submit')
    await flushPromises()
    expect(errors).toHaveLength(1)
    expect(errors[0]!.message).toContain('configuration repository')
    expect(view.find('[data-test="change-created"]').exists()).toBe(false)
  })
})

describe('PipelineView', () => {
  it('shows the steps in order as plain text', async () => {
    const view = await mountDetail('docs', { body: docs })
    const steps = view.findAll('[data-test="pipeline-step"]')
    expect(steps.map((s) => s.find('[data-test="step-id"]').text())).toEqual(['write', 'checks', 'review', 'secrets', 'ship'])
    expect(steps[0]!.find('[data-test="step-kind"]').text()).toBe('Implement')
    expect(steps[0]!.find('[data-test="step-model"]').text()).toBe('claude-sonnet-5-5')
    expect(steps[0]!.find('[data-test="step-effort"]').text()).toBe('low')
    expect(steps[3]!.find('[data-test="step-own"]').exists()).toBe(true)
    expect(steps[3]!.find('[data-test="step-access"]').text()).toBe('Reads only')
    expect(steps[3]!.find('[data-test="step-result"]').text()).toBe('Blocking findings')
    // Text of a definition is never HTML.
    expect(view.find('b').exists()).toBe(false)
    expect(view.find('img').exists()).toBe(false)
    expect(steps[0]!.find('[data-test="step-instructions"]').text()).toBe('<b>Docs only</b>\nNo code.')
    expect(steps[3]!.find('[data-test="step-brief"]').text()).toBe('<img src=x onerror=alert(1)>Look for secrets.')
    // A step without a session has no model.
    expect(steps[1]!.find('[data-test="step-model"]').exists()).toBe(false)
  })

  it('says so when the pipeline does not exist', async () => {
    const view = await mountDetail('nope', { status: 404, body: { error: 'no pipeline of that name' } })
    expect(view.text()).toContain('There is no pipeline of this name.')
    expect(errors).toHaveLength(0)
  })
})

describe('the actions of the pipeline pages', () => {
  const sourceOf = (open = ''): unknown => ({
    pipeline: docs, text: 'x', base: 'base-1', commit: 'c', config_repository: 'acme/config', open_work_item_id: open,
  })

  async function mountWith(pipeline: Pipeline, open = '', removal?: { status: number; body: unknown }): Promise<VueWrapper> {
    const stub = stubFetch((request) => {
      if (request.url.endsWith('/source')) return { body: sourceOf(open) }
      if (request.url.endsWith('/remove')) return removal ?? { status: 201, body: { work_item_id: 'wi-5' } }
      return { body: pipeline }
    })
    requests = stub.requests
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }] })
    await router.push(`/en-US/pipelines/${pipeline.name}`)
    wrapper = mount(PipelineView, { props: { name: pipeline.name }, attachTo: document.body, global: { plugins: [router] } })
    await flushPromises()
    return wrapper
  }

  it('offers New pipeline on the list when a configuration repository is set', async () => {
    const view = await mountList(list())
    expect(view.find('[data-test="pipeline-new"]').attributes('href')).toBe('/en-US/pipelines/new')
    expect(view.find('[data-test="pipelines-takes-effect"]').text()).toContain('activate')
    view.unmount()
    const without = await mountList(list({ config_repository: '', pipelines: [builtIn], built_in: true }))
    expect(without.find('[data-test="pipeline-new"]').exists()).toBe(false)
  })

  it('offers Edit and Delete for a file and Edit as a starting point for a built-in pipeline', async () => {
    const view = await mountWith(docs)
    expect(view.find('[data-test="pipeline-edit"]').attributes('href')).toBe('/en-US/pipelines/docs/edit')
    expect(view.find('[data-test="pipeline-edit"]').text()).toBe('Edit')
    expect(view.find('[data-test="pipeline-delete"]').exists()).toBe(true)
    view.unmount()
    const built = await mountWith(builtIn)
    expect(built.find('[data-test="pipeline-edit"]').text()).toBe('Use as a starting point')
    expect(built.find('[data-test="pipeline-delete"]').exists()).toBe(false)
  })

  it('links the open work item that changes the file', async () => {
    const view = await mountWith(docs, 'wi-3')
    expect(view.find('[data-test="pipeline-open-change-link"]').attributes('href')).toBe('/en-US/work/wi-3')
  })

  it('deletes through a work item and says that slices in flight are not affected', async () => {
    const view = await mountWith(docs)
    await view.find('[data-test="pipeline-delete"]').trigger('click')
    expect(view.find('[data-test="pipeline-delete-dialog"]').text()).toContain('not affected')
    await view.find('[data-test="pipeline-delete-confirm"]').trigger('click')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/pipelines/docs/remove')
    expect(post?.body).toEqual({ base: 'base-1' })
    expect(view.find('[data-test="pipeline-removed-link"]').attributes('href')).toBe('/en-US/work/wi-5')
  })
})
