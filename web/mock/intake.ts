// The intake of the mock: a source that takes items through the API, one that reads GitHub
// issues, and a few items that wait. State lives in memory and resets on restart.

import type {
  IntakeItem,
  IntakeOrigin,
  IntakeSource,
  IntakeSourceCreated,
  NewIntakeSource,
  WorkItem,
} from '../src/api/types'

export interface MockResponse {
  status: number
  body?: unknown
}

const ok = (body?: unknown): MockResponse => (body === undefined ? { status: 204 } : { status: 200, body })
const fail = (status: number, error: string): MockResponse => ({ status, body: { error } })

const autoStrangers = (): MockResponse => ({
  status: 400,
  body: {
    error: 'the mode auto cannot take issues of other authors: the text of a stranger would start a plan without your look',
    msg: { key: 'err.intakeAutoOtherAuthors' },
  },
})

const HOUR = 3_600_000
const now = Date.now()
const ago = (ms: number): string => new Date(now - ms).toISOString()

/** What the mock handler gives the intake: the repositories and the way to make a work item. */
export interface IntakeContext {
  repositories: () => { id: string; name: string }[]
  /** Makes the work item of an accepted item. A string is the error. */
  makeWork: (repositoryId: string, title: string, body: string, itemId: string) => WorkItem | string
}

let counter = 0
const nextId = (prefix: string): string => `${prefix}_${++counter}`

const sources: IntakeSource[] = []
const hashes = new Map<string, string>()
let items: IntakeItem[] = []
let seeded = false

function seed(ctx: IntakeContext): void {
  if (seeded) return
  seeded = true
  const repo = ctx.repositories()[0]
  if (!repo) return
  const api: IntakeSource = {
    id: 'src_alerts', kind: 'api', name: 'Alerts', repository_id: repo.id, repository_name: repo.name, mode: 'inbox', state: 'active',
    has_key: true, key_hint: 'k3Yx', key_created_at: ago(3 * 24 * HOUR), new_items: 0, created_at: ago(3 * 24 * HOUR), hooks_without_issues: [],
    skipped: { count: 0, reason: '', at: null, link: '' },
  }
  const issues: IntakeSource = {
    id: 'src_issues', kind: 'github_issues', name: 'Issues', repository_id: '', repository_name: '', mode: 'inbox', state: 'active',
    github: { label: 'ready', repositories: [], other_authors: false }, has_key: false, key_hint: '', key_created_at: null, new_items: 0,
    created_at: ago(2 * 24 * HOUR), hooks_without_issues: [repo.name],
    skipped: {
      count: 2, reason: 'body must be valid UTF-8 without control or hidden characters, line feeds and tabs are fine', at: ago(HOUR / 2),
      link: `https://github.com/${repo.name}/issues/17`,
    },
  }
  sources.push(api, issues)
  items = [
    {
      id: 'itm_1', source_id: api.id, source_name: api.name, source_kind: 'api', repository_id: repo.id, repository_name: repo.name,
      external_id: 'ALERT-17', title: 'The disk of the build host is almost full', body: 'Clean /var/log and the old build caches.',
      body_truncated: false, link: 'https://tracker.example/ALERT-17', state: 'new', work_item_id: '', received_at: ago(2 * HOUR),
      decided_at: null, ignored_updates: 0, version: 1,
    },
    {
      id: 'itm_2', source_id: issues.id, source_name: issues.name, source_kind: 'github_issues', repository_id: repo.id, repository_name: repo.name,
      external_id: `${repo.name}#42`, title: 'Add a retry to the upload', body: 'The upload fails on a flaky network.\n\nAdd a retry with a pause.',
      body_truncated: false, link: `https://github.com/${repo.name}/issues/42`, state: 'new', work_item_id: '', received_at: ago(HOUR),
      decided_at: null, ignored_updates: 0, version: 1,
    },
  ]
}

const view = (source: IntakeSource): IntakeSource => ({
  ...source,
  new_items: items.filter((item) => item.source_id === source.id && item.state === 'new').length,
})

/** The origin of a work item made from an intake item, for the detail of the work item. */
export function intakeOriginOf(workItemId: string): IntakeOrigin | null {
  const item = items.find((entry) => entry.work_item_id === workItemId)
  return item ? { source_name: item.source_name, source_kind: item.source_kind, external_id: item.external_id, link: item.link } : null
}

