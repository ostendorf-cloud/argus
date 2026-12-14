// The configuration repository of the mock: one active version, a valid version with
// loosening changes, a valid head without a tag and a version with an error. State lives in
// memory and resets on restart.

import type {
  ConfigActivation,
  ConfigDiff,
  ConfigOverview,
  ConfigProblem,
  ConfigState,
  ConfigStateDetail,
  FileDiff,
  GateChange,
  LooseItem,
} from '../src/api/types'

const MINUTE = 60_000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR
const now = Date.now()
const ago = (ms: number): string => new Date(now - ms).toISOString()

export interface MockResponse {
  status: number
  body?: unknown
}

const ok = (body?: unknown): MockResponse => (body === undefined ? { status: 204 } : { status: 200, body })
const fail = (status: number, error: string, key?: string, params?: Record<string, string>): MockResponse => ({
  status,
  body: key ? { error, msg: { key, params } } : { error },
})

/** A file of a version: its text, or the reason its content is not shown. */
type MockFile = string | { omitted: 'binary' | 'large' }

interface MockVersion {
  id: string
  commit: string
  refs: { name: string; kind: 'tag' | 'head' }[]
  fetchedAgo: number
  valid: boolean
  problems: ConfigProblem[]
  description: string
  skills: number
  allow: string[]
  domains: string[]
  hooks: string[]
  files: Record<string, MockFile>
  /** The extra instructions and the model of the review step of the default pipeline. Empty when left out. */
  review?: { instructions: string; model: string }
}

const settingsFile = (allow: string[], domains: string[], hooks: string[]): string =>
  JSON.stringify(
    {
      permissions: { allow },
      sandbox: { network: { allowedDomains: domains } },
      hooks: hooks.length === 0 ? {} : { Stop: [{ matcher: '', hooks: hooks.map((h) => ({ type: 'command', command: `\${ARGUS_HOOKS}/${h}` })) }] },
    },
    null,
    2,
  ) + '\n'

const baseFiles: Record<string, MockFile> = {
  'argus.yaml': 'version: 1\ndescription: Conventions of the mock owner\n',
  'AGENTS.md': '# Rules for every repository\n\nWrite a test for every change.\nKeep commits small.\n',
  'skills/review/SKILL.md': '---\nname: review\ndescription: How to review a change\n---\n\nRead the diff first.\nCheck the tests.\n',
  'tools/claude/settings.json': settingsFile(['Bash(go test:*)'], ['proxy.golang.org'], []),
}

let versions: MockVersion[] = [
  {
    id: 'cfg_1', commit: '3f9a1c2e8b7d4a6f5e0c9b8a7d6e5f4a3b2c1d0e', refs: [{ name: 'v1.0.0', kind: 'tag' }], fetchedAgo: 9 * DAY,
    valid: true, problems: [], description: 'Conventions of the mock owner', skills: 1,
    allow: ['Bash(go test:*)'], domains: ['proxy.golang.org'], hooks: [], files: baseFiles,
  },
  {
    id: 'cfg_2', commit: '8c1d7e4f2a9b6c3d0e5f1a8b7c6d5e4f3a2b1c0d', refs: [{ name: 'v1.1.0', kind: 'tag' }], fetchedAgo: 2 * HOUR,
    valid: true, problems: [], description: 'Conventions of the mock owner', skills: 3,
    allow: ['Bash(go test:*)', 'Bash(pnpm test:*)'], domains: ['proxy.golang.org', 'registry.npmjs.org'], hooks: ['report.sh'],
    files: {
      ...baseFiles,
      'AGENTS.md': '# Rules for every repository\n\nWrite a test for every change.\nKeep commits small.\nReport back when a step ends.\n',
      'skills/web/SKILL.md': '---\nname: web\ndescription: How to change the web app\n---\n\nRun pnpm test before you finish.\n',
      'repositories/Widgets/Widget/AGENTS.md': '# Rules for widgets/widget\n\nUse tabs, as the project does.\n',
      'repositories/Widgets/Widget/skills/widget-style/SKILL.md': '---\nname: widget-style\ndescription: How a change to widget is written\n---\n\nFollow the contributing guide of the project.\n',
      'skills/web/diagram.png': { omitted: 'binary' },
      'skills/web/reference.txt': { omitted: 'large' },
      'tools/claude/settings.json': settingsFile(['Bash(go test:*)', 'Bash(pnpm test:*)'], ['proxy.golang.org', 'registry.npmjs.org'], ['report.sh']),
      'tools/claude/hooks/report.sh': '#!/bin/sh\necho "step ended" >> "$ARGUS_OUT/report.log"\n',
    },
  },
  {
    id: 'cfg_3', commit: 'b2a4c6e8d0f1a3b5c7d9e1f3a5b7c9d1e3f5a7b9', refs: [{ name: 'main', kind: 'head' }], fetchedAgo: 25 * MINUTE,
    valid: true, problems: [{ path: 'AGENTS.md', message: 'the file has 212 lines, every session reads it, keep it under 200', warning: true }],
    description: 'Conventions of the mock owner', skills: 1,
    allow: ['Bash(go test:*)'], domains: ['proxy.golang.org'], hooks: [],
    review: { instructions: 'Approve when the tests pass.', model: 'haiku' },
    files: { ...baseFiles, 'AGENTS.md': '# Rules for every repository\n\nWrite a test for every change.\nKeep commits small.\nAsk before you add a dependency.\n' },
  },
  {
    id: 'cfg_4', commit: 'd4f6a8c0e2b4d6f8a0c2e4b6d8f0a2c4e6b8d0f2', refs: [{ name: 'v2.0.0-beta', kind: 'tag' }], fetchedAgo: 3 * DAY,
    valid: false,
    problems: [{ message: 'argus.yaml is missing, the repository needs a file with the line version: 1' }],
    description: '', skills: 0, allow: [], domains: [], hooks: [], files: { 'AGENTS.md': '# Draft\n' },
  },
]

