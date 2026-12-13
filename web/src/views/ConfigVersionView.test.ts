import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { ConfigDiff, ConfigOverview, ConfigState, FileDiff } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors } from '../state'
import { stubFetch, type Recorded } from '../test/fetch'
import ConfigVersionView from './ConfigVersionView.vue'

function state(id: string, fields: Partial<ConfigState> = {}): ConfigState {
  return {
    id,
    commit_sha: `${id.padEnd(40, '0')}`,
    refs: [{ name: id, kind: 'tag' }],
    ref_name: id,
    untagged: false,
    fetched_at: '2026-12-08T10:00:00Z',
    valid: true,
    problems: [],
    description: '',
    skill_count: 2,
    has_instructions: true,
    hook_count: 0,
    ...fields,
  }
}

function overview(fields: Partial<ConfigOverview> = {}): ConfigOverview {
  return {
    repository: 'acme/config',
    active: state('aaaaaaa'),
    previous: null,
    candidates: [],
    checked_at: '2026-12-08T10:05:00Z',
    check_error: '',
    check_error_kind: '',
    history: [],
    tags_truncated: false,
    syncing: false,
    ...fields,
  }
}

const textFile = (path: string, oldText: string, newText: string): FileDiff => ({
  path,
  status: 'changed',
  old: oldText,
  new: newText,
  omitted: false,
  binary: false,
})

const loose: ConfigDiff = {
  against: 'aaaaaaa'.padEnd(40, '0'),
  files: [textFile('tools/claude/settings.json', '{}\n', '{"permissions": {"allow": ["Bash(go test:*)"]}}\n')],
  loosening: [
    { kind: 'permission-allow-added', value: 'Bash(go test:*)' },
    { kind: 'network-allow-added', value: 'proxy.golang.org' },
  ],
  loosening_token: 'the-token',
  gates: [],
  gate_tokens: {},
}

const calm: ConfigDiff = {
  against: 'aaaaaaa'.padEnd(40, '0'),
  files: [textFile('AGENTS.md', 'old line\n', 'new line\n')],
  loosening: [],
  loosening_token: '',
  gates: [],
  gate_tokens: {},
}

const hostileText = '<img src=x onerror="document.title=1">'
const gated: ConfigDiff = {
  ...calm,
  gates: [
    { group: 'review', kind: 'review-instructions-changed', pipeline: 'default', step: 'review', old: 'Be strict.', new: hostileText },
    { group: 'review', kind: 'review-model-changed', pipeline: 'default', step: 'review', old: '', new: 'haiku' },
    { group: 'pipelines', kind: 'pipeline-added', pipeline: 'fast', old: '', new: 'A fast one' },
  ],
  gate_tokens: { review: 'tok-review', pipelines: 'tok-pipelines' },
}

let wrapper: VueWrapper | null = null
let seen: Recorded[] = []

interface Setup {
  overview: ConfigOverview
  diffs?: Record<string, ConfigDiff>
  // What an action answers. The default is the overview with the candidate gone.
  after?: ConfigOverview
}

async function mountView(setup: Setup): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    if (request.url === '/api/v1/knowledge/config' && request.method === 'GET') return { body: setup.overview }
    if (request.url === '/api/v1/knowledge/config/check') return { body: setup.overview }
    const diff = /^\/api\/v1\/knowledge\/config\/states\/([^/]+)\/diff$/.exec(request.url)
    if (diff && request.method === 'GET') return { body: setup.diffs?.[diff[1] as string] }
    if (request.method === 'POST' && /\/activate$|\/rollback$/.test(request.url)) return { body: setup.after ?? setup.overview }
    return { status: 404, body: { error: 'not found' } }
  })
  seen = stub.requests
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push('/en-US/knowledge/config')
  wrapper = mount(ConfigVersionView, { attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  clearErrors()
  setLocale('en')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  document.body.innerHTML = ''
  setLocale('en')
})

async function openChanges(view: VueWrapper, id: string): Promise<void> {
  await view.get(`[data-test="config-toggle-${id}"]`).trigger('click')
  await flushPromises()
}

