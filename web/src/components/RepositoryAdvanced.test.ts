import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { Repository, RepositoryPolicy } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch, type Reply } from '../test/fetch'
import { defaultPolicy, noKnowledge } from '../test/knowledge'
import RepositoryAdvanced from './RepositoryAdvanced.vue'

function repository(policy: Partial<RepositoryPolicy> = {}): Repository {
  return {
    id: 'r1',
    name: 'acme/app',
    default_branch: 'main',
    paused: false,
    created_at: '2026-12-01T00:00:00Z',
    profile_id: 'p1',
    profile_label: 'Personal',
    webhook: { state: 'off', reason_code: '', reason: '', token_kind: 'classic', verified_at: null, last_delivery_at: null },
    knowledge: noKnowledge,
    policy: { ...defaultPolicy, ...policy },
  }
}

let wrapper: VueWrapper | null = null

function mountAdvanced(repo: Repository) {
  wrapper = mount(RepositoryAdvanced, { attachTo: document.body, props: { repository: repo } })
  return wrapper
}

/** A server that applies a policy patch to the repository it was given. */
function server(repo: Repository, reject?: Reply) {
  return stubFetch((request) => {
    if (request.method === 'PATCH' && request.url === '/api/v1/repositories/r1') {
      if (reject) return reject
      const change = (request.body as { policy: Partial<RepositoryPolicy> }).policy
      return { body: { ...repo, policy: { ...repo.policy, ...change } } }
    }
    return { status: 404, body: { error: 'not found' } }
  })
}

beforeEach(() => {
  clearErrors()
  setLocale('en')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('RepositoryAdvanced', () => {
  it('shows the settings at once and reports an unsaved fork', async () => {
    const view = mountAdvanced(repository())
    expect(view.find('details').exists()).toBe(false)
    expect(view.find('[data-test="write-skills"]').exists()).toBe(true)
    expect(view.emitted('dirty')?.at(-1)).toEqual([false])
    await view.get('[data-test="fork"]').setValue('me/app')
    expect(view.emitted('dirty')?.at(-1)).toEqual([true])
  })

  it('sends one setting alone', async () => {
    const repo = repository()
    const { requests } = server(repo)
    const view = mountAdvanced(repo)
    await view.get('[data-test="write-skills"]').setValue(false)
    await flushPromises()
    expect(requests).toHaveLength(1)
    expect(requests[0]!.body).toEqual({ policy: { write_skills: false } })
    expect(view.emitted('changed')![0]![0]).toMatchObject({ write_skills: false, write_agent_files: true })
  })

  it('sets the values of the preset in one patch', async () => {
    const repo = repository()
    const { requests } = server(repo)
    const view = mountAdvanced(repo)
    await view.get('[data-test="preset-foreign"]').trigger('click')
    await flushPromises()
    expect(requests).toHaveLength(1)
    expect(requests[0]!.body).toEqual({
      policy: {
        write_agent_files: false,
        change_instruction_files: false,
        write_skills: false,
        write_decisions: false,
        write_concept: false,
        use_repository_knowledge: true,
        argus_merges: false,
        pull_request_mode: 'none',
        branch_done: 'owner',
      },
    })
  })

  it('sends the setting for changing instruction files apart from the one for creating them', async () => {
    const repo = repository()
    const { requests } = server(repo)
    const view = mountAdvanced(repo)
    await view.get('[data-test="change-instruction-files"]').setValue(false)
    await flushPromises()
    expect(requests[0]!.body).toEqual({ policy: { change_instruction_files: false } })
    await view.get('[data-test="write-agent-files"]').setValue(false)
    await flushPromises()
    expect(requests[1]!.body).toEqual({ policy: { write_agent_files: false } })
  })

  it('says only what is true about decision records and the concept', () => {
    const text = mountAdvanced(repository()).text()
    expect(text).toContain('Accepted records become files in your configuration repository')
    expect(text).toContain('Generate a concept is refused and hidden')
    expect(text).not.toContain('stored for this repository')
  })

  it('shows the merge setting as off and fixed outside the mode ready', () => {
    const view = mountAdvanced(repository({ pull_request_mode: 'draft', argus_merges: true }))
    const merges = view.get('[data-test="argus-merges"]').element as HTMLInputElement
    expect(merges.checked).toBe(false)
    expect(merges.disabled).toBe(true)
  })

  it('shows the end of the branch only without a pull request', async () => {
    const ready = mountAdvanced(repository())
    expect(ready.find('[data-test="branch-done"]').exists()).toBe(false)
    ready.unmount()
    const none = mountAdvanced(repository({ pull_request_mode: 'none' }))
    expect(none.find('[data-test="branch-done"]').exists()).toBe(true)
  })

  it('saves the fork and reports a refusal', async () => {
    const repo = repository()
    const { requests } = server(repo, { status: 400, body: { error: 'x', msg: { key: 'err.forkNotAFork' } } })
    const view = mountAdvanced(repo)
    await view.get('[data-test="fork"]').setValue('me/app')
    await view.get('[data-test="fork-save"]').trigger('click')
    await flushPromises()
    expect(requests[0]!.body).toEqual({ policy: { fork: 'me/app' } })
    expect(errors.length).toBe(1)
    expect((view.get('[data-test="fork"]').element as HTMLInputElement).value).toBe('')
  })
})