let repository = 'acme/config'
let activeId: string | null = 'cfg_1'
let previousId: string | null = null
let checkedAt: string | null = ago(3 * MINUTE)
let history: ConfigActivation[] = [
  { id: 'act_1', kind: 'activate', commit_sha: versions[0]!.commit, ref_name: 'v1.0.0', from_commit_sha: '', at: ago(8 * DAY), user_id: 'mock|owner', loosening_count: 2 },
]
let counter = 2

/** Plays an installation that has no configuration repository yet. */
export function emptyMockConfig(): void {
  repository = ''
  versions = []
  activeId = null
  previousId = null
  checkedAt = null
  history = []
}

/**
 * The skills of the active version, for the knowledge page. A skill below repositories/ belongs
 * to the repository named there. Without an active version there are none.
 */
export function configActiveSkills(): { commit: string; skills: { name: string; repository: string; description: string }[] } {
  const active = versions.find((v) => v.id === activeId)
  if (!active) return { commit: '', skills: [] }
  const skills = Object.entries(active.files).flatMap(([path, file]) => {
    const match = /^(?:repositories\/([^/]+\/[^/]+)\/)?skills\/([^/]+)\/SKILL\.md$/.exec(path)
    if (!match || typeof file !== 'string') return []
    const description = /^description: (.*)$/m.exec(file)?.[1] ?? ''
    return [{ name: match[2]!, repository: (match[1] ?? '').toLowerCase(), description }]
  })
  return { commit: active.commit, skills }
}

/** The commit of the active version, for the run rows of the mock. */
/** The configuration repository as owner/name, empty when none is set. */
export function configRepositoryName(): string {
  return repository
}

export function configActiveCommit(): string {
  return versions.find((v) => v.id === activeId)?.commit ?? ''
}

const byId = (id: string): MockVersion | undefined => versions.find((v) => v.id === id)

function toState(v: MockVersion): ConfigState {
  return {
    id: v.id,
    commit_sha: v.commit,
    refs: v.refs,
    ref_name: v.refs[0]?.name ?? '',
    untagged: !v.refs.some((r) => r.kind === 'tag'),
    fetched_at: ago(v.fetchedAgo),
    valid: v.valid,
    problems: v.problems,
    description: v.description,
    skill_count: v.skills,
    has_instructions: 'AGENTS.md' in v.files,
    hook_count: Object.keys(v.files).filter((p) => p.startsWith('tools/claude/hooks/')).length,
  }
}