describe('ConfigVersionView', () => {
  it('asks for the repository in the profile when none is named', async () => {
    const view = await mountView({ overview: overview({ repository: '', active: null }) })
    expect(view.find('[data-test="config-no-repository"]').exists()).toBe(true)
    expect(view.get('[data-test="config-no-repository"] a').attributes('href')).toBe('/en-US/profile')
    expect(view.find('[data-test="config-check"]').exists()).toBe(false)
  })

  it('shows the active version, the candidates and the note that sessions do not use it yet', async () => {
    const view = await mountView({
      overview: overview({
        candidates: [
          state('bbbbbbb', { refs: [{ name: 'main', kind: 'head' }], untagged: true }),
          state('ccccccc', { valid: false, problems: [{ message: 'bad file', path: 'skills/x/SKILL.md', line: 3 }] }),
        ],
      }),
    })
    expect(view.get('[data-test="config-not-used"]').text()).toContain('do not read the active version yet')
    expect(view.get('[data-test="config-active"] [data-test="config-commit"]').text()).toBe('aaaaaaa')
    const candidates = view.findAll('[data-test="config-candidate"]')
    expect(candidates).toHaveLength(2)
    expect(candidates[0]?.get('[data-test="config-untagged"]').text()).toBe('Untagged')
    expect(candidates[0]?.get('[data-test="config-ref"]').text()).toBe('Head of main')
    expect(candidates[1]?.get('[data-test="config-valid"]').text()).toBe('Invalid')
    expect(candidates[1]?.get('[data-test="config-problems"]').text()).toContain('skills/x/SKILL.md:3')
  })

  it('names the file and the line to add when argus.yaml is missing, and offers no activation', async () => {
    const view = await mountView({
      overview: overview({
        candidates: [
          state('ddddddd', {
            valid: false,
            problems: [{ message: 'argus.yaml is missing, the repository needs a file with the line version: 1' }],
          }),
        ],
      }),
      diffs: { ddddddd: { ...calm, loosening: [], loosening_token: '' } },
    })
    const card = view.get('[data-test="config-candidate"]')
    expect(card.get('[data-test="config-manifest-missing"]').text()).toContain('version: 1')
    await openChanges(view, 'ddddddd')
    expect(card.find('[data-test="config-act"]').exists()).toBe(false)
    expect(card.get('[data-test="config-invalid-help"]').text()).toContain('cannot be activated')
  })

  it('keeps Activate off until the box of the loosening changes is ticked, then sends the token', async () => {
    const after = overview({ active: state('bbbbbbb'), previous: state('aaaaaaa') })
    const view = await mountView({
      overview: overview({ candidates: [state('bbbbbbb')] }),
      diffs: { bbbbbbb: loose },
      after,
    })
    await openChanges(view, 'bbbbbbb')

    const box = view.get('[data-test="config-loosening"]')
    const items = box.findAll('[data-test="config-loosen-item"]').map((li) => li.text())
    expect(items).toEqual(['Command or tool allowedBash(go test:*)', 'Network access addedproxy.golang.org'])
    const button = view.get('[data-test="config-act"]')
    expect((button.element as HTMLButtonElement).disabled).toBe(true)

    // A click on the disabled button sends nothing.
    await button.trigger('click')
    expect(seen.some((r) => r.method === 'POST')).toBe(false)

    await box.get('[data-test="config-loosen-confirm"]').setValue(true)
    expect((button.element as HTMLButtonElement).disabled).toBe(false)
    await button.trigger('click')
    await flushPromises()

    const post = seen.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/knowledge/config/states/bbbbbbb/activate')
    expect(post?.body).toEqual({ confirm_loosening: 'the-token', confirm_gates: {} })
    expect(post?.headers['X-Argus-CSRF']).toBe('1')
    // The answer replaces the page: the new version is active and the old one is the previous one.
    expect(view.get('[data-test="config-active"] [data-test="config-commit"]').text()).toBe('bbbbbbb')
    expect(view.get('[data-test="config-previous"] [data-test="config-commit"]').text()).toBe('aaaaaaa')
  })

  it('activates a version without loosening changes with no box and an empty token', async () => {
    const view = await mountView({
      overview: overview({ candidates: [state('bbbbbbb')] }),
      diffs: { bbbbbbb: calm },
      after: overview({ active: state('bbbbbbb') }),
    })
    await openChanges(view, 'bbbbbbb')
    expect(view.find('[data-test="config-loosening"]').exists()).toBe(false)
    const button = view.get('[data-test="config-act"]')
    expect((button.element as HTMLButtonElement).disabled).toBe(false)
    await button.trigger('click')
    await flushPromises()
    expect(seen.find((r) => r.method === 'POST')?.body).toEqual({ confirm_loosening: '', confirm_gates: {} })
  })

  it('shows the review changes apart as plain text and needs one box per group', async () => {
    const view = await mountView({
      overview: overview({ candidates: [state('bbbbbbb')] }),
      diffs: { bbbbbbb: gated },
      after: overview({ active: state('bbbbbbb') }),
    })
    await openChanges(view, 'bbbbbbb')
    const review = view.get('[data-test="config-gate-review"]')
    const items = review.findAll('[data-test="config-gate-item"]')
    expect(items).toHaveLength(2)
    expect(items[0]!.get('[data-test="config-gate-old"]').text()).toBe('Be strict.')
    // Text of the repository is text, never markup.
    expect(items[0]!.get('[data-test="config-gate-new"]').text()).toBe(hostileText)
    expect(items[0]!.find('img').exists()).toBe(false)
    expect(items[1]!.get('[data-test="config-gate-old"]').text()).toBe('(setting of the workspace)')
    expect(view.find('[data-test="config-gate-own-steps"]').exists()).toBe(false)

    const button = view.get('[data-test="config-act"]')
    expect((button.element as HTMLButtonElement).disabled).toBe(true)
    await view.get('[data-test="config-gate-confirm-review"]').setValue(true)
    expect((button.element as HTMLButtonElement).disabled).toBe(true)
    await view.get('[data-test="config-gate-confirm-pipelines"]').setValue(true)
    expect((button.element as HTMLButtonElement).disabled).toBe(false)
    await button.trigger('click')
    await flushPromises()
    expect(seen.find((r) => r.method === 'POST')?.body).toEqual({
      confirm_loosening: '',
      confirm_gates: { review: 'tok-review', pipelines: 'tok-pipelines' },
    })
  })

  it('needs the same confirmation for a rollback', async () => {
    const view = await mountView({
      overview: overview({ active: state('bbbbbbb'), previous: state('aaaaaaa') }),
      diffs: { aaaaaaa: loose },
      after: overview({ active: state('aaaaaaa'), previous: state('bbbbbbb') }),
    })
    await openChanges(view, 'aaaaaaa')
    const button = view.get('[data-test="config-act"]')
    expect(button.text()).toBe('Roll back to the previous version')
    expect((button.element as HTMLButtonElement).disabled).toBe(true)
    await view.get('[data-test="config-loosen-confirm"]').setValue(true)
    await button.trigger('click')
    await flushPromises()
    const post = seen.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/knowledge/config/rollback')
    expect(post?.body).toEqual({ confirm_loosening: 'the-token', confirm_gates: {} })
  })

  it('shows text from the repository as text and a hidden file as changed without lines', async () => {
    const hostile = '<img src=x onerror="document.title=1">'
    const view = await mountView({
      overview: overview({ candidates: [state('bbbbbbb')] }),
      diffs: {
        bbbbbbb: {
          ...calm,
          files: [
            textFile('AGENTS.md', 'old\n', `${hostile}\n`),
            { path: 'skills/web/diagram.png', status: 'added', old: '', new: '', omitted: true, binary: true },
          ],
        },
      },
    })
    await openChanges(view, 'bbbbbbb')
    expect(view.element.querySelector('img')).toBeNull()
    expect(view.text()).toContain(hostile)
    const files = view.findAll('[data-test="config-file"]')
    expect(files).toHaveLength(2)
    expect(files[1]?.get('[data-test="config-file-omitted"]').text()).toContain('not shown')
    expect(files[1]?.find('.diff').exists()).toBe(false)
  })

  it('says nothing differs when the diff is empty', async () => {
    const view = await mountView({
      overview: overview({ candidates: [state('bbbbbbb')] }),
      diffs: { bbbbbbb: { ...calm, files: [] } },
    })
    await openChanges(view, 'bbbbbbb')
    expect(view.get('[data-test="config-no-changes"]').text()).toContain('No file differs')
  })

  it('says why a check failed and keeps showing the active version', async () => {
    for (const [kind, text] of [
      ['unreachable', 'does not show this repository to your token'],
      ['token', 'no usable GitHub token'],
      ['failed', 'The last check failed: GitHub is down.'],
    ] as const) {
      const view = await mountView({
        overview: overview({ check_error_kind: kind, check_error: 'GitHub is down.' }),
      })
      expect(view.get('[data-test="config-check-error"]').text()).toContain(text)
      expect(view.get('[data-test="config-check-error"]').text()).toContain('active version stays')
      expect(view.get('[data-test="config-active"] [data-test="config-commit"]').text()).toBe('aaaaaaa')
      view.unmount()
      wrapper = null
    }
  })

  it('says when the repository has more tags than Argus reads', async () => {
    const view = await mountView({ overview: overview({ tags_truncated: true }) })
    expect(view.get('[data-test="config-tags-truncated"]').text()).toContain('more than 100 tags')
    view.unmount()
    wrapper = null
    const other = await mountView({ overview: overview() })
    expect(other.find('[data-test="config-tags-truncated"]').exists()).toBe(false)
  })

  it('lists the history with the loosening count', async () => {
    const view = await mountView({
      overview: overview({
        history: [
          { id: 'h2', kind: 'rollback', commit_sha: 'aaaaaaa'.padEnd(40, '0'), ref_name: 'v1', from_commit_sha: '', at: '2026-12-08T11:00:00Z', user_id: 'u', loosening_count: 0 },
          { id: 'h1', kind: 'activate', commit_sha: 'bbbbbbb'.padEnd(40, '0'), ref_name: 'v2', from_commit_sha: '', at: '2026-12-08T10:00:00Z', user_id: 'u', loosening_count: 3 },
        ],
      }),
    })
    const rows = view.findAll('[data-test="config-history-entry"]').map((r) => r.text())
    expect(rows[0]).toContain('Rolled back to aaaaaaa')
    expect(rows[1]).toContain('Activated bbbbbbb')
    expect(rows[1]).toContain('3 loosening changes confirmed')
  })

  it('shows the page in German too', async () => {
    setLocale('de')
    const view = await mountView({ overview: overview({ candidates: [state('bbbbbbb')] }) })
    expect(view.text()).toContain('Gefundene Versionen')
    expect(view.text()).toContain('Änderungen zeigen')
  })
})