export function intakeHandle(
  method: string,
  parts: string[],
  body: Record<string, unknown>,
  query: URLSearchParams,
  ctx: IntakeContext,
): MockResponse | null {
  if (parts[0] !== 'intake') return null
  seed(ctx)
  const [, a, b, c] = parts
  const repoName = (id: string): string => ctx.repositories().find((repo) => repo.id === id)?.name ?? ''

  if (a === 'summary' && method === 'GET') return ok({ new: items.filter((item) => item.state === 'new').length })

  if (a === 'sources') {
    if (b === undefined && method === 'GET') return ok(sources.map(view))
    if (b === undefined && method === 'POST') {
      const req = body as unknown as NewIntakeSource
      const name = String(req.name ?? '').trim()
      if (name === '') return fail(400, 'name must not be empty')
      if (sources.some((s) => s.name.toLowerCase() === name.toLowerCase())) return fail(409, 'a source with this name exists')
      if (req.kind !== 'api' && req.kind !== 'github_issues') return fail(400, 'kind must be api or github_issues')
      const source: IntakeSource = {
        id: nextId('src'), kind: req.kind, name, repository_id: '', repository_name: '', mode: req.mode === 'auto' ? 'auto' : 'inbox',
        state: 'active', has_key: false, key_hint: '', key_created_at: null, new_items: 0, created_at: new Date().toISOString(),
        hooks_without_issues: [], skipped: { count: 0, reason: '', at: null, link: '' },
      }
      const created: IntakeSourceCreated = { ...source }
      if (req.kind === 'api') {
        if (!repoName(req.repository_id ?? '')) return fail(400, 'repository_id names no repository: an api source targets one registered repository')
        source.repository_id = req.repository_id ?? ''
        source.repository_name = repoName(source.repository_id)
        const key = `argus_intake_${Math.random().toString(36).slice(2)}${Math.random().toString(36).slice(2)}`
        source.has_key = true
        source.key_hint = key.slice(-4)
        source.key_created_at = new Date().toISOString()
        hashes.set(source.id, key)
        Object.assign(created, source, { key })
      } else {
        const label = String(req.github?.label ?? '').trim()
        if (label === '') return fail(400, 'the label must not be empty: choose the label that marks the issues to take')
        if (source.mode === 'auto' && req.github?.other_authors === true) return autoStrangers()
        source.github = { label, repositories: req.github?.repositories ?? [], other_authors: req.github?.other_authors === true }
        Object.assign(created, source)
      }
      sources.push(source)
      return { status: 201, body: created }
    }
    const source = sources.find((s) => s.id === b)
    if (!source) return fail(404, 'not found')
    if (c === undefined && method === 'PATCH') {
      if (typeof body.name === 'string') {
        const name = body.name.trim()
        if (name === '') return fail(400, 'name must not be empty')
        source.name = name
      }
      const nextMode = body.mode === 'inbox' || body.mode === 'auto' ? body.mode : source.mode
      const nextAuthors = body.github ? (body.github as { other_authors?: boolean }).other_authors === true : source.github?.other_authors === true
      if (source.kind === 'github_issues' && nextMode === 'auto' && nextAuthors) return autoStrangers()
      source.mode = nextMode
      if (body.state === 'active' || body.state === 'paused') source.state = body.state
      if (typeof body.repository_id === 'string' && source.kind === 'api') {
        if (!repoName(body.repository_id)) return fail(400, 'repository_id names no repository')
        source.repository_id = body.repository_id
        source.repository_name = repoName(body.repository_id)
      }
      if (body.github && source.kind === 'github_issues') {
        const g = body.github as NonNullable<IntakeSource['github']>
        if (String(g.label ?? '').trim() === '') return fail(400, 'the label must not be empty: choose the label that marks the issues to take')
        source.github = { label: g.label.trim(), repositories: g.repositories ?? [], other_authors: g.other_authors === true }
      }
      return ok(view(source))
    }
    if (c === undefined && method === 'DELETE') {
      sources.splice(sources.indexOf(source), 1)
      items = items.filter((item) => item.source_id !== source.id)
      return ok()
    }
    if (c === 'key' && source.kind === 'api') {
      if (method === 'POST') {
        const key = `argus_intake_${Math.random().toString(36).slice(2)}${Math.random().toString(36).slice(2)}`
        hashes.set(source.id, key)
        source.has_key = true
        source.key_hint = key.slice(-4)
        source.key_created_at = new Date().toISOString()
        return ok({ source: view(source), key })
      }
      if (method === 'DELETE') {
        hashes.delete(source.id)
        source.has_key = false
        source.key_hint = ''
        source.key_created_at = null
        return ok(view(source))
      }
    }
    return fail(404, 'not found')
  }

  if (a === 'items') {
    if (b === undefined && method === 'GET') {
      const all = query.get('state') === 'all'
      return ok(items.filter((item) => all || item.state === 'new'))
    }
    const item = items.find((entry) => entry.id === b)
    if (!item) return fail(404, 'not found')
    if (c === undefined && method === 'GET') return ok(item)
    if (c === 'reject' && method === 'POST') {
      if (item.state !== 'new') return fail(409, 'the item is not new: it was decided or the outside item stopped qualifying')
      item.state = 'rejected'
      item.decided_at = new Date().toISOString()
      return ok(item)
    }
    if (c === 'accept' && method === 'POST') {
      if (item.state !== 'new') return fail(409, 'the item is not new: it was decided or the outside item stopped qualifying')
      if (typeof body.version !== 'number' || body.version < 1) return fail(400, 'version is required: send the version of the item you saw')
      if (body.version !== item.version) {
        return { status: 409, body: { error: 'the item changed after you saw it: look at the new text and accept again', msg: { key: 'err.intakeChanged' } } }
      }
      const work = ctx.makeWork(item.repository_id, item.title, item.body, item.id)
      if (typeof work === 'string') return fail(409, work)
      item.state = 'accepted'
      item.work_item_id = work.id
      item.decided_at = new Date().toISOString()
      return ok({ item, work_item: work })
    }
  }
  return fail(404, 'not found')
}