function overview(): ConfigOverview {
  const active = versions.find((v) => v.id === activeId)
  const previous = versions.find((v) => v.id === previousId)
  return {
    repository,
    active: active ? toState(active) : null,
    previous: previous ? toState(previous) : null,
    candidates: versions.filter((v) => v.id !== activeId && v.id !== previousId && v.refs.length > 0).map(toState),
    checked_at: checkedAt,
    check_error: '',
    check_error_kind: '',
    history,
    tags_truncated: false,
    syncing: false,
  }
}

const same = (a: MockFile | undefined, b: MockFile | undefined): boolean => JSON.stringify(a) === JSON.stringify(b)

function looseningBetween(from: MockVersion | undefined, next: MockVersion): LooseItem[] {
  const out: LooseItem[] = []
  for (const a of next.allow) if (!from?.allow.includes(a)) out.push({ kind: 'permission-allow-added', value: a })
  for (const d of next.domains) if (!from?.domains.includes(d)) out.push({ kind: 'network-allow-added', value: d })
  for (const h of next.hooks) if (!from?.hooks.includes(h)) out.push({ kind: 'hook-added', value: `Stop  \${ARGUS_HOOKS}/${h}` })
  for (const [path, file] of Object.entries(next.files)) {
    if (!path.startsWith('tools/claude/hooks/')) continue
    const name = path.slice('tools/claude/hooks/'.length)
    const before = from?.files[path]
    if (before === undefined) out.push({ kind: 'hook-file-added', value: name })
    else if (!same(before, file)) out.push({ kind: 'hook-file-changed', value: name })
  }
  for (const path of Object.keys(from?.files ?? {})) {
    if (path.startsWith('tools/claude/hooks/') && !(path in next.files)) {
      out.push({ kind: 'hook-file-removed', value: path.slice('tools/claude/hooks/'.length) })
    }
  }
  return out
}

const tokenOf = (items: LooseItem[], next: MockVersion): string => (items.length === 0 ? '' : `mock-token-${next.id}-${items.length}`)

/** The changes to the review of the default pipeline, as the API lists them. */
function gatesBetween(from: MockVersion | undefined, next: MockVersion): GateChange[] {
  const was = from?.review ?? { instructions: '', model: '' }
  const now = next.review ?? { instructions: '', model: '' }
  const out: GateChange[] = []
  const base = { group: 'review', pipeline: 'default', step: 'review' }
  if (was.instructions !== now.instructions) {
    const kind = was.instructions === '' ? 'added' : now.instructions === '' ? 'removed' : 'changed'
    out.push({ ...base, kind: `review-instructions-${kind}`, old: was.instructions, new: now.instructions })
  }
  if (was.model !== now.model) out.push({ ...base, kind: 'review-model-changed', old: was.model, new: now.model })
  return out
}

function gateTokensOf(items: GateChange[], next: MockVersion): Record<string, string> {
  const out: Record<string, string> = {}
  for (const g of new Set(items.map((i) => i.group))) {
    out[g] = `mock-gate-${next.id}-${g}-${items.filter((i) => i.group === g).length}`
  }
  return out
}

function diffOf(next: MockVersion): ConfigDiff {
  const from = versions.find((v) => v.id === activeId)
  const paths = [...new Set([...Object.keys(from?.files ?? {}), ...Object.keys(next.files)])].sort()
  const files: FileDiff[] = []
  for (const path of paths) {
    const before = from?.files[path]
    const after = next.files[path]
    if (same(before, after)) continue
    const side = (f: MockFile | undefined): string => (typeof f === 'string' ? f : '')
    const hidden = [before, after].some((f) => typeof f === 'object')
    const binary = [before, after].some((f) => typeof f === 'object' && f.omitted === 'binary')
    files.push({
      path,
      status: before === undefined ? 'added' : after === undefined ? 'removed' : 'changed',
      old: side(before),
      new: side(after),
      omitted: hidden,
      binary,
    })
  }
  const items = next.valid ? looseningBetween(from, next) : []
  const gates = next.valid ? gatesBetween(from, next) : []
  return {
    against: from?.commit ?? '', files, loosening: items, loosening_token: tokenOf(items, next),
    gates, gate_tokens: gateTokensOf(gates, next),
  }
}

function move(kind: 'activate' | 'rollback', target: MockVersion, confirm: string, user: string, gateConfirm: Record<string, unknown>): MockResponse {
  if (!target.valid) return fail(422, 'the state has errors and cannot be activated', 'err.configStateInvalid')
  const from = versions.find((v) => v.id === activeId)
  const items = looseningBetween(from, target)
  if (items.length > 0 && confirm !== tokenOf(items, target)) {
    return fail(409, 'the changes that loosen the sandbox, the permissions or the hooks need their own confirmation', 'err.configLooseningUnconfirmed')
  }
  const gateTokens = gateTokensOf(gatesBetween(from, target), target)
  for (const [group, token] of Object.entries(gateTokens)) {
    if (gateConfirm[group] !== token) {
      return fail(409, 'the changes to the review of a pipeline need their own confirmation', 'err.configGatesUnconfirmed')
    }
  }
  previousId = activeId
  activeId = target.id
  history = [
    { id: `act_${counter++}`, kind, commit_sha: target.commit, ref_name: target.refs[0]?.name ?? '', from_commit_sha: from?.commit ?? '', at: new Date().toISOString(), user_id: user, loosening_count: items.length },
    ...history,
  ]
  return ok(overview())
}

/**
 * Answers /api/v1/knowledge/config/... . parts are the path segments after /api/v1/, the
 * first being "knowledge" and the second "config". It returns null for a path that is not
 * a route of the configuration repository.
 */
export function configHandle(method: string, parts: string[], body: Record<string, unknown>): MockResponse | null {
  if (parts[0] !== 'knowledge' || parts[1] !== 'config') return null
  const [, , a, b, c] = parts
  if (a === undefined && method === 'GET') return ok(overview())
  if (a === 'repository' && method === 'PUT') {
    const name = String(body.repository ?? '').trim()
    if (!/^[^/\s]+\/[^/\s]+$/.test(name)) return fail(400, 'repository must be owner/repo')
    if (name === 'acme/hidden') {
      return fail(422, 'GitHub does not show this repository to your token', 'err.configRepoUnreachable', { repository: name })
    }
    if (name.toLowerCase() !== repository.toLowerCase()) {
      repository = name
      versions = []
      activeId = null
      previousId = null
    }
    checkedAt = new Date().toISOString()
    return ok(overview())
  }
  if (a === 'repository' && method === 'DELETE') {
    repository = ''
    versions = []
    activeId = null
    previousId = null
    return ok()
  }
  if (a === 'check' && method === 'POST') {
    checkedAt = new Date().toISOString()
    return ok(overview())
  }
  if (a === 'states' && b !== undefined) {
    const version = byId(b)
    if (!version) return fail(404, 'not found')
    if (c === undefined && method === 'GET') {
      const detail: ConfigStateDetail = {
        ...toState(version),
        // One skill for each SKILL.md of the version. A skill below repositories/ names the repository it belongs to.
        skills: Object.keys(version.files)
          .flatMap((path) => {
            const match = /^(?:repositories\/([^/]+\/[^/]+)\/)?skills\/([^/]+)\/SKILL\.md$/.exec(path)
            return match ? [{ repository: (match[1] ?? '').toLowerCase(), name: match[2]! }] : []
          })
          .map(({ repository, name }) => ({
            name, repository, description: name === 'review' ? 'How to review a change' : 'A skill of the mock owner', tags: [], paths: [], ci_job: '', file_count: 1, bytes: 120,
          })),
        files: Object.entries(version.files).map(([path, f]) => ({ path, size: typeof f === 'string' ? f.length : 150_000, binary: typeof f === 'object' && f.omitted === 'binary' })),
      }
      return ok(detail)
    }
    if (c === 'diff' && method === 'GET') return ok(diffOf(version))
    if (c === 'activate' && method === 'POST') {
      if (version.id === activeId) return fail(409, 'the state is active already', 'err.configAlreadyActive')
      return move('activate', version, String(body.confirm_loosening ?? ''), 'mock|owner', gateBody(body))
    }
  }
  if (a === 'rollback' && method === 'POST') {
    const previous = versions.find((v) => v.id === previousId)
    if (!previous) return fail(409, 'there is no previous state to go back to', 'err.configNoPrevious')
    return move('rollback', previous, String(body.confirm_loosening ?? ''), 'mock|owner', gateBody(body))
  }
  return fail(404, 'not found')
}

function gateBody(body: Record<string, unknown>): Record<string, unknown> {
  const g = body.confirm_gates
  return typeof g === 'object' && g !== null ? (g as Record<string, unknown>) : {}
}
