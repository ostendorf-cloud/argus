// Mock of the Argus server for `pnpm dev:mock`. It runs inside the vite dev server only
// and is never part of the production bundle. State lives in memory and resets on restart.
//
// Login: the mock starts logged in. After "Log out" the token "argus" logs in again.

import type {
  ADRState,
  AuditEntry,
  Card,
  CardOption,
  Concept,
  Decision,
  DecisionRecord,
  Device,
  IdentityProfile,
  KnowledgeItem,
  Limits,
  PlanReference,
  RateLimit,
  SigningKeyStatus,
  RepoKnowledge,
  Repository,
  PipelineEdit,
  PipelineStep,
  RepositoryPolicy,
  Run,
  Slice,
  Usage,
  UsageBucket,
  UsageReport,
  Webhook,
  WorkItem,
  WorkItemDetail,
  WorkItemRef,
} from '../src/api/types'
import { configActiveCommit, configActiveSkills, configHandle, configRepositoryName, emptyMockConfig } from './config.ts'
import { intakeHandle, intakeOriginOf, type IntakeContext } from './intake.ts'
import { checkPipeline, mockBase, mockPipelineList, renderPipeline } from './pipelines.ts'

export interface MockResponse {
  status: number
  body?: unknown
}

const MINUTE = 60_000
/** The login of the mock owner: a fork under it passes the check. */
const mockOwner = 'mock-owner'
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR
const now = Date.now()
const ago = (ms: number): string => new Date(now - ms).toISOString()

// A small deterministic generator, so the fixtures look the same on every start.
let seed = 20261207
function random(): number {
  seed = (seed * 1664525 + 1013904223) % 4294967296
  return seed / 4294967296
}
const between = (min: number, max: number): number => Math.round(min + random() * (max - min))
const pick = <T>(values: T[]): T => values[Math.floor(random() * values.length)] as T

const PRICE = { input: 3, output: 15, cacheRead: 0.3, cacheCreation: 3.75 }

function usage(input: number, output: number, cacheRead: number, cacheCreation: number, wall: number): Usage {
  const cost =
    (input * PRICE.input + output * PRICE.output + cacheRead * PRICE.cacheRead + cacheCreation * PRICE.cacheCreation) /
    1_000_000
  return {
    input_tokens: input,
    output_tokens: output,
    cache_read_tokens: cacheRead,
    cache_creation_tokens: cacheCreation,
    estimated_cost_usd: Math.round(cost * 10000) / 10000,
    wall_seconds: wall,
    // A run that is still going has only an estimate. A finished one has the figure of the session.
    cost_kind: wall === 0 && input > 0 ? 'estimated' : 'reported',
  }
}

function addUsage(a: Usage, b: Usage): Usage {
  return {
    input_tokens: a.input_tokens + b.input_tokens,
    output_tokens: a.output_tokens + b.output_tokens,
    cache_read_tokens: a.cache_read_tokens + b.cache_read_tokens,
    cache_creation_tokens: a.cache_creation_tokens + b.cache_creation_tokens,
    estimated_cost_usd: Math.round((a.estimated_cost_usd + b.estimated_cost_usd) * 10000) / 10000,
    wall_seconds: a.wall_seconds + b.wall_seconds,
    cost_kind: a.cost_kind === b.cost_kind ? a.cost_kind : 'estimated',
  }
}

const zeroUsage = (): Usage => usage(0, 0, 0, 0, 0)

const defaultLimits: Limits = {
  max_changed_lines: 5000,
  max_context_tokens: 150_000,
  max_rework_rounds: 5,
  max_attempts: 3,
  max_ci_reruns: 2,
  max_plan_rounds: 3,
}

// ---- state --------------------------------------------------------------------------

let loggedIn = true

// What GET /api/v1/config answers. A test or a check sets another locale, also one the
// app does not have, to see what the app makes of it.
let defaultLocale = 'en-US'
export function setMockDefaultLocale(tag: string): void {
  defaultLocale = tag
}

// Whether the mock server is set up for webhooks (ARGUS_WEBHOOK_URL). A check turns it off.
let mockWebhooks = true
export function setMockWebhooks(on: boolean): void {
  mockWebhooks = on
}

/**
 * Plays a fresh installation: no repository, device, work item, card, decision or intake source,
 * no configuration repository and a profile without name, email and token. The dev server calls it
 * for ARGUS_MOCK_EMPTY=1. Nothing else reaches it, so a production build never holds it.
 */
export function setMockEmpty(): void {
  repositories.length = 0
  devices.length = 0
  items.length = 0
  cards.length = 0
  runs.length = 0
  history.length = 0
  decisions.length = 0
  records.length = 0
  for (const key of Object.keys(concepts)) delete concepts[key]
  for (const key of Object.keys(mockRepoSkills)) delete mockRepoSkills[key]
  for (const key of Object.keys(audits)) delete audits[key]
  profile = { git_name: '', git_email: '', token: null }
  identities = [{ id: 'prof_default', label: 'Personal', git_name: '', git_email: '', signing_key: '', default: true, confirmed: false }]
  registeredKeys.clear()
  emptyMockConfig()
}

const noHook = (): Webhook => ({
  state: 'off', reason_code: '', reason: '', token_kind: 'classic', verified_at: null, last_delivery_at: null,
})
const defaultPolicy = (): RepositoryPolicy => ({
  write_agent_files: true, change_instruction_files: true, write_skills: true, write_decisions: true, write_concept: true,
  use_repository_knowledge: true, argus_merges: true, pull_request_mode: 'ready', branch_done: 'owner', fork: '',
})
const knowledgeOf = (have: { agents: boolean; claude: boolean; link: boolean; skills: number; problems?: number; concept?: boolean }): RepoKnowledge => ({
  indexed: true, refreshed_at: new Date(Date.now() - 12 * MINUTE).toISOString(), error: '', note: '',
  has_agents_md: have.agents, has_claude_md: have.claude, has_skills_link: have.link, instruction_link: false,
  skill_count: have.skills, skill_problems: have.problems ?? 0, has_concept: have.concept ?? false, head_sha: '3f9c1d2a8b7e4c5d6f708192a3b4c5d6e7f80912',
  refreshing: false, prepare_open: false,
})
/** The skills the mock repositories carry. A repository without an entry has none. */
const mockRepoSkills: Record<string, KnowledgeItem[]> = {}
// A PUT changes the pause and nothing else.
const settings = {
  global_pause: false,
  owner_locale: 'en-US',
  owner_locale_set: false,
  // The switch "Propose learnings after a merge". It has its own route.
  propose_learnings: true,
  // The switch "Let the plan read repositories of earlier work". It has its own route.
  plan_reads_earlier_work: true,
}
// The profile of the mock user. Remove the token in the profile to see the setup flow. The
// mock takes a token that starts with ghp_ or github_pat_ and refuses every other text, as
// GitHub would refuse a token it does not know.
let profile: {
  git_name: string
  git_email: string
  confirmed?: boolean
  token: null | { kind: string; login: string; scopes: string[]; repositories: number; repositories_truncated: boolean; verified_at: string }
} = {
  git_name: 'Mock Owner',
  git_email: 'owner@example.org',
  token: { kind: 'classic', login: 'mock-owner', scopes: ['repo'], repositories: 7, repositories_truncated: false, verified_at: ago(2 * DAY) },
}

// The identity profiles. The default one mirrors git_name and git_email of the profile. The key of
// "Work" is the key of the device "studio", so the device card shows which profile uses it.
const studioKey = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockMockMockMockMockMockMockMockMockMockMock1'
const miniKey = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockMockMockMockMockMockMockMockMockMockMock2'
let identities: Omit<IdentityProfile, 'repositories' | 'fingerprint'>[] = [
  { id: 'prof_default', label: 'Personal', git_name: 'Mock Owner', git_email: 'owner@example.org', signing_key: '', default: true, confirmed: true },
  { id: 'prof_work', label: 'Work', git_name: 'Mock Owner', git_email: 'owner@work.example.org', signing_key: studioKey, default: false, confirmed: true },
]
// Which keys the GitHub account lists as signing keys. The mock plays "registered" for studio.
const registeredKeys = new Set<string>([studioKey])
const fingerprintOf = (key: string): string => (key === '' ? '' : `SHA256:${key.slice(-24)}`)
const profileOfRepository = (repository: { profile_id: string }): string =>
  identities.some((entry) => entry.id === repository.profile_id) ? repository.profile_id : (identities.find((entry) => entry.default)?.id ?? '')
// The profile as the API shows it: the default fields on top, every profile in the list.
function profileView(): unknown {
  const def = identities.find((entry) => entry.default)!
  return {
    ...profile,
    git_name: def.git_name,
    git_email: def.git_email,
    profiles: identities.map((entry) => ({
      ...entry,
      fingerprint: fingerprintOf(entry.signing_key),
      repositories: repositories.filter((r) => profileOfRepository(r) === entry.id).length,
    })),
  }
}
// Adds a profile (id null) or changes one. It checks like the server: the label, the identity,
// the key line, and for a GitHub user a verified address.
function saveIdentity(id: string | null, body: Record<string, unknown>): MockResponse {
  const label = String(body.label ?? '').trim()
  const name = String(body.git_name ?? '').trim()
  const email = String(body.git_email ?? '').trim()
  const key = String(body.signing_key ?? '').trim()
  if (label === '' || label.length > 64) return { status: 400, body: { error: 'bad label', msg: { key: 'err.labelInvalid' } } }
  if (name === '' || !/^[^@\s<>]+@[^@\s<>]+$/.test(email)) return fail(400, 'the name or the email is not valid')
  if (key !== '' && !/^ssh-\S+ [A-Za-z0-9+/=]+(\s.*)?$/.test(key)) return { status: 400, body: { error: 'bad key', msg: { key: 'err.keyInvalid' } } }
  if (mockWay === 'github' && !githubEmails.some((entry) => entry.email.toLowerCase() === email.toLowerCase())) {
    return { status: 400, body: { error: 'not verified', msg: { key: 'err.emailNotVerified' } } }
  }
  if (identities.some((entry) => entry.id !== id && entry.label.toLowerCase() === label.toLowerCase())) {
    return { status: 409, body: { error: 'label in use', msg: { key: 'err.labelTaken' } } }
  }
  const bare = key.split(/\s+/).slice(0, 2).join(' ')
  if (id === null) {
    identities = [...identities, { id: nextId('prof'), label, git_name: name, git_email: email, signing_key: bare, default: false, confirmed: true }]
    return ok(profileView())
  }
  if (!identities.some((entry) => entry.id === id)) return fail(404, 'not found')
  identities = identities.map((entry) => (entry.id === id ? { ...entry, label, git_name: name, git_email: email, signing_key: bare, confirmed: true } : entry))
  const def = identities.find((entry) => entry.default)
  if (def) profile = { ...profile, git_name: def.git_name, git_email: def.git_email }
  return ok(profileView())
}
const labelOf = (id: string): string => identities.find((entry) => entry.id === id)?.label ?? ''
const keyScopeGranted = (): boolean => mockWay !== 'github' || (profile.token?.scopes ?? []).includes('write:ssh_signing_key')
function keyStatuses(): SigningKeyStatus[] {
  const keys = [...new Set([...identities.map((entry) => entry.signing_key), studioKey, miniKey].filter((key) => key !== ''))]
  return keys.map((key) => {
    if (mockWay !== 'github' || !keyScopeGranted()) return { key, fingerprint: fingerprintOf(key), state: 'unavailable', can_register: false }
    const registered = registeredKeys.has(key)
    return { key, fingerprint: fingerprintOf(key), state: registered ? 'registered' : 'not_registered', can_register: !registered }
  })
}

// The way to sign in. 'github' plays Sign in with GitHub: the identity comes from the account,
// the token from the login, and the user confirms the email once. Open the mock with
// setMockWay('github') to see it. The state 'reauth' shows the notice to sign in again.
export type MockWay = 'owner' | 'github'
let mockWay: MockWay = 'owner'
let githubState: 'active' | 'reauth' = 'active'
const githubAccount = { id: '70595012', name: 'Mock Octocat' }
const githubEmails = [
  { email: '70595012+octocat@users.noreply.github.com', primary: false, noreply: true },
  { email: 'octocat@example.org', primary: true, noreply: false },
  { email: 'octocat@work.example.org', primary: false, noreply: false },
]
export function setMockWay(way: MockWay, state: 'active' | 'reauth' = 'active'): void {
  mockWay = way
  githubState = state
  if (way === 'github') {
    profile = {
      git_name: githubAccount.name,
      git_email: githubEmails[0]!.email,
      confirmed: false,
      token: { kind: 'oauth', login: 'octocat', scopes: ['repo', 'user:email', 'write:ssh_signing_key'], repositories: 0, repositories_truncated: false, verified_at: ago(1 * DAY) },
    }
  }
}
const setupComplete = (): boolean =>
  profile.git_name !== '' && profile.git_email !== '' && profile.token !== null && (mockWay !== 'github' || profile.confirmed === true)
// The step settings, in pipeline order. A PUT validates like the server and stores all or none.
const stepSettings = [
  { step: 'plan', model: 'claude-opus-5-5', effort: 'high' },
  { step: 'implement', model: 'claude-sonnet-5-5', effort: 'medium' },
  { step: 'rework', model: 'claude-sonnet-5-5', effort: 'medium' },
  { step: 'review', model: 'claude-opus-5-5', effort: 'high' },
  { step: 'learnings', model: 'claude-sonnet-5-5', effort: 'low' },
]
const efforts = ['low', 'medium', 'high', 'xhigh', 'max']
let counter = 100
const nextId = (prefix: string): string => `${prefix}_${(counter++).toString(36)}`

const repositories: Repository[] = [
  { id: 'repo_argus', name: 'acme/argus', default_branch: 'main', paused: false, created_at: ago(20 * DAY),
    profile_id: 'prof_default', profile_label: '',
    webhook: { ...noHook(), state: 'verified', verified_at: ago(19 * DAY), last_delivery_at: ago(5 * MINUTE) },
    knowledge: knowledgeOf({ agents: true, claude: true, link: true, skills: 2, problems: 1, concept: true }), policy: defaultPolicy() },
  { id: 'repo_infra', name: 'acme/infrastructure', default_branch: 'main', paused: true, created_at: ago(18 * DAY),
    profile_id: 'prof_work', profile_label: '',
    webhook: { ...noHook(), state: 'failed', reason_code: 'permission', reason: 'Not Found' },
    knowledge: knowledgeOf({ agents: true, claude: false, link: false, skills: 0, concept: true }), policy: defaultPolicy() },
  { id: 'repo_site', name: 'example-org/website', default_branch: 'trunk', paused: false, created_at: ago(5 * DAY),
    profile_id: 'prof_default', profile_label: '', webhook: noHook(),
    knowledge: knowledgeOf({ agents: false, claude: false, link: false, skills: 0 }), policy: defaultPolicy() },
  // A repository of other people: the careful preset, and the branches go to a fork.
  { id: 'repo_widget', name: 'widgets/widget', default_branch: 'main', paused: false, created_at: ago(4 * DAY),
    profile_id: 'prof_work', profile_label: '',
    webhook: noHook(),
    knowledge: knowledgeOf({ agents: true, claude: false, link: false, skills: 1 }),
    policy: {
      ...defaultPolicy(), write_agent_files: false, change_instruction_files: false, write_skills: false, write_decisions: false,
      write_concept: false, argus_merges: false, pull_request_mode: 'none', branch_done: 'upstream', fork: `${mockOwner}/widget`,
    } },
  // A repository without pull requests: Argus pushes the branch and the owner takes it from there.
  { id: 'repo_notes', name: 'acme/notes', default_branch: 'main', paused: false, created_at: ago(6 * DAY),
    profile_id: 'prof_default', profile_label: '',
    webhook: noHook(),
    knowledge: knowledgeOf({ agents: true, claude: true, link: true, skills: 0 }),
    policy: { ...defaultPolicy(), argus_merges: false, pull_request_mode: 'none', branch_done: 'owner' } },
]
const mockSkill = (repo: Repository, name: string, fields: Partial<KnowledgeItem>): KnowledgeItem => ({
  kind: 'skill', scope: 'repository', repository_id: repo.id, repository_name: repo.name, name, description: '', tags: [], paths: [],
  ci_job: '', source_url: `https://github.com/${repo.name}/blob/${repo.knowledge.head_sha}/.agents/skills/${name}/SKILL.md`,
  version: repo.knowledge.head_sha, problem: '', ...fields,
})
mockRepoSkills.repo_argus = [
  mockSkill(repositories[0]!, 'go-style', { description: 'How Go code is written here', tags: ['go'], paths: ['internal/**/*.go'], ci_job: 'lint' }),
  mockSkill(repositories[0]!, 'broken-skill', { problem: 'the file must start with a front matter block between two --- lines' }),
]
/** A repository with the label of its profile. A deleted profile falls back to the default. */
const repoView = (r: Repository): Repository => {
  const profile_id = profileOfRepository(r)
  return { ...r, profile_id, profile_label: labelOf(profile_id) }
}

/** What creating a hook answers: a login with GitHub lacks the scope, any other token works. */
function hookAfterCreate(): Webhook {
  const oauth = profile.token?.kind === 'oauth' && !profile.token.scopes.includes('admin:repo_hook')
  return { ...noHook(), state: oauth ? 'needs_scope' : 'pending', token_kind: profile.token?.kind ?? 'classic' }
}

/** The repositories with an open work item that writes the concept. */
const conceptItems = new Set<string>()
const mockHead ='3f9c2b7a1d4e5f60718293a4b5c6d7e8f9012345'

/** The fields of a concept that do not depend on its text: where the file lives and whether it exists. */
function conceptFile(repository: string, exists: boolean): Omit<Concept, 'text'> {
  return {
    source_url: exists ? `https://github.com/${repository}/blob/${mockHead}/docs/concept.md` : '',
    head_sha: mockHead,
    exists,
  }
}

const concepts: Record<string, Concept> = {
  repo_argus: {
    text: [
      '# Argus concept',
      '',
      'Argus runs many AI development tasks in parallel with little attention from the owner. The owner drops in an idea. Argus asks, researches, plans, builds, reviews and merges.',
      '',
      '> The owner is called only for decisions that need a human.',
      '',
      '## Goal',
      '',
      'An LLM session should never hold the state of the work. Argus moves that state into a database, so a step can start fresh and end before its context grows large.',
      '',
      '## Principles',
      '',
      '1. The scheduler is code. No session decides order, merge, repository scope or budget.',
      '2. State lives in the database. A session never has to remember anything across steps.',
      '3. One step, one fresh session, one small brief.',
      '4. A question to the owner is a card in the inbox, never text in a chat.',
      '',
      '## Pipeline',
      '',
      'Every work item walks through the same steps.',
      '',
      '| Step | Actor | Owner is called |',
      '|---|---|---|',
      '| Implement | Session | Only on a blocker |',
      '| Pre-checks | Code | No |',
      '| Review | Session | No |',
      '| Merge | Scheduler | No |',
      '',
      '### Pre-checks in code',
      '',
      'These run before a review session starts. A failure goes back to implement without a review.',
      '',
      '- CI is green on the head commit.',
      '- The diff touches test files when it touches code.',
      '- The diff stays inside the paths named by the plan.',
      '',
      '### Review mandate',
      '',
      'The verdict is structured: `approve` or `rework` with a list of findings.',
      '',
      '## Usage and budget',
      '',
      'Each run stores its tokens and an estimated cost. Cost figures on a subscription are estimates, not invoices.',
      '',
      '```sh',
      'task check',
      '```',
      '',
      '## Pipeline',
      '',
      'A second heading with the same text, to show that the anchors stay apart.',
      '',
      '<script>alert("this must not run")</script>',
      '',
    ].join('\n'),
    ...conceptFile('acme/argus', true),
  },
  repo_infra: {
    text: '# Infrastructure\n\nEverything is OpenTofu. Nothing is changed by hand.\n',
    ...conceptFile('acme/infrastructure', true),
  },
  repo_site: { text: '', ...conceptFile('example-org/website', false) },
}

// One window per verdict, for the usage view and the device card.
function mockLimit(type: string, fields: Partial<RateLimit>): RateLimit {
  return {
    type, status: 'allowed', utilization: 0.24, resets_at: new Date(now + 4 * DAY).toISOString(), seen_at: ago(5 * MINUTE),
    model: '', window_seconds: type === 'five_hour' ? 5 * 3600 : 7 * 86_400, verdict: 'unknown',
    runs_out_from: null, runs_out_to: null, lasts_until_reset: null, may_run_out: false, seen_on: 'studio-mac', devices: ['studio-mac'],
    ...fields,
  }
}

const mockLimits: RateLimit[] = [
  mockLimit('five_hour', {
    utilization: 0.62, resets_at: new Date(now + 2 * HOUR).toISOString(), status: 'allowed_warning', verdict: 'warning',
    runs_out_from: new Date(now + 50 * MINUTE).toISOString(), runs_out_to: new Date(now + 90 * MINUTE).toISOString(), lasts_until_reset: false,
  }),
  mockLimit('seven_day', {
    utilization: 0.24, verdict: 'ok', lasts_until_reset: true,
    runs_out_from: new Date(now + 9 * DAY).toISOString(), runs_out_to: new Date(now + 14 * DAY).toISOString(),
    devices: ['studio-mac', 'mini-office'],
  }),
  mockLimit('seven_day_opus', {
    utilization: 0.82, status: 'allowed_warning', model: 'opus', verdict: 'warning',
    runs_out_from: new Date(now + 2 * DAY + 14 * HOUR).toISOString(), runs_out_to: new Date(now + 3 * DAY + 13 * HOUR).toISOString(), lasts_until_reset: false,
  }),
  // Only the faster estimate is before the reset: the later end is the reset itself.
  mockLimit('seven_day_haiku', {
    utilization: 0.55, status: 'allowed_warning', model: 'haiku', verdict: 'warning', may_run_out: true,
    runs_out_from: new Date(now + 3 * DAY).toISOString(), runs_out_to: new Date(now + 4 * DAY).toISOString(), lasts_until_reset: false,
  }),
  mockLimit('seven_day_sonnet', { utilization: 1, status: 'rejected', model: 'sonnet', verdict: 'reached' }),
  mockLimit('seven_day_new', { utilization: 0.05, status: 'something_new', model: 'new', verdict: 'unknown', seen_at: ago(3 * HOUR) }),
]

const okProtocol: Device['protocol'] = { state: 'ok', runner: 1, min_runner: 1, server: 1, server_version: '0.2.0' }

const devices: Device[] = [
  {
    id: 'dev_studio', name: 'studio', slots: 4, busy: 2, online: true, revoked: false, last_seen_at: ago(20_000), created_at: ago(19 * DAY),
    // A healthy device: every check passed, the optional one too.
    inventory: {
      os: 'darwin', arch: 'arm64', cpu_cores: 12, runner_version: '0.2.0', claude_version: '2.1.332', git_version: '2.52.0', mise_version: '2026.12.0',
      checks: [
        { id: 'git', required: true, ok: true, version: '2.52.0' },
        { id: 'claude', required: true, ok: true, version: '2.1.332' },
        { id: 'claude_login', required: true, ok: true },
        { id: 'sandbox', required: true, ok: true, version: 'seatbelt' },
        { id: 'signing', required: true, ok: true, version: 'ssh-ed25519' },
        { id: 'mise', required: true, ok: true, version: '2026.12.0' },
        { id: 'container_runtime', required: false, ok: true, version: 'podman 5.6.1' },
      ],
      // A made up key in the OpenSSH one line form. It belongs to nothing.
      signing_key: 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockMockMockMockMockMockMockMockMockMockMock1 argus-runner@studio',
    },
    rate_limits: mockLimits.map((l) => ({ ...l, devices: ['studio-mac'] })),
    protocol: okProtocol,
  },
  {
    // A required check failed, an optional one is absent, and one id is newer than the app.
    id: 'dev_mini', name: 'mini-office', slots: 2, busy: 0, online: true, revoked: false, last_seen_at: ago(40_000), created_at: ago(3 * DAY),
    inventory: {
      os: 'linux', arch: 'arm64', cpu_cores: 4, runner_version: '0.2.0', claude_version: '2.1.330', git_version: '2.47.1', mise_version: '2026.11.4',
      checks: [
        { id: 'git', required: true, ok: true, version: '2.47.1' },
        { id: 'claude', required: true, ok: true, version: '2.1.330' },
        { id: 'claude_login', required: true, ok: false, detail: 'Claude Code is not logged in. Run `claude` once on the device and log in.' },
        { id: 'sandbox', required: true, ok: true, version: 'bubblewrap 0.11.0' },
        { id: 'signing', required: true, ok: false, detail: 'git could not sign a test commit with the key of this device.' },
        { id: 'mise', required: true, ok: true, version: '2026.11.4' },
        { id: 'container_runtime', required: false, ok: false, detail: 'Neither podman nor docker was found on the PATH.' },
        { id: 'disk_space', required: false, ok: true, version: '212 GB free' },
      ],
      signing_key: 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMockMockMockMockMockMockMockMockMockMockMock2 argus-runner@mini-office',
    },
    rate_limits: [],
    protocol: okProtocol,
  },
  {
    // An older runner: it sends versions only, no checks, and no protocol.
    id: 'dev_nuc', name: 'nuc-basement', slots: 2, busy: 0, online: false, revoked: false, last_seen_at: ago(7 * HOUR), created_at: ago(12 * DAY),
    inventory: { os: 'linux', arch: 'amd64', cpu_cores: 8, runner_version: '0.1.0', claude_version: '2.1.330', git_version: '2.47.1', mise_version: '' },
    rate_limits: [],
    protocol: { state: 'runner_too_old', runner: 0, min_runner: 1, server: 1, server_version: '0.2.0' },
  },
  {
    id: 'dev_old', name: 'old-laptop', slots: 1, busy: 0, online: false, revoked: true, last_seen_at: ago(11 * DAY), created_at: ago(19 * DAY),
    inventory: { os: 'darwin', arch: 'amd64', cpu_cores: 4, runner_version: '0.0.9', claude_version: '', git_version: '2.39.5', mise_version: '2026.11.2' },
    rate_limits: [],
    protocol: { state: 'runner_too_old', runner: 0, min_runner: 1, server: 1, server_version: '0.2.0' },
  },
]

type Stored = WorkItemDetail

const models = ['claude-fable-5-2', 'claude-sonnet-5', '']
const runs: Run[] = []
const audits: Record<string, AuditEntry[]> = {}
const cards: Card[] = []

function makeRun(item: { id: string }, step: string, startedAgo: number, status: string, extra: Partial<Run> = {}): Run {
  const wall = between(90, 1500)
  const context = extra.context_tokens ?? between(38_000, 168_000)
  const running = status === 'running'
  const run: Run = {
    id: nextId('run'),
    work_item_id: item.id,
    step,
    device_id: 'dev_studio',
    device_name: 'studio',
    session_id: `sess-${between(100000, 999999)}`,
    model: step === 'review' ? 'claude-sonnet-5' : 'claude-fable-5-2',
    effort: step === 'review' ? 'high' : 'medium',
    model_used: running ? '' : step === 'review' ? 'claude-sonnet-5' : 'claude-fable-5-2',
    // A cancelled run of the old laptop started before a version was active.
    config_commit: status === 'cancelled' ? '' : configActiveCommit(),
    status,
    started_at: ago(startedAgo),
    finished_at: running ? null : ago(Math.max(0, startedAgo - wall * 1000)),
    usage: usage(between(2000, 22_000), between(1500, 14_000), between(150_000, 2_400_000), between(20_000, 160_000), running ? 0 : wall),
    context_tokens: context,
    result: {},
    error: '',
    ...extra,
  }
  runs.push(run)
  return run
}

function audit(itemId: string, atAgo: number, event: string, reason: string, sha = ''): void {
  ;(audits[itemId] ??= []).push({ at: ago(atAgo), event, sha, reason })
}

function makeItem(fields: Partial<Stored> & Pick<Stored, 'id' | 'repository_id' | 'title' | 'phase' | 'next_step'>): Stored {
  const repository = repositories.find((r) => r.id === fields.repository_id)
  return {
    repository_name: repository?.name ?? '',
    priority: 1,
    rework_rounds: 0,
    attempts: 1,
    paused: false,
    head_sha: '',
    branch: '',
    commit_type: '',
    branch_slug: '',
    pr_number: 0,
    pr_url: '',
    card_reason: '',
    created_at: ago(DAY),
    started_at: null,
    parent_id: '',
    plan_rounds: 0,
    waits_for: [],
    children_total: 0,
    children_done: 0,
    cleanup_pending: false,
    cleanup_failed: false,
    delete_requested: false,
    pipeline: '',
    stage: '',
    usage: zeroUsage(),
    body: '## Goal\n\nDescribe the change.\n',
    planned_paths: [],
    generated_paths: [],
    skills: [],
    references: [],
    plan_references: [],
    plan_references_editable: false,
    feedback: '',
    limits: { ...defaultLimits },
    runs: [],
    cards: [],
    audit: [],
    plan: null,
    children: [],
    parent: null,
    depends_on: [],
    earlier_work: [],
    learning: null,
    ...fields,
  }
}

const sha = (): string => Array.from({ length: 40 }, () => '0123456789abcdef'[between(0, 15)]).join('')

const items: Stored[] = [
  makeItem({
    id: 'wi_push', repository_id: 'repo_argus', title: 'Send a web push when a card opens', phase: 'running', next_step: 'review',
    rework_rounds: 1, branch: 'feat/send-web-push', commit_type: 'feat', branch_slug: 'send-web-push', head_sha: sha(), pr_number: 12, pr_url: 'https://github.com/acme/argus/pull/12',
    created_at: ago(9 * HOUR), started_at: ago(8 * HOUR), priority: 2,
    body: '## Goal\n\nThe owner gets a **web push** when a card opens.\n\n## Steps\n\n1. Store subscriptions per browser.\n2. Sign the push with the VAPID key.\n3. Send `api.PushMessage` as JSON.\n\n## Not in scope\n\n- No e-mail fallback.\n- No grouping of notifications.\n\n```go\ntype PushMessage struct {\n    Title string `json:"title"`\n}\n```\n\n<script>alert("this must not run")</script>\n',
    planned_paths: ['internal/push/', 'internal/server/push.go', 'db/migrations/'],
    generated_paths: ['internal/store/queries.sql.go'],
    feedback: 'The review found a missing test for an expired subscription. Add it, then the review runs again.',
  }),
  makeItem({
    id: 'wi_budget', repository_id: 'repo_argus', title: 'Spread the weekly limit over the week', phase: 'waiting_owner', next_step: 'implement',
    card_reason: 'budget', attempts: 2, branch: 'perf/spread-weekly-limit', commit_type: 'perf', branch_slug: 'spread-weekly-limit', created_at: ago(2 * DAY), started_at: ago(30 * HOUR),
    planned_paths: ['internal/scheduler/'],
  }),
  makeItem({
    id: 'wi_question', repository_id: 'repo_site', title: 'Rework the legal pages for the new theme', phase: 'waiting_owner', next_step: 'implement',
    card_reason: 'question', created_at: ago(26 * HOUR), started_at: ago(25 * HOUR), priority: 0,
  }),
  makeItem({
    id: 'wi_ci', repository_id: 'repo_argus', title: 'Pre-check: the diff stays inside the planned paths', phase: 'waiting_ci', next_step: 'precheck',
    branch: 'feat/precheck-planned-paths', commit_type: 'feat', branch_slug: 'precheck-planned-paths', head_sha: sha(), pr_number: 11, pr_url: 'https://github.com/acme/argus/pull/11',
    created_at: ago(5 * HOUR), started_at: ago(4 * HOUR),
  }),
  makeItem({
    id: 'wi_rework', repository_id: 'repo_argus', title: 'Runner: resume a lost session from the database', phase: 'waiting_owner', next_step: 'rework',
    card_reason: 'rework_cap', rework_rounds: 5, attempts: 1, branch: 'fix/resume-lost-session', commit_type: 'fix', branch_slug: 'resume-lost-session', head_sha: sha(), pr_number: 9,
    pr_url: 'https://github.com/acme/argus/pull/9', created_at: ago(3 * DAY), started_at: ago(3 * DAY - HOUR),
  }),
  makeItem({
    id: 'wi_ready', repository_id: 'repo_infra', title: 'Add the ruleset for release branches', phase: 'ready', next_step: 'implement',
    paused: true, created_at: ago(40 * MINUTE), attempts: 0, commit_type: 'ci', branch_slug: 'ruleset-release-branches',
  }),
  makeItem({
    id: 'wi_unavail', repository_id: 'repo_site', title: 'Update the build image to node 24', phase: 'waiting_owner', next_step: 'precheck',
    card_reason: 'unavailable', branch: 'build/node-24-image', commit_type: 'build', branch_slug: 'node-24-image', head_sha: sha(), pr_number: 31, pr_url: 'https://github.com/example-org/website/pull/31',
    created_at: ago(7 * HOUR), started_at: ago(6 * HOUR),
  }),
  makeItem({
    id: 'wi_done', repository_id: 'repo_argus', title: 'Add the PostgreSQL store', phase: 'done', next_step: 'merge',
    rework_rounds: 2, branch: 'feat/postgresql-store', commit_type: 'feat', branch_slug: 'postgresql-store', head_sha: sha(), pr_number: 5, pr_url: 'https://github.com/acme/argus/pull/5',
    created_at: ago(4 * DAY), started_at: ago(4 * DAY - HOUR),
  }),
  makeItem({
    id: 'wi_cancelled', repository_id: 'repo_argus', title: 'Terminal UI for the inbox', phase: 'cancelled', next_step: 'implement',
    created_at: ago(6 * DAY), started_at: ago(6 * DAY - HOUR),
  }),
  // A plan at the gate, with a proposed change of the concept.
  makeItem({
    id: 'wi_gate', repository_id: 'repo_argus', title: 'Let the owner decide on a plan before work starts', phase: 'waiting_owner', next_step: 'plan',
    card_reason: 'plan_gate', plan_rounds: 1, attempts: 0, created_at: ago(3 * HOUR), started_at: ago(2.5 * HOUR),
    body: 'Before a session builds anything, a plan should go to the owner. The plan may split the work into slices.',
    plan_references: [{ repository: 'example-org/website', why: 'earlier work: Add the PostgreSQL store', source: 'earlier' }],
    earlier_work: [
      {
        id: 'wi_done', title: 'Add the PostgreSQL store', summary: 'The store keeps work items, runs and plans in PostgreSQL.',
        repository_name: 'acme/argus', pr_number: 5, pr_url: 'https://github.com/acme/argus/pull/5',
      },
    ],
  }),
  // A parent whose slices are in work. The first one is merged, the second one waits for it.
  makeItem({
    id: 'wi_parent', repository_id: 'repo_argus', title: 'Show the usage per step type', phase: 'waiting_children', next_step: 'plan',
    plan_rounds: 1, attempts: 0, created_at: ago(2 * DAY), started_at: ago(2 * DAY - HOUR), children_total: 2, children_done: 1,
    body: 'Show the usage per step type in the charts.',
  }),
  makeItem({
    id: 'wi_slice_1', repository_id: 'repo_argus', title: 'Group the usage report by step type', phase: 'done', next_step: 'merge',
    parent_id: 'wi_parent', created_at: ago(DAY + 20 * HOUR), started_at: ago(DAY + 19 * HOUR), branch: 'feat/usage-by-step-type', commit_type: 'feat', branch_slug: 'usage-by-step-type', head_sha: sha(),
    pr_number: 14, pr_url: 'https://github.com/acme/argus/pull/14', planned_paths: ['internal/server/'],
  }),
  makeItem({
    id: 'wi_slice_2', repository_id: 'repo_argus', title: 'Chart the usage per step type', phase: 'ready', next_step: 'implement',
    parent_id: 'wi_parent', created_at: ago(DAY + 20 * HOUR), attempts: 0, planned_paths: ['web/src/views/'],
  }),
]

function slice(key: string, title: string, lines: number, depends: string[], paths: string[]): Slice {
  return {
    key,
    type: 'feat',
    branch: `plan-gate-${key}`,
    title,
    description: `Build **${title.toLowerCase()}**.\n\nKeep the change small and covered by tests.`,
    acceptance: [`${title} works`, 'The tests pass'],
    depends_on: depends,
    estimated_lines: lines,
    planned_paths: paths,
    generated_paths: [],
  }
}

function proposePlan(item: Stored): void {
  const concept = (concepts[item.repository_id] ?? { text: '' }).text
  item.plan = {
    round: item.plan_rounds || 1,
    state: 'proposed',
    summary: 'Two slices: the store first, then the web app. The concept needs a plan step in the pipeline.',
    base_sha: sha(),
    edited: false,
    comment: '',
    created_at: ago(2.5 * HOUR),
    decided_at: null,
    plan: '## Plan\n\nAdd the plan gate to the work item page.\n\n- The server stores the plan.\n- The web app shows it.\n',
    slices: [
      slice('store', 'Store the plan', 400, [], ['internal/store/']),
      { ...slice('web', 'Show the plan gate', 650, ['store'], ['web/src/components/']), skills: ['repo:web-conventions', 'global:review'],
        references: [{ repository: 'example-org/website', why: 'built the same list view first' }] },
    ],
    concept_change: {
      reason: 'The concept does not name the plan step, and the owner now decides on a plan before work starts.',
      text: concept.replace(
        '| Implement | Session | Only on a blocker |',
        '| Plan | Session | Always, at the plan gate |\n| Implement | Session | Only on a blocker |',
      ),
    },
    concept_state: 'proposed',
    concept_stale: false,
    adrs: [
      {
        title: 'The owner decides on a plan before work starts',
        context: 'A session that plans and implements in one go builds what nobody agreed to.',
        decision: 'Every idea goes through a plan step. The owner approves, edits or sends back the plan.',
        consequences: 'One more gate per idea. Slices that are ready skip it.',
      },
      {
        title: 'Passkeys are the first login method of every web app',
        context: 'Two apps researched passkey login on their own and reached the same result.',
        decision: 'A web app offers passkeys first and keeps a password as the fallback.',
        consequences: 'Every app needs a recovery path for a lost device.',
        global: true,
      },
    ],
    adr_states: [{ state: 'proposed' }, { state: 'proposed' }],
    global_skills: [
      {
        name: 'passkey-login',
        description: 'Add passkey login to a web app with WebAuthn.',
        text: '---\nname: passkey-login\ndescription: Add passkey login to a web app with WebAuthn.\n---\n\n# Passkey login\n\n1. Register the credential with the server challenge.\n2. Verify the assertion on the server.\n3. Keep a recovery path for a lost device.\n',
      },
    ],
    skill_states: [{ state: 'proposed' }],
    // The state defines two development pipelines, so the owner may choose one per slice.
    pipelines: [
      { name: 'default', description: 'Turns one planned slice into a merged pull request. Use it for every slice.', default: true },
      { name: 'docs', description: 'Use for slices that change documentation only.', default: false },
    ],
    // The refinement pipeline has two own steps that read the plan before the owner sees it.
    checks: [
      {
        step_id: 'architecture', state: 'done', blocking: true, verdict: 'approve', error: '', run_id: '',
        summary: 'The store stays below the web app. No slice reaches across a layer.', findings: [],
      },
      {
        step_id: 'sizes', state: 'done', blocking: false, verdict: 'approve', error: '', run_id: '',
        summary: 'Both slices are below the limit of changed lines.', findings: [],
      },
    ],
    sent_back_by: '',
  }
  for (const planned of item.plan.slices) planned.pipeline = 'default'
}

/** The own steps of the refinement pipeline of an item, derived from the checks of its plan, for the mock. */
function refinementSteps(item: Stored): PipelineStep[] {
  return (item.plan?.checks ?? []).map((check) => ({
    id: check.step_id,
    kind: 'session',
    provider: 'claude',
    brief: 'Check the plan.',
    access: 'read',
    result: check.blocking ? 'blocking' : 'notes',
  }))
}

/** The steps of the development pipeline `default`, with one own step, for the mock. */
const mockPipelineSteps: PipelineStep[] = [
  { id: 'implement', kind: 'implement', provider: 'claude', model: 'claude-sonnet-5-5', effort: 'medium' },
  { id: 'security', kind: 'session', provider: 'claude', model: 'claude-sonnet-5-5', effort: 'medium', brief: 'Look for leaked secrets.', access: 'read', result: 'blocking' },
  { id: 'precheck', kind: 'precheck' },
  { id: 'review', kind: 'review', provider: 'claude', model: 'claude-opus-5-5', effort: 'high' },
  { id: 'merge', kind: 'merge' },
]

/** A pipeline with three own steps: two read the change, one writes the docs. Items of the mock use it to show each state of an own step. */
const careSteps: PipelineStep[] = [
  { id: 'implement', kind: 'implement', provider: 'claude', model: 'claude-sonnet-5-5', effort: 'medium' },
  { id: 'lint', kind: 'session', provider: 'claude', model: 'claude-sonnet-5-5', effort: 'low', brief: 'Check the style of the change.', access: 'read', result: 'notes' },
  { id: 'security', kind: 'session', provider: 'claude', model: 'claude-sonnet-5-5', effort: 'medium', brief: 'Look for leaked secrets.', access: 'read', result: 'blocking' },
  { id: 'docs-check', kind: 'session', provider: 'claude', model: 'claude-sonnet-5-5', effort: 'low', brief: 'Update the docs the change touches.', access: 'write', result: 'notes' },
  { id: 'precheck', kind: 'precheck' },
  { id: 'review', kind: 'review', provider: 'claude', model: 'claude-opus-5-5', effort: 'high' },
  { id: 'merge', kind: 'merge' },
]
const stepsOfPipeline = (name: string): PipelineStep[] => (name === 'careful' ? careSteps : mockPipelineSteps)

// The finished work item has learnings that wait for the owner: one global skill and one record.
{
  const finished = items.find((item) => item.id === 'wi_done')
  if (finished) {
    finished.learning = {
      state: 'proposed',
      reason: '',
      summary: 'The passkey flow is reusable beyond this repository.',
      adrs: [
        {
          title: 'Offer passkeys before passwords',
          context: 'The passkey flow replaced the password form in this change.',
          decision: 'A web app offers passkeys first and keeps a password as the fallback.',
          consequences: 'Every app needs a recovery path for a lost device.',
          global: true,
        },
        {
          title: 'Keep a recovery path for every login',
          context: 'A lost device locked the owner out during the passkey change.',
          decision: 'Every login method of a web app has a recovery path that needs no device.',
          consequences: 'One more flow to build and to test.',
          global: true,
        },
      ],
      adr_states: [{ state: 'proposed' }, { state: 'proposed' }],
      global_skills: [
        {
          name: 'passkey-login',
          description: 'Add passkey login to a web app with WebAuthn.',
          text: '---\nname: passkey-login\ndescription: Add passkey login to a web app with WebAuthn.\n---\n\n# Passkey login\n\n1. Register the credential with the server challenge.\n2. Verify the assertion on the server.\n',
        },
      ],
      skill_states: [{ state: 'proposed' }],
      created_at: ago(2 * HOUR),
      updated_at: ago(HOUR),
      decided_at: null,
    }
  }
}

// Runs and audit entries.
{
  const push = items[0] as Stored
  audit(push.id, 8 * HOUR, 'start', 'implement starts on studio, a slot is free and no planned path overlaps')
  makeRun(push, 'implement', 8 * HOUR - 5000, 'succeeded', { result: { summary: 'Added the subscription store, the VAPID signer and the push on card open. Opened draft pull request #12.' } })
  audit(push.id, 7 * HOUR, 'wait_ci', 'waiting for CI on the head commit', sha())
  audit(push.id, 6.6 * HOUR, 'precheck', 'CI is green, the diff touches tests and stays inside the planned paths', sha())
  makeRun(push, 'review', 6.5 * HOUR, 'succeeded', {
    result: {
      summary: 'The change does what the plan asks. One case has no test.',
      verdict: 'rework',
      findings: ['No test covers a subscription the push service answers with 410 Gone.', 'The VAPID subject is hard coded, the plan asks for a setting.'],
    },
  })
  audit(push.id, 6.2 * HOUR, 'rework', 'review verdict is rework with 2 findings, round 1 of 5')
  makeRun(push, 'rework', 6.2 * HOUR - 4000, 'failed', { error: 'git push failed: remote rejected (pre-receive hook declined)', usage: usage(4100, 2300, 310_000, 38_000, 420) })
  audit(push.id, 5.9 * HOUR, 'retry', 'the run failed, attempt 2 of 3')
  makeRun(push, 'rework', 5.9 * HOUR - 3000, 'succeeded', { result: { summary: 'Added the test for an expired subscription and the setting for the VAPID subject.' } })
  audit(push.id, 22 * MINUTE, 'start', 'review starts on studio for the new head commit', push.head_sha)
  makeRun(push, 'review', 21 * MINUTE, 'running', { context_tokens: 61_400 })

  const budget = items[1] as Stored
  audit(budget.id, 30 * HOUR, 'start', 'implement starts on nuc-basement')
  makeRun(budget, 'implement', 30 * HOUR - 4000, 'lost', { device_id: 'dev_nuc', device_name: 'nuc-basement', error: 'the lease expired, the device went silent' })
  audit(budget.id, 29 * HOUR, 'requeue', 'the lease expired, the step returns to the queue')
  makeRun(budget, 'implement', 28 * HOUR, 'over_budget', { context_tokens: 163_200, error: 'stopped at the context limit of 150000 tokens' })
  audit(budget.id, 27.5 * HOUR, 'escalate', 'the step went over its budget, a card opens')

  const question = items[2] as Stored
  audit(question.id, 25 * HOUR, 'start', 'implement starts on studio')
  makeRun(question, 'implement', 25 * HOUR - 2000, 'succeeded', { result: { summary: 'Stopped to ask the owner.', question: 'The imprint names two companies. Which one is the publisher of the new site?' } })
  audit(question.id, 24.6 * HOUR, 'escalate', 'the session asked the owner, a card opens')

  const ci = items[3] as Stored
  audit(ci.id, 4 * HOUR, 'start', 'implement starts on studio')
  makeRun(ci, 'implement', 4 * HOUR - 3000, 'succeeded', { result: { summary: 'Added the path pre-check with a tolerance for files next to a planned file.' } })
  audit(ci.id, 3.5 * HOUR, 'wait_ci', 'waiting for CI on the head commit', ci.head_sha)

  const rework = items[4] as Stored
  audit(rework.id, 3 * DAY - HOUR, 'start', 'implement starts on studio')
  makeRun(rework, 'implement', 3 * DAY - HOUR - 1000, 'succeeded', { result: { summary: 'Opened draft pull request #9.' } })
  for (let round = 1; round <= 5; round++) {
    const base = 3 * DAY - HOUR - round * 5 * HOUR
    makeRun(rework, 'review', base, 'succeeded', { result: { summary: `Round ${round}: the resume path still drops the session id.`, verdict: 'rework', findings: ['The session id is not written before the first heartbeat.'] } })
    audit(rework.id, base - 20 * MINUTE, 'rework', `review verdict is rework, round ${round} of 5`)
    makeRun(rework, 'rework', base - 30 * MINUTE, 'succeeded', { result: { summary: `Round ${round}: moved the write of the session id.` } })
  }
  audit(rework.id, 8 * HOUR, 'escalate', 'the rework cap of 5 rounds is reached, a card opens')

  const unavailable = items[6] as Stored
  audit(unavailable.id, 6 * HOUR, 'start', 'implement starts on studio')
  makeRun(unavailable, 'implement', 6 * HOUR - 2000, 'succeeded', { result: { summary: 'Bumped the build image and the lock file.' } })
  audit(unavailable.id, 5 * HOUR, 'escalate', 'the CI gate is unavailable: GitHub answered 503 three times', unavailable.head_sha)

  const done = items[7] as Stored
  audit(done.id, 4 * DAY - HOUR, 'start', 'implement starts on studio')
  makeRun(done, 'implement', 4 * DAY - HOUR - 1000, 'succeeded', { result: { summary: 'Added migrations, queries and the store with tests.' } })
  makeRun(done, 'review', 4 * DAY - 3 * HOUR, 'succeeded', { result: { summary: 'Two findings.', verdict: 'rework', findings: ['A query misses the workspace filter.', 'The migration has no down step.'] } })
  makeRun(done, 'rework', 4 * DAY - 4 * HOUR, 'succeeded', { result: { summary: 'Fixed both findings.' } })
  makeRun(done, 'review', 4 * DAY - 5 * HOUR, 'succeeded', { result: { summary: 'One finding left.', verdict: 'rework', findings: ['The store test does not cover a cancelled context.'] } })
  makeRun(done, 'rework', 4 * DAY - 6 * HOUR, 'succeeded', { result: { summary: 'Added the test.' } })
  makeRun(done, 'review', 4 * DAY - 7 * HOUR, 'succeeded', { result: { summary: 'The change matches the plan and is covered by tests.', verdict: 'approve' } })
  makeRun(done, 'session_read', 4 * DAY - 1.5 * HOUR, 'succeeded', { step_id: 'security', result: { summary: 'No secret found.', verdict: 'approve' } })
  done.pipeline = 'default'
  audit(done.id, 4 * DAY - 7.4 * HOUR, 'merge', 'verdict approve and CI green on the head commit', done.head_sha)

  const cancelled = items[8] as Stored
  audit(cancelled.id, 6 * DAY - HOUR, 'start', 'implement starts on old-laptop')
  makeRun(cancelled, 'implement', 6 * DAY - HOUR - 1000, 'cancelled', { device_id: 'dev_old', device_name: 'old-laptop', model: '', effort: '', model_used: '' })
  audit(cancelled.id, 6 * DAY - 2 * HOUR, 'stop', 'the owner cancelled the work item')

  const gate = items[9] as Stored
  audit(gate.id, 2.5 * HOUR, 'step_started', 'step plan started')
  makeRun(gate, 'plan', 2.5 * HOUR - 3000, 'succeeded', { result: { summary: 'Two slices: the store first, then the web app.' } })
  audit(gate.id, 2 * HOUR, 'planned', 'owner called: plan round 1 of 3, 2 slices: Two slices: the store first, then the web app.')
  proposePlan(gate)

  const parent = items[10] as Stored
  audit(parent.id, 2 * DAY - HOUR, 'step_started', 'step plan started')
  makeRun(parent, 'plan', 2 * DAY - HOUR - 3000, 'succeeded', { result: { summary: 'Two slices.' } })
  audit(parent.id, 2 * DAY - 2 * HOUR, 'plan_approved', 'plan approved with 2 slices: Approved')
  proposePlan(parent)
  if (parent.plan) {
    parent.plan.state = 'approved'
    parent.plan.concept_change = undefined
    parent.plan.concept_state = 'none'
    parent.plan.adrs = []
    parent.plan.adr_states = []
    parent.plan.global_skills = []
    parent.plan.skill_states = []
    parent.plan.decided_at = ago(2 * DAY - 2 * HOUR)
  }
  const slice1 = items[11] as Stored
  const slice2 = items[12] as Stored
  slice2.waits_for = []
  slice2.depends_on = [{ id: slice1.id, title: slice1.title, phase: slice1.phase }]
  audit(slice1.id, DAY + 20 * HOUR, 'sliced', 'slice 1 of 2 of "Show the usage per step type"')
  audit(slice2.id, DAY + 20 * HOUR, 'sliced', 'slice 2 of 2 of "Show the usage per step type"')
}

function card(id: string, item: Stored, reason: string, question: string, openedAgo: number, answer: string | null = null, answeredAgo = 0): void {
  cards.push({
    id,
    work_item_id: item.id,
    work_item_title: item.title,
    repository_name: item.repository_name,
    reason,
    question,
    options: [],
    recommend: 0,
    answer,
    opened_at: ago(openedAgo),
    answered_at: answer === null ? null : ago(answeredAgo),
    withdrawn_at: null,
  })
}

card('card_1', items[1] as Stored, 'budget', 'The step "implement" stopped at 163,200 context tokens. The limit is 150,000.\n\nContinue with a fresh session, or change the plan?', 27.5 * HOUR)
card('card_2', items[2] as Stored, 'question', 'The imprint names two companies. Which one is the publisher of the new site?\n\nThe privacy page depends on the answer.', 24.6 * HOUR)
card('card_3', items[4] as Stored, 'rework_cap', 'The review asked for rework 5 times. The last finding:\n\n- The session id is not written before the first heartbeat.\n\nContinue with more rounds, or take over?', 8 * HOUR)
card('card_4', items[6] as Stored, 'unavailable', 'The CI gate is unavailable: GitHub answered 503 three times in a row.\n\nContinue to try again.', 5 * HOUR)
card('card_5', items[7] as Stored, 'question', 'Should the store keep soft deleted work items?', 4 * DAY - 2 * HOUR, 'No. Delete them, the audit log is enough.', 4 * DAY - 2.5 * HOUR)
card('card_6', items[0] as Stored, 'attempts', 'The step "rework" failed 2 times: git push failed.', 6 * HOUR, 'Continue', 5.95 * HOUR)
card('card_7', items[9] as Stored, 'plan_gate', 'plan round 1 of 3, 2 slices: Two slices: the store first, then the web app.', 2 * HOUR)

/** Gives a card its choices, as the server does when it opens the card. */
function choices(id: string, options: CardOption[], recommend = 0): void {
  const found = cards.find((c) => c.id === id)
  if (!found) return
  found.options = options
  found.recommend = recommend
}
const continueOrCancel: CardOption[] = [
  { key: 'continue', label: 'Continue' },
  { key: 'cancel', label: 'Cancel the work item' },
]
choices('card_1', continueOrCancel)
choices('card_2', [{ label: 'Example Org GmbH' }, { label: 'Example Org Services UG' }], 1)
choices('card_3', continueOrCancel)
choices('card_4', continueOrCancel)

// ---- more states, so that every page and every card can be seen -----------------------------------

const cancelOption: CardOption = { key: 'cancel', label: 'Cancel the work item' }
const newBranch = (slug: string, type = 'feat'): Partial<Stored> => ({
  branch: `${type}/${slug}`, commit_type: type, branch_slug: slug, head_sha: sha(),
})

// An idea that a plan session reads right now.
{
  const planning = makeItem({
    id: 'wi_planning', repository_id: 'repo_argus', title: 'Mail a weekly summary to the owner', phase: 'running', next_step: 'plan',
    attempts: 0, created_at: ago(15 * MINUTE), started_at: ago(10 * MINUTE),
    body: 'Once a week the owner gets one mail with what was merged, what waits and what it cost.',
  })
  items.push(planning)
  audit(planning.id, 10 * MINUTE, 'step_started', 'step plan started')
  makeRun(planning, 'plan', 10 * MINUTE, 'running', { context_tokens: 22_000 })
}

// A plan at the gate whose checks of the refinement pipeline left notes and open findings.
{
  const gate = makeItem({
    id: 'wi_gate_checks', repository_id: 'repo_argus', title: 'Let a session take over a stuck work item', phase: 'waiting_owner', next_step: 'plan',
    card_reason: 'plan_gate', plan_rounds: 2, attempts: 0, created_at: ago(5 * HOUR), started_at: ago(4.5 * HOUR),
    body: 'When a work item is stuck, the owner should be able to hand it to a fresh session with the findings so far.',
  })
  items.push(gate)
  audit(gate.id, 4.5 * HOUR, 'step_started', 'step plan started')
  makeRun(gate, 'plan', 4.5 * HOUR - 3000, 'succeeded', { result: { summary: 'Round 1: two slices.' } })
  audit(gate.id, 4 * HOUR, 'plan_rejected', 'plan sent back, round 2 follows: Split the store change from the web change.')
  makeRun(gate, 'plan', 3 * HOUR, 'succeeded', { result: { summary: 'Round 2: the store and the web app are apart.' } })
  audit(gate.id, 2.4 * HOUR, 'planned', 'owner called: plan round 2 of 3, 2 slices: Round 2: the store and the web app are apart.')
  proposePlan(gate)
  if (gate.plan) {
    gate.plan.round = 2
    gate.plan.concept_change = undefined
    gate.plan.concept_state = 'none'
    gate.plan.checks = [
      {
        step_id: 'architecture', state: 'done', blocking: true, verdict: 'rework', error: '', run_id: '',
        summary: 'The web slice reads the store directly. It should go through the API.',
        findings: ['Slice "web" imports the store package. Use the HTTP client instead.', 'The plan names no migration for the new column.'],
      },
      {
        step_id: 'sizes', state: 'done', blocking: false, verdict: 'approve', error: '', run_id: '',
        summary: 'Slice "web" is close to the limit of changed lines. Consider a split.', findings: ['Slice "web": about 4,700 of 5,000 lines.'],
      },
      { step_id: 'tests', state: 'failed', blocking: false, verdict: '', error: 'The session ended without a result.', run_id: '', summary: '', findings: [] },
      { step_id: 'docs', state: 'running', blocking: false, verdict: '', error: '', run_id: '', summary: '', findings: [] },
      { step_id: 'naming', state: 'pending', blocking: false, verdict: '', error: '', run_id: '', summary: '', findings: [] },
      { step_id: 'legal', state: 'skipped', blocking: false, verdict: '', error: '', run_id: '', summary: '', findings: [] },
    ]
    gate.plan.adrs = []
    gate.plan.adr_states = []
    gate.plan.global_skills = []
    gate.plan.skill_states = []
    gate.plan.sent_back_by = 'owner'
  }
  card('card_gate_checks', gate, 'plan_gate', 'plan round 2 of 3, 2 slices: Round 2: the store and the web app are apart.', 2.4 * HOUR)
}

// A rework that runs: the review found something, a session fixes it.
{
  const reworking = makeItem({
    id: 'wi_reworking', repository_id: 'repo_argus', title: 'Show the age of a device heartbeat', phase: 'running', next_step: 'rework',
    rework_rounds: 2, ...newBranch('device-heartbeat-age'), pr_number: 15, pr_url: 'https://github.com/acme/argus/pull/15',
    created_at: ago(7 * HOUR), started_at: ago(6.5 * HOUR), feedback: 'The age is computed in the browser clock. Use the server time.',
  })
  items.push(reworking)
  makeRun(reworking, 'implement', 6.5 * HOUR, 'succeeded', { result: { summary: 'Added the age to the device card.' } })
  makeRun(reworking, 'review', 5 * HOUR, 'succeeded', { result: { summary: 'Round 1: one finding.', verdict: 'rework', findings: ['The age uses the clock of the browser.'] } })
  makeRun(reworking, 'rework', 4.5 * HOUR, 'succeeded', { result: { summary: 'Moved the age to the server.' } })
  makeRun(reworking, 'review', 3 * HOUR, 'succeeded', { result: { summary: 'Round 2: the age is not rounded.', verdict: 'rework', findings: ['The age shows seconds for a device that is days old.'] } })
  makeRun(reworking, 'rework', 10 * MINUTE, 'running', { context_tokens: 48_000 })
  audit(reworking.id, 3 * HOUR, 'rework', 'review verdict is rework with 1 finding, round 2 of 5')
}

// A signature card that offers to sign the commits again, and one that does not and says why.
{
  const resign = makeItem({
    id: 'wi_sig_resign', repository_id: 'repo_argus', title: 'Retry a failed webhook delivery', phase: 'waiting_owner', next_step: 'merge',
    card_reason: 'commit_signature', ...newBranch('retry-webhook-delivery'), pr_number: 16, pr_url: 'https://github.com/acme/argus/pull/16',
    created_at: ago(9 * HOUR), started_at: ago(8 * HOUR),
  })
  const plain = makeItem({
    id: 'wi_sig_plain', repository_id: 'repo_infra', title: 'Rotate the state bucket key', phase: 'waiting_owner', next_step: 'merge',
    card_reason: 'commit_signature', ...newBranch('rotate-state-bucket-key', 'ci'), pr_number: 7, pr_url: 'https://github.com/acme/infrastructure/pull/7',
    created_at: ago(11 * HOUR), started_at: ago(10 * HOUR),
  })
  items.push(resign, plain)
  for (const target of [resign, plain]) {
    audit(target.id, 3 * HOUR, 'escalate', 'GitHub does not verify the signature of a commit of the pull request, a card opens', target.head_sha)
    makeRun(target, 'implement', 8 * HOUR, 'succeeded', { result: { summary: 'Opened the pull request.' } })
    makeRun(target, 'review', 7 * HOUR, 'succeeded', { result: { summary: 'The change matches the plan.', verdict: 'approve' } })
  }
  card('card_sig_resign', resign, 'commit_signature',
    `GitHub does not verify the signature of a commit of the pull request. The merge needs verified commits.\n\nCommit ${resign.head_sha.slice(0, 7)}, reason unknown_key. GitHub does not know the key that signed the commit.\n\nArgus can sign the commits of the branch again with the key of the profile, without a session. Choose "Sign the commits again" only when nobody else works on the branch.`,
    3 * HOUR)
  choices('card_sig_resign', [
    { key: 'resign', label: 'Sign the commits again' },
    { key: 'recheck', label: 'I registered the key, check again' },
    cancelOption,
  ])
  const found = cards.find((c) => c.id === 'card_sig_resign')
  if (found) found.register_key = { key: miniKey, fingerprint: fingerprintOf(miniKey), profile_id: 'prof_default', profile_label: 'Personal', can_register: true }
  card('card_sig_plain', plain, 'commit_signature',
    `GitHub does not verify the signature of a commit of the pull request. The merge needs verified commits.\n\nCommit ${plain.head_sha.slice(0, 7)}, reason bad_email. The committer email is not an identity of the signing key.\n\nThe commit ${plain.head_sha.slice(0, 7)} was made by Someone Else <someone@example.org>, not by the identity of the profile. Only commits of the profile identity are signed again, so the option is not offered.`,
    3 * HOUR)
  choices('card_sig_plain', [{ key: 'recheck', label: 'I registered the key, check again' }, cancelOption])
}

// A subject that breaks the Conventional Commits rule, and a concept that changed under the plan.
{
  const subject = makeItem({
    id: 'wi_subject', repository_id: 'repo_argus', title: 'Cache the rendered concept page', phase: 'waiting_owner', next_step: 'merge',
    card_reason: 'commit_subject', ...newBranch('cache-concept-page', 'perf'), pr_number: 17, pr_url: 'https://github.com/acme/argus/pull/17',
    created_at: ago(13 * HOUR), started_at: ago(12 * HOUR),
  })
  const stale = makeItem({
    id: 'wi_stale', repository_id: 'repo_argus', title: 'Name the plan step in the concept', phase: 'waiting_owner', next_step: 'implement',
    card_reason: 'concept_stale', created_at: ago(2 * DAY), started_at: ago(2 * DAY - HOUR), planned_paths: ['docs/concept.md'],
  })
  const stalePipeline = makeItem({
    id: 'wi_stale_pipeline', repository_id: 'repo_argus', title: 'Change pipeline: default', phase: 'waiting_owner', next_step: 'implement',
    card_reason: 'pipeline_stale', created_at: ago(DAY), started_at: ago(DAY - HOUR), planned_paths: ['pipeline/default.yaml'],
  })
  items.push(subject, stale, stalePipeline)
  card('card_stale_pipeline', stalePipeline, 'pipeline_stale',
    'The file pipeline/default.yaml changed on the default branch after you saved the edit. The saved file replaces the whole file, so writing it now would undo the newer change, and no session was started. Continue and the saved file replaces the newer one, or cancel the work item and drop the edit.',
    DAY)
  choices('card_stale_pipeline', [{ key: 'replace', label: 'Continue and replace the newer file' }, cancelOption])
  card('card_subject', subject, 'commit_subject',
    `A commit of the pull request has a subject that breaks the Conventional Commits rule:\n- Commit ${subject.head_sha.slice(0, 7)} has a subject that is no Conventional Commit: Fixed stuff\n\nNo session can rewrite a pushed commit. Rewrite the history of the branch so every subject follows \`type(scope): subject\` and push it, then choose "I rewrote the history, check again". Or cancel the work item.`,
    12 * HOUR)
  choices('card_subject', [{ key: 'rewrote', label: 'I rewrote the history, check again' }, cancelOption])
  card('card_stale', stale, 'concept_stale',
    'The file docs/concept.md changed in the repository after you accepted the change of the concept. Writing the accepted text now would undo the other edit without a conflict, so no session was started. Drop the concept change and the work item goes on without it, or cancel the work item.',
    DAY)
  choices('card_stale', [{ key: 'drop', label: 'Drop the concept change and continue' }, cancelOption])
}

// A repository without pull requests: the branch is ready, the owner takes it from there.
{
  const ready = makeItem({
    id: 'wi_branch_ready', repository_id: 'repo_notes', title: 'Add a search box to the notes list', phase: 'waiting_owner', next_step: 'merge',
    card_reason: 'branch_ready', ...newBranch('notes-search-box'), created_at: ago(6 * HOUR), started_at: ago(5 * HOUR),
  })
  items.push(ready)
  makeRun(ready, 'implement', 5 * HOUR, 'succeeded', { result: { summary: 'Pushed the branch with the search box.' } })
  makeRun(ready, 'review', 4 * HOUR, 'succeeded', { result: { summary: 'The change matches the plan.', verdict: 'approve' } })
  audit(ready.id, 3 * HOUR, 'escalate', 'the branch is pushed, checked and reviewed, no pull request is made', ready.head_sha)
  card('card_branch_ready', ready, 'branch_ready',
    'The branch is pushed, checked and reviewed. No pull request exists. Use the branch, then mark the work done.', 3 * HOUR)
  choices('card_branch_ready', [{ key: 'done', label: 'The work is done' }, cancelOption])
  const found = cards.find((c) => c.id === 'card_branch_ready')
  if (found) found.compare_url = `https://github.com/acme/notes/compare/main...${ready.branch}`

  // The same in a repository of other people: the branch lives in the fork.
  const widget = makeItem({
    id: 'wi_widget', repository_id: 'repo_widget', title: 'Fix the focus ring of the widget button', phase: 'running', next_step: 'implement',
    ...newBranch('widget-focus-ring', 'fix'), created_at: ago(2 * HOUR), started_at: ago(HOUR),
  })
  items.push(widget)
  makeRun(widget, 'implement', 50 * MINUTE, 'running', { context_tokens: 31_000 })
}

// Own steps of a development pipeline, each in one state: running, failed, waiting for the owner.
{
  const own = (id: string, title: string, fields: Partial<Stored>): Stored => {
    const item = makeItem({
      id, repository_id: 'repo_argus', title, phase: 'running', next_step: 'implement', pipeline: 'careful', commit_type: 'fix', branch_slug: id.slice(3),
      branch: `fix/${id.slice(3)}`, head_sha: sha(), created_at: ago(4 * HOUR), started_at: ago(3.5 * HOUR),
      body: 'A ready slice that runs by the pipeline "careful", which has three own steps.', ...fields,
    })
    items.push(item)
    makeRun(item, 'implement', 3.4 * HOUR, 'succeeded', { result: { summary: 'Implemented the change.' } })
    makeRun(item, 'session_read', 3 * HOUR, 'succeeded', {
      step_id: 'lint', result: { summary: 'Two style notes.', findings: ['The error text starts with a capital letter.', 'One import is unused.'] },
    })
    return item
  }
  const current = own('wi_own_current', 'Validate the hook secret length', { phase: 'running', next_step: 'session_read', stage: 'security', pr_number: 18, pr_url: 'https://github.com/acme/argus/pull/18' })
  makeRun(current, 'session_read', 8 * MINUTE, 'running', { step_id: 'security', context_tokens: 27_000 })
  const failed = own('wi_own_failed', 'Trim the log lines of the runner', { phase: 'waiting_owner', next_step: 'session_read', stage: 'security', card_reason: 'attempts', attempts: 3 })
  makeRun(failed, 'session_read', 2.5 * HOUR, 'failed', { step_id: 'security', error: 'the session ended without a verdict' })
  makeRun(failed, 'session_read', 2 * HOUR, 'failed', { step_id: 'security', error: 'the session ended without a verdict' })
  card('card_own_failed', failed, 'attempts', 'The step "security" failed 3 times: the session ended without a verdict.', 90 * MINUTE)
  choices('card_own_failed', continueOrCancel)
  const waiting = own('wi_own_waiting', 'Rename the audit column', { phase: 'waiting_owner', next_step: 'session_write', stage: 'docs-check', card_reason: 'question' })
  makeRun(waiting, 'session_read', 2.8 * HOUR, 'succeeded', { step_id: 'security', result: { summary: 'No secret found.', verdict: 'approve' } })
  makeRun(waiting, 'session_write', 2 * HOUR, 'succeeded', {
    step_id: 'docs-check', result: { summary: 'Stopped to ask the owner.', question: 'The docs name the column in two places. Which name is the final one?' },
  })
  card('card_own_waiting', waiting, 'question', 'The docs name the column in two places. Which name is the final one?', 100 * MINUTE)
}

// Finished items with the other states of the learnings.
{
  const learned = [
    { id: 'wi_done_nothing', title: 'Fix the typo in the empty text of the inbox', learning: { state: 'nothing', reason: '', summary: 'Nothing in this change is worth keeping.' } },
    { id: 'wi_done_skipped', title: 'Bump the lock file of the web app', learning: { state: 'skipped', reason: 'switch_off', summary: '' } },
    { id: 'wi_done_failed', title: 'Add the CODEOWNERS file', learning: { state: 'failed', reason: 'the learnings session ended without a result', summary: '' } },
    { id: 'wi_done_decided', title: 'Show the device key in the card', learning: { state: 'done', reason: '', summary: 'The key line is shown as it is.' } },
  ] as const
  for (const [index, entry] of learned.entries()) {
    const done = makeItem({
      id: entry.id, repository_id: 'repo_argus', title: entry.title, phase: 'done', next_step: 'merge', ...newBranch(entry.id.slice(8)),
      pr_number: 20 + index, pr_url: `https://github.com/acme/argus/pull/${20 + index}`, created_at: ago((5 + index) * DAY), started_at: ago((5 + index) * DAY - HOUR),
      learning: {
        ...entry.learning, adrs: [], adr_states: [], global_skills: [], skill_states: [],
        created_at: ago((5 + index) * DAY), updated_at: ago((5 + index) * DAY), decided_at: entry.learning.state === 'done' ? ago(4 * DAY) : null,
      },
    })
    items.push(done)
    makeRun(done, 'implement', (5 + index) * DAY, 'succeeded', { result: { summary: 'Done.' } })
    makeRun(done, 'review', (5 + index) * DAY - HOUR, 'succeeded', { result: { summary: 'Fine.', verdict: 'approve' } })
  }
  // A development pipeline of the owner shows up in the usage next to the default one.
  const docs = makeItem({
    id: 'wi_done_docs', repository_id: 'repo_argus', title: 'Document the pipeline files', phase: 'done', next_step: 'merge', pipeline: 'docs',
    ...newBranch('document-pipeline-files', 'docs'), pr_number: 25, pr_url: 'https://github.com/acme/argus/pull/25', created_at: ago(3 * DAY), started_at: ago(3 * DAY - HOUR),
  })
  items.push(docs)
  makeRun(docs, 'implement', 3 * DAY - 1000, 'succeeded', { step_id: 'write', result: { summary: 'Wrote the page.' } })
  makeRun(docs, 'session_read', 3 * DAY - HOUR, 'succeeded', { step_id: 'secrets', result: { summary: 'No secret found.', verdict: 'approve' } })
  makeRun(docs, 'review', 3 * DAY - 2 * HOUR, 'succeeded', { step_id: 'review', result: { summary: 'Reads well.', verdict: 'approve' } })
}

const repositoryIdOf = (name: string): string => repositories.find((r) => r.name === name)?.id ?? ''

function decisionRow(row: Omit<Decision, 'repository_id' | 'card_reason'> & { card_reason?: string }): Decision {
  return { repository_id: repositoryIdOf(row.repository_name), card_reason: 'question', ...row }
}

const decisions: Decision[] = [
  decisionRow({ id: 'dec_1', repository_name: 'acme/argus', work_item_id: 'wi_done', kind: 'decision', record_work_item_id: 'wi_done', question: 'Should the store keep soft deleted work items?', answer: 'No. Delete them, the audit log is enough.', decided_at: ago(4 * DAY - 2.5 * HOUR) }),
  decisionRow({ id: 'dec_2', repository_name: 'acme/argus', work_item_id: 'wi_cancelled', kind: 'decision', question: 'Is a terminal UI in scope for stage 1?', answer: 'No. The web app is installable as a PWA, that covers the phone.', decided_at: ago(6 * DAY) }),
  decisionRow({ id: 'dec_3', repository_name: 'acme/infrastructure', work_item_id: '', kind: 'decision', question: 'Which region hosts the database?', answer: 'eu-central. Backups stay in the same jurisdiction.', decided_at: ago(10 * DAY) }),
  decisionRow({ id: 'dec_4', repository_name: 'example-org/website', work_item_id: 'wi_question', kind: 'decision', question: 'May the site load fonts from a CDN?', answer: 'No. Everything is served from the own origin.', decided_at: ago(3 * DAY) }),
  decisionRow({ id: 'dec_5', repository_name: 'acme/argus', work_item_id: 'wi_done', kind: 'routine', card_reason: 'attempts', question: 'The step "rework" failed 2 times: git push failed.', answer: 'Continue', decided_at: ago(5.95 * HOUR) }),
  decisionRow({ id: 'dec_6', repository_name: 'acme/argus', work_item_id: 'wi_done', kind: 'routine', card_reason: 'plan_gate', question: 'plan round 1 of 3, 1 slice: Show the plan.', answer: 'Approved', decided_at: ago(2 * DAY) }),
]

// Decision records. They are files in a repository, the numbers count per scope. The mock keeps
// what the last read of the files would have found.
function recordRow(row: Partial<DecisionRecord> & Pick<DecisionRecord, 'id' | 'number' | 'title' | 'status' | 'summary' | 'body'>): DecisionRecord {
  const repository = repositories.find((r) => r.id === row.repository_id)
  const global = !row.repository_id
  const name = repository?.name ?? 'mock-owner/argus-config'
  const dir = global ? 'decisions' : 'docs/decisions'
  const path = `${dir}/${String(row.number).padStart(4, '0')}-${row.title.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '')}.md`
  const version = repository?.knowledge.head_sha ?? '9a8b7c6d5e4f30211203948576a6b5c4d3e2f101'
  return {
    scope: global ? 'global' : 'repository',
    repository_id: '',
    repository_name: name,
    superseded_by: 0,
    date: '2026-12-01',
    path,
    source_url: `https://github.com/${name}/blob/${version}/${path}`,
    version,
    problem: '',
    duplicate: false,
    ...row,
  }
}

const recordBody = (title: string, context: string, decision: string, consequences: string): string =>
  `# ${title}\n\n## Context and Problem Statement\n\n${context}\n\n## Decision Outcome\n\n${decision}\n\n### Consequences\n\n${consequences}\n`

const records: DecisionRecord[] = [
  recordRow({
    id: 'rec_1', number: 1, repository_id: 'repo_argus', title: 'Delete work items, keep the audit log', status: 'accepted',
    summary: 'A deleted work item is gone. The audit log keeps the history.',
    body: recordBody('Delete work items, keep the audit log', 'Soft deleted work items would stay in every list and every query.',
      'A deleted work item is gone. The audit log keeps the history.',
      'The usage totals keep their numbers. Nothing can bring a deleted item back.'),
  }),
  recordRow({
    id: 'rec_2', number: 2, repository_id: 'repo_argus', title: 'One image per component', status: 'proposed',
    summary: 'The API and the web app get separate images.',
    body: recordBody('One image per component', 'The web app and the API could ship in one image.',
      'The API and the web app get separate images.', 'Two builds, but the API image stays small.'),
  }),
  recordRow({
    id: 'rec_3', number: 1, title: 'Keep every text of the owner in the owner language', status: 'accepted',
    summary: 'Sessions write texts for the owner in the owner language.',
    body: recordBody('Keep every text of the owner in the owner language', 'The owner reads questions, plans and summaries every day.',
      'Sessions write texts for the owner in the owner language. Everything that reaches GitHub stays English.',
      'The generators of GitHub texts must never use owner text.'),
  }),
  recordRow({
    id: 'rec_4', number: 3, repository_id: 'repo_argus', title: 'Embed the web app in the server image', status: 'rejected',
    summary: 'Serve the web app from the server binary.',
    body: recordBody('Embed the web app in the server image', 'One image is simple to run.', 'Serve the web app from the server binary.',
      'The server image grows with every web change.'),
  }),
  recordRow({
    id: 'rec_5', number: 4, repository_id: 'repo_argus', title: 'A note without front matter', status: '', summary: '', body: '',
    problem: 'the file must start with a front matter block between two --- lines',
  }),
]

function recordView(record: DecisionRecord, withBody: boolean): DecisionRecord {
  const next = record.superseded_by > 0 ? records.find((other) => other.repository_id === record.repository_id && other.number === record.superseded_by) : undefined
  const view: DecisionRecord = { ...record }
  if (next) view.superseded_by_id = next.id
  if (!withBody) delete view.body
  return view
}

// The work item that adds a record as a file. The mock does not write the file.
function createRecord(body: Body): { work_item_id: string } | string {
  const text = (key: string): string => String(body[key] ?? '').trim()
  const title = text('title')
  if (title === '' || title.length > 120) return 'the record title must have 1 to 120 characters'
  for (const key of ['context', 'decision', 'consequences']) if (text(key) === '') return `the record ${key} must not be empty`
  const repositoryId = text('repository_id')
  if (repositoryId === '' && body.scope !== 'global') return 'name a repository or set the scope to global'
  const repository = repositories.find((r) => r.id === repositoryId)
  if (repositoryId !== '' && !repository) return 'repository_id is unknown'
  const supersedes = typeof body.supersedes === 'number' ? body.supersedes : 0
  if (supersedes > 0) {
    const old = records.find((r) => r.repository_id === repositoryId && r.number === supersedes)
    if (!old || old.status !== 'accepted') return 'the record to replace is not an accepted record of the scope'
  }
  const decisionId = text('decision_id')
  const source = decisions.find((d) => d.id === decisionId)
  if (decisionId !== '' && !source) return 'decision_id names no decision'
  if (source?.record_work_item_id) return 'the decision is already promoted to a record'
  const target = repository ?? repositories.find((r) => r.id === 'repo_argus')
  const item = makeItem({
    id: nextId('wi'), repository_id: target?.id ?? '', title: `Record decision: ${title}`, body: 'Add one decision record to the repository.',
    phase: 'ready', next_step: 'implement', commit_type: 'docs', branch_slug: 'decision-record', priority: 1, attempts: 0,
    created_at: new Date().toISOString(), planned_paths: [repositoryId === '' ? 'decisions' : 'docs/decisions'], generated_paths: [],
    limits: { ...defaultLimits },
  })
  items.push(item)
  if (source) source.record_work_item_id = item.id
  return { work_item_id: item.id }
}

// ---- views of the state -------------------------------------------------------------

function itemRuns(id: string): Run[] {
  return runs.filter((run) => run.work_item_id === id).sort((a, b) => a.started_at.localeCompare(b.started_at))
}

/** Cancels an open item and its open slices, and closes their cards. */
function cancelItem(item: Stored): void {
  for (const target of [item, ...items.filter((child) => child.parent_id === item.id)]) {
    if (target.phase === 'done' || target.phase === 'cancelled') continue
    target.phase = 'cancelled'
    target.card_reason = ''
    for (const c of cards) if (c.work_item_id === target.id && !c.answered_at && !c.withdrawn_at) c.withdrawn_at = new Date().toISOString()
    audit(target.id, 0, 'stop', 'the owner cancelled the work item')
  }
}

/** Checks the references an owner names for a plan like the server does: at most two, registered, not the target, once each. */
function planReferencesOf(raw: unknown, target: string): { refs: PlanReference[] } | { problem: string } {
  const list = Array.isArray(raw) ? (raw as Array<{ repository?: string; why?: string }>) : []
  if (list.length > 2) return { problem: `plan_references names ${list.length} repositories, the limit is 2` }
  const refs: PlanReference[] = []
  for (const entry of list) {
    const found = repositories.find((r) => r.name.toLowerCase() === String(entry.repository ?? '').toLowerCase())
    if (!found || found.name === target || refs.some((r) => r.repository === found.name)) {
      return { problem: `plan_references names "${entry.repository}", which is not a repository of this workspace other than the target, or is named twice` }
    }
    refs.push({ repository: found.name, why: String(entry.why ?? '').trim() || 'named by the owner', source: 'owner' })
  }
  return { refs }
}

function listView(item: Stored): WorkItem {
  const total = itemRuns(item.id).reduce((sum, run) => addUsage(sum, run.usage), zeroUsage())
  const {
    body: _b, planned_paths: _p, generated_paths: _g, skills: _s, references: _refs, plan_references: _planRefs, plan_references_editable: _planEditable, feedback: _f, limits: _l, runs: _r, cards: _c, audit: _a,
    plan: _plan, children: _children, parent: _parent, depends_on: _depends, earlier_work: _earlier, learning: _learning, ...rest
  } = item
  const slices = items.filter((other) => other.parent_id === item.id)
  return {
    ...rest,
    usage: total,
    children_total: slices.length || item.children_total,
    children_done: slices.length ? slices.filter((other) => other.phase === 'done').length : item.children_done,
    open_proposals: openProposals(item),
  }
}

/** The learning proposals that wait for the owner at a finished item. */
function openProposals(item: Stored): number {
  const learning = item.learning
  if (!learning || learning.state !== 'proposed') return 0
  return (learning.adrs?.length ?? 0) + (learning.global_skills?.length ?? 0)
}

const ref = (item: Stored): WorkItemRef => ({ id: item.id, title: item.title, phase: item.phase })

function detailView(item: Stored): WorkItemDetail {
  const parent = items.find((other) => other.id === item.parent_id)
  return {
    ...item,
    ...listView(item),
    runs: itemRuns(item.id),
    cards: cards.filter((c) => c.work_item_id === item.id),
    audit: audits[item.id] ?? [],
    pipeline_steps: item.pipeline ? stepsOfPipeline(item.pipeline) : [],
    refinement_steps: refinementSteps(item),
    pipeline_description: item.pipeline ? 'Turns one planned slice into a merged pull request.' : '',
    children: items.filter((other) => other.parent_id === item.id).map(listView),
    parent: parent ? ref(parent) : null,
    depends_on: item.depends_on?.map((dependency) => {
      const current = items.find((other) => other.id === dependency.id)
      return current ? ref(current) : dependency
    }) ?? [],
    intake: intakeOriginOf(item.id),
  }
}

/** What the mock intake needs from the rest of the mock. */
const intakeContext: IntakeContext = {
  repositories: () => repositories.map((r) => ({ id: r.id, name: r.name })),
  makeWork: (repositoryId, title, text, itemId) => {
    if (!setupComplete()) return 'finish the setup first'
    const item = makeItem({
      id: nextId('wi'), repository_id: repositoryId, title, body: text, phase: 'ready', next_step: 'plan', priority: 1, attempts: 0,
      created_at: new Date().toISOString(), planned_paths: [], generated_paths: [], limits: { ...defaultLimits },
    })
    items.push(item)
    audit(item.id, 0, 'create', `the owner accepted the intake item ${itemId}`)
    return listView(item)
  },
}

function bucket(key: string, label: string, list: Run[]): UsageBucket {
  return { key, label, runs: list.length, usage: list.reduce((sum, run) => addUsage(sum, run.usage), zeroUsage()) }
}

function groupBy(list: Run[], key: (run: Run) => string, label: (key: string) => string): UsageBucket[] {
  const groups = new Map<string, Run[]>()
  for (const run of list) groups.set(key(run), [...(groups.get(key(run)) ?? []), run])
  return [...groups.entries()].map(([k, group]) => bucket(k, label(k), group))
}

// Older history for the charts: runs of work items that no longer show up in the lists.
const history: Run[] = []
for (let day = 1; day < 90; day++) {
  const weekday = new Date(now - day * DAY).getUTCDay()
  const count = weekday === 0 || weekday === 6 ? between(0, 3) : between(3, 11)
  for (let i = 0; i < count; i++) {
    const step = pick(['implement', 'implement', 'review', 'review', 'rework'])
    const run = makeRun({ id: pick(['wi_done', 'wi_rework', 'wi_push', 'wi_ci', 'wi_budget']) }, step, day * DAY + between(0, 20) * HOUR, 'succeeded', { model: pick(models) })
    runs.pop()
    history.push(run)
  }
}

/** Groups the runs by the pipeline and the step id. A run without a step id stands under its step type. */
function pipelineSteps(list: Run[]): UsageBucket[] {
  const pipelineOf = (run: Run): string =>
    run.step === 'plan' ? '' : (items.find((item) => item.id === run.work_item_id)?.pipeline ?? '')
  const key = (run: Run): string => (run.step_id ? `id:${pipelineOf(run)}/${run.step_id}` : `type:${run.step}`)
  return groupBy(list, key, (k) => k).map((group) => {
    const first = list.find((run) => key(run) === group.key) as Run
    return first.step_id
      ? { ...group, label: first.step_id, pipeline: pipelineOf(first), step_id: first.step_id }
      : { ...group, label: first.step }
  })
}

function usageReport(days: number): UsageReport {
  const all = [...runs, ...history].filter((run) => run.finished_at !== null)
  const start = new Date(now - (days - 1) * DAY).toISOString().slice(0, 10)
  const inRange = all.filter((run) => run.started_at.slice(0, 10) >= start)
  const dayKeys = Array.from({ length: days }, (_, i) => new Date(now - (days - 1 - i) * DAY).toISOString().slice(0, 10))
  const title = (id: string): string => items.find((item) => item.id === id)?.title ?? id
  const repo = (id: string): string => items.find((item) => item.id === id)?.repository_name ?? 'unknown'
  return {
    days: dayKeys.map((key) => bucket(key, key, inRange.filter((run) => run.started_at.slice(0, 10) === key))),
    by_repository: groupBy(inRange, (run) => repo(run.work_item_id), (k) => k),
    by_step: groupBy(inRange, (run) => run.step, (k) => k),
    by_pipeline_step: pipelineSteps(inRange),
    by_model: groupBy(inRange, (run) => run.model, (k) => k),
    by_work_item: groupBy(inRange, (run) => run.work_item_id, title)
      .sort((a, b) => b.usage.estimated_cost_usd - a.usage.estimated_cost_usd)
      .slice(0, 20),
    recent_runs: [...all].sort((a, b) => (b.finished_at ?? '').localeCompare(a.finished_at ?? '')).slice(0, 50),
  }
}

// ---- routing ------------------------------------------------------------------------

const ok = (body?: unknown): MockResponse => (body === undefined ? { status: 204 } : { status: 200, body })
const fail = (status: number, error: string): MockResponse => ({ status, body: { error } })

/** The open work item that changes the file of a pipeline, by pipeline name. At most one per file. */
const pipelineOpenChanges = new Map<string, string>()

const mockPipelineNoRepository = (): MockResponse => ({
  status: 409,
  body: { error: 'no configuration repository is set', msg: { key: 'err.pipelineNoConfigRepo' } },
})
const mockPipelineBaseChanged = (): MockResponse => ({
  status: 409,
  body: { error: 'the pipeline file changed', msg: { key: 'err.pipelineBaseChanged' } },
})
const mockPipelineFileOpen = (): MockResponse => ({
  status: 409,
  body: { error: 'a work item that changes this pipeline file is open', msg: { key: 'err.pipelineFileOpen' } },
})

/**
 * The repository that takes the work items of a pipeline change. The sample data names a
 * configuration repository that no listed repository carries, so the first change registers it,
 * as a workspace that works on it would.
 */
function configTarget(): Repository | undefined {
  const name = configRepositoryName()
  if (name === '') return undefined
  const found = repositories.find((r) => r.name === name)
  if (found) return found
  const added: Repository = {
    id: nextId('repo'), name, default_branch: 'main', paused: false, created_at: new Date().toISOString(),
    profile_id: 'prof_default', profile_label: '', webhook: noHook(),
    knowledge: knowledgeOf({ agents: false, claude: false, link: false, skills: 0 }), policy: defaultPolicy(),
  }
  repositories.push(added)
  return added
}

/** The work item of a pipeline file in the configuration repository, for the mock. */
function makePipelineItem(repositoryId: string, title: string, text: string, name: string): Stored {
  const item = makeItem({
    id: nextId('wi'), repository_id: repositoryId, title, body: text,
    phase: 'ready', next_step: 'implement', commit_type: 'feat', branch_slug: `pipeline-${name}`, priority: 1, attempts: 0,
    created_at: new Date().toISOString(), planned_paths: [`pipeline/${name}.yaml`], generated_paths: [], limits: { ...defaultLimits },
  })
  items.push(item)
  audit(item.id, 0, 'create', 'the owner added the work item')
  pipelineOpenChanges.set(name, item.id)
  return item
}

type Body = Record<string, unknown>

export function handle(method: string, url: string, raw: unknown, csrf: boolean): MockResponse {
  const parsed = new URL(url, 'http://mock.local')
  const path = parsed.pathname
  const query = parsed.searchParams
  const body: Body = raw && typeof raw === 'object' ? (raw as Body) : {}

  if (path === '/auth/config' && method === 'GET') {
    return ok(mockWay === 'github' ? { github: true, oidc: false, token: false } : { github: false, oidc: true, token: true })
  }
  if (path === '/auth/github/login') {
    // The real route redirects to GitHub and back. The mock signs in at once.
    loggedIn = true
    return ok()
  }
  if (path === '/auth/login') return fail(501, 'The mock has no identity provider. Use the token "argus".')
  if (path === '/auth/token' && method === 'POST') {
    if (body.token !== 'argus') return fail(401, 'The token is wrong. The mock accepts "argus".')
    loggedIn = true
    return ok()
  }
  if (path === '/auth/logout' && method === 'POST') {
    loggedIn = false
    return ok()
  }

  if (!path.startsWith('/api/v1/')) return fail(404, `no route ${method} ${path}`)
  // The one route under /api/v1 that needs no session.
  if (path === '/api/v1/config' && method === 'GET') return ok({ default_locale: defaultLocale, webhooks: mockWebhooks })
  if (!loggedIn) return fail(401, 'not logged in')
  if (method !== 'GET' && method !== 'HEAD' && !csrf) return fail(403, 'the header X-Argus-CSRF is missing')

  const parts = path.slice('/api/v1/'.length).split('/').map(decodeURIComponent)
  const [resource, id, action, sub] = parts
  const configAnswer = configHandle(method, parts, body)
  if (configAnswer) return configAnswer
  const intakeAnswer = intakeHandle(method, parts, body, query, intakeContext)
  if (intakeAnswer) return intakeAnswer
  const route =
    resource === 'push'
      ? `${method} push/${id ?? ''}`
      : `${method} ${resource}${id ? '/:id' : ''}${action ? `/${action}` : ''}${sub ? `/${sub}` : ''}`

  // The routes of one identity profile carry its id in the path.
  if (resource === 'profile' && id === 'identities' && action !== undefined) {
    if (method === 'PUT') return saveIdentity(action, body)
    const target = identities.find((entry) => entry.id === action)
    if (!target) return fail(404, 'not found')
    if (method === 'POST' && sub === 'default') {
      identities = identities.map((entry) => ({ ...entry, default: entry.id === action }))
      return ok(profileView())
    }
    if (method === 'DELETE') {
      if (target.default) return { status: 409, body: { error: 'the default profile cannot be deleted', msg: { key: 'err.profileDefault' } } }
      identities = identities.filter((entry) => entry.id !== action)
      return ok(profileView())
    }
    return fail(404, 'not found')
  }

  switch (route) {
    case 'GET me':
      if (mockWay === 'github') {
        return ok({ subject: githubAccount.id, name: githubAccount.name, kind: 'github', account_state: githubState, setup_complete: setupComplete() })
      }
      return ok({ subject: 'mock|owner', name: 'Mock Owner', kind: 'owner', account_state: 'active', setup_complete: setupComplete() })
    case 'GET profile':
      return ok(profileView())
    case 'GET profile/:id':
      if (id !== 'emails' || mockWay !== 'github') return fail(409, 'only a user who signed in with GitHub has addresses to pick')
      return ok({ emails: githubEmails })
    case 'PUT profile': {
      const name = String(body.git_name ?? '').trim()
      const email = String(body.git_email ?? '').trim()
      if (mockWay === 'github') {
        // Name and email are not free text: the name is the account's, the email is verified.
        if (name !== '' && name !== profile.git_name) return fail(400, 'the name comes from the GitHub account')
        const known = githubEmails.find((entry) => entry.email.toLowerCase() === email.toLowerCase())
        if (!known) return fail(400, 'that address is not a verified address of the GitHub account')
        profile = { ...profile, git_email: known.email, confirmed: true }
        identities = identities.map((entry) => (entry.default ? { ...entry, git_email: known.email, confirmed: true } : entry))
        return ok(profileView())
      }
      if (name === '' || !/^[^@\s<>]+@[^@\s<>]+$/.test(email)) return fail(400, 'the name or the email is not valid')
      profile = { ...profile, git_name: name, git_email: email }
      identities = identities.map((entry) => (entry.default ? { ...entry, git_name: name, git_email: email } : entry))
      return ok(profileView())
    }
    case 'PUT profile/:id': {
      if (mockWay === 'github') return fail(409, 'the token of a GitHub user comes from the login')
      if (id !== 'token') return fail(404, 'not found')
      const token = String(body.token ?? '').trim()
      if (!/^(ghp_|github_pat_)\S{8,}$/.test(token)) return fail(422, 'GitHub does not accept this token')
      const fine = token.startsWith('github_pat_')
      profile = {
        ...profile,
        token: { kind: fine ? 'fine_grained' : 'classic', login: 'mock-owner', scopes: fine ? [] : ['repo'], repositories: fine ? 3 : 7, repositories_truncated: false, verified_at: new Date().toISOString() },
      }
      return ok(profileView())
    }
    case 'DELETE profile/:id':
      if (mockWay === 'github') return fail(409, 'the token of a GitHub user comes from the login')
      if (id !== 'token') return fail(404, 'not found')
      profile = { ...profile, token: null }
      return ok(profileView())
    case 'POST profile/:id':
      if (id !== 'identities') return fail(404, 'not found')
      return saveIdentity(null, body)
    case 'GET signing-keys':
      return ok({ keys: keyStatuses() })
    case 'POST signing-keys': {
      if (mockWay !== 'github') return fail(409, 'only a user who signed in with GitHub can register a key here')
      if (!keyScopeGranted()) return fail(409, 'the sign-in did not grant the scope for signing keys')
      const key = String(body.key ?? '')
      if (!keyStatuses().some((entry) => entry.key === key)) return fail(400, 'the profile or the device does not have this key')
      registeredKeys.add(key)
      return ok({ key, fingerprint: fingerprintOf(key), state: 'registered', can_register: false })
    }
    case 'GET settings':
      return ok(settings)
    case 'PUT settings':
      settings.global_pause = body.global_pause === true
      return ok(settings)

    case 'GET settings/:id':
      return id === 'steps' ? ok({ steps: stepSettings }) : fail(404, 'not found')
    case 'PUT settings/:id': {
      if (id === 'owner-locale') {
        const tag = String(body.owner_locale ?? '')
        if (!/^[a-z]{2,3}-[A-Z]{2}$/.test(tag)) return fail(400, 'owner_locale: not a language and a region like "en-US"')
        settings.owner_locale = tag
        settings.owner_locale_set = true
        return ok({ owner_locale: tag })
      }
      if (id === 'learnings') {
        settings.propose_learnings = body.propose_learnings === true
        return ok({ propose_learnings: settings.propose_learnings })
      }
      if (id === 'plan-references') {
        settings.plan_reads_earlier_work = body.plan_reads_earlier_work === true
        return ok({ plan_reads_earlier_work: settings.plan_reads_earlier_work })
      }
      if (id !== 'steps') return fail(404, 'not found')
      const incoming = Array.isArray(body.steps) ? (body.steps as Array<Record<string, string>>) : []
      for (const entry of incoming) {
        if (!stepSettings.some((s) => s.step === entry.step)) return fail(400, `step "${entry.step}" runs no session`)
        if (!/^[A-Za-z0-9][A-Za-z0-9._[\]-]{0,63}$/.test(entry.model ?? '')) return fail(400, `step ${entry.step}: model is not valid`)
        if (!efforts.includes(entry.effort ?? '')) return fail(400, `step ${entry.step}: effort must be one of ${efforts.join(', ')}`)
      }
      for (const entry of incoming) {
        const row = stepSettings.find((s) => s.step === entry.step)
        if (row) Object.assign(row, { model: entry.model, effort: entry.effort })
      }
      return ok({ steps: stepSettings })
    }

    case 'GET repositories':
      return ok(repositories.map(repoView))
    case 'GET github/:id': {
      if (id !== 'repositories') return fail(404, 'not found')
      const offered = [
        { name: 'acme/argus', default_branch: 'main', private: true, archived: false },
        { name: 'acme/infrastructure', default_branch: 'main', private: true, archived: false },
        { name: 'acme/billing-service', default_branch: 'main', private: true, archived: false },
        { name: 'acme/legacy-portal', default_branch: 'master', private: true, archived: true },
        { name: 'example-org/website', default_branch: 'trunk', private: false, archived: false },
        { name: 'example-org/docs', default_branch: 'main', private: false, archived: false },
        { name: 'octocat/hello-world', default_branch: 'main', private: false, archived: false },
      ]
      return ok({
        repositories: offered.map((r) => ({ ...r, added: repositories.some((x) => x.name === r.name) })),
        truncated: false,
      })
    }
    case 'POST repositories': {
      if (!setupComplete()) return { status: 409, body: { error: 'finish the setup first', msg: { key: 'err.setupIncomplete' } } }
      const name = String(body.name ?? '')
      if (!/^[^/\s]+\/[^/\s]+$/.test(name)) return fail(400, 'name must be owner/repo')
      if (repositories.some((r) => r.name === name)) return fail(409, `repository ${name} is already connected`)
      const wanted = String(body.profile_id ?? '')
      if (wanted !== '' && !identities.some((entry) => entry.id === wanted)) return fail(400, 'profile_id names no profile')
      const repository: Repository = {
        id: nextId('repo'), name, default_branch: String(body.default_branch || 'main'), paused: false, created_at: new Date().toISOString(),
        profile_id: wanted, profile_label: '', webhook: noHook(),
        knowledge: knowledgeOf({ agents: false, claude: false, link: false, skills: 0 }), policy: defaultPolicy(),
      }
      repositories.push(repository)
      concepts[repository.id] = { text: '', ...conceptFile(name, false) }
      if (body.webhook === true && mockWebhooks) repository.webhook = hookAfterCreate()
      return ok(repoView(repository))
    }
    case 'POST repositories/:id/webhook': {
      if (!mockWebhooks) return { status: 409, body: { error: 'webhooks are off', msg: { key: 'err.webhookOff' } } }
      const repository = repositories.find((r) => r.id === id)
      if (!repository) return fail(404, 'not found')
      repository.webhook = hookAfterCreate()
      return ok(repoView(repository))
    }
    case 'DELETE repositories/:id/webhook': {
      const repository = repositories.find((r) => r.id === id)
      if (!repository) return fail(404, 'not found')
      repository.webhook = noHook()
      return ok(repoView(repository))
    }
    case 'PATCH repositories/:id': {
      const repository = repositories.find((r) => r.id === id)
      if (!repository) return fail(404, 'repository not found')
      if (typeof body.paused === 'boolean') repository.paused = body.paused
      if (typeof body.default_branch === 'string') repository.default_branch = body.default_branch
      if (typeof body.profile_id === 'string') {
        if (body.profile_id !== '' && !identities.some((entry) => entry.id === body.profile_id)) return fail(400, 'profile_id names no profile')
        repository.profile_id = body.profile_id
      }
      if (body.policy && typeof body.policy === 'object') {
        const change = body.policy as Partial<RepositoryPolicy>
        const next = { ...repository.policy, ...change }
        if (!['ready', 'draft', 'none'].includes(next.pull_request_mode) || !['owner', 'upstream'].includes(next.branch_done)) {
          return { status: 400, body: { error: 'bad mode', msg: { key: 'err.policyInvalid' } } }
        }
        if (next.fork !== '' && !/^[A-Za-z0-9][A-Za-z0-9._-]*\/[A-Za-z0-9._-]+$/.test(next.fork)) {
          return { status: 400, body: { error: 'bad fork', msg: { key: 'err.forkInvalid' } } }
        }
        if (next.fork !== '' && next.fork !== repository.policy.fork && !next.fork.startsWith(`${mockOwner}/`)) {
          return { status: 400, body: { error: 'not found', msg: { key: 'err.forkNotFound' } } }
        }
        repository.policy = next
      }
      return ok(repoView(repository))
    }
    case 'DELETE repositories/:id': {
      const index = repositories.findIndex((r) => r.id === id)
      if (index < 0) return fail(404, 'not found')
      const unfinished = items.some((item) => item.repository_id === id && item.phase !== 'done' && item.phase !== 'cancelled')
      if (unfinished) return fail(409, 'the repository has work items that are not finished, finish or cancel them first')
      repositories.splice(index, 1)
      return ok()
    }
    case 'GET knowledge': {
      const q = (query.get('q') ?? '').trim().toLowerCase()
      const scope = query.get('scope') ?? ''
      const repo = query.get('repository_id') ?? ''
      const tag = query.get('tag') ?? ''
      const kind = query.get('kind') ?? ''
      // The global skills are the ones of the active version of the configuration repository, so an
      // activation changes this page as it does on the server.
      const active = configActiveSkills()
      const fromConfig: KnowledgeItem[] = active.skills.map((skill) => {
        const owned = skill.repository !== ''
        const target = repositories.find((r) => r.name.toLowerCase() === skill.repository)
        const path = owned ? `repositories/${target?.name ?? skill.repository}/skills` : 'skills'
        return {
          kind: 'skill', scope: owned ? 'owner' : 'global', repository_id: '', repository_name: owned ? (target?.name ?? skill.repository) : '',
          name: skill.name, description: skill.description, tags: skill.name === 'review' ? ['review'] : [], paths: [], ci_job: '',
          source_url: `https://github.com/mock-owner/argus-config/blob/${active.commit}/${path}/${skill.name}/SKILL.md`, version: active.commit, problem: '',
        }
      })
      const all = [...fromConfig, ...Object.values(mockRepoSkills).flat()]
      const skills = all.filter(
        (s) =>
          kind !== 'decision' &&
          (scope === '' || s.scope === scope) &&
          (repo === '' || s.repository_id === repo) &&
          (tag === '' || s.tags.includes(tag)) &&
          (q === '' || `${s.name} ${s.description} ${s.tags.join(' ')}`.toLowerCase().includes(q)),
      )
      // A tag belongs to a skill, so a tag filter leaves the records out.
      const found =
        kind === 'skill' || tag !== ''
          ? []
          : records
              .filter(
                (r) =>
                  (scope === '' || r.scope === scope) &&
                  (repo === '' || r.repository_id === repo) &&
                  (q === '' || `${r.title} ${r.summary}`.toLowerCase().includes(q)),
              )
              .map(
                (r): KnowledgeItem => ({
                  kind: 'decision', id: r.id, number: r.number, title: r.title, status: r.status, duplicate: r.duplicate,
                  scope: r.scope === 'global' ? 'global' : 'repository', repository_id: r.repository_id, repository_name: r.repository_name,
                  name: `ADR-${String(r.number).padStart(4, '0')}`, description: r.summary, tags: [], paths: [], ci_job: '',
                  source_url: r.source_url, version: r.version, problem: r.problem,
                }),
              )
      return ok({ items: [...skills, ...found], tags: [...new Set(all.flatMap((s) => s.tags))].sort() })
    }
    case 'GET repositories/:id/knowledge':
    case 'POST repositories/:id/knowledge/refresh': {
      const repository = repositories.find((r) => r.id === id)
      if (!repository) return fail(404, 'not found')
      return ok({ ...repository.knowledge, skills: [] })
    }
    case 'POST repositories/:id/prepare': {
      const repository = repositories.find((r) => r.id === id)
      if (!repository) return fail(404, 'not found')
      if (repository.knowledge.prepare_open) {
        return { status: 409, body: { error: 'a work item that adds the agent files is open already', msg: { key: 'err.prepareOpen' } } }
      }
      const item = makeItem({
        id: nextId('wi'), repository_id: repository.id, title: 'Add the agent files', body: 'Add AGENTS.md, CLAUDE.md and the skills folder.',
        phase: 'ready', next_step: 'implement', commit_type: 'chore', branch_slug: 'agent-files', priority: 1, attempts: 0,
        created_at: new Date().toISOString(), planned_paths: ['AGENTS.md', 'CLAUDE.md', '.claude/skills', '.agents/skills'], generated_paths: [],
        limits: { ...defaultLimits },
      })
      items.push(item)
      repository.knowledge.prepare_open = true
      return ok(listView(item))
    }
    case 'GET repositories/:id/concept':
      return concepts[id as string] ? ok(concepts[id as string]) : fail(404, 'repository not found')
    case 'POST repositories/:id/concept/generate': {
      const repository = repositories.find((r) => r.id === id)
      if (!repository) return fail(404, 'repository not found')
      if (concepts[repository.id]?.exists || conceptItems.has(repository.id)) {
        return { status: 409, body: { error: 'docs/concept.md exists already', msg: { key: 'err.conceptExists' } } }
      }
      const item = makeItem({
        id: nextId('wi'), repository_id: repository.id, title: 'Write the concept', body: 'Write docs/concept.md from the code.',
        phase: 'ready', next_step: 'implement', commit_type: 'docs', branch_slug: 'concept', priority: 1, attempts: 0,
        created_at: new Date().toISOString(), planned_paths: ['docs/concept.md'], generated_paths: [],
        limits: { ...defaultLimits },
      })
      items.push(item)
      conceptItems.add(repository.id)
      return ok(listView(item))
    }

    case 'GET work-items': {
      const all = query.get('state') === 'all'
      const list = items.filter(
        (item) => all || (item.phase !== 'done' && item.phase !== 'cancelled') || openProposals(item) > 0,
      )
      return ok([...list].sort((a, b) => b.created_at.localeCompare(a.created_at)).map(listView))
    }
    case 'POST work-items': {
      if (!setupComplete()) return { status: 409, body: { error: 'finish the setup first', msg: { key: 'err.setupIncomplete' } } }
      const repository = repositories.find((r) => r.id === body.repository_id)
      if (!repository) return fail(400, 'repository_id is unknown')
      // A finished plan needs its text. An idea may be empty.
      const ready = body.ready_slice === true
      if (!body.title || (ready && !body.body)) return fail(400, ready ? 'title and body are required' : 'title is required')
      // A finished plan names its change: a type from the list and a slug for the branch.
      const types = ['feat', 'fix', 'docs', 'refactor', 'test', 'chore', 'ci', 'build', 'perf', 'style']
      const slug = String(body.branch ?? '').trim()
      if (ready && !types.includes(String(body.commit_type ?? ''))) return fail(400, `commit_type must be one of ${types.join(', ')}`)
      if (ready && !/^[a-z0-9]+(-[a-z0-9]+)*$/.test(slug)) return fail(400, 'branch must be 3 to 50 characters of a-z, 0-9 and "-"')
      if (ready && (slug.length < 3 || slug.length > 50)) return fail(400, 'branch must be 3 to 50 characters of a-z, 0-9 and "-"')
      const limits = { ...defaultLimits }
      for (const [key, value] of Object.entries((body.limits as Body | undefined) ?? {})) {
        if (key in limits && typeof value === 'number' && value > 0) limits[key as keyof Limits] = value
      }
      // The references of the plan belong to an idea. A ready slice has no plan step.
      const named = ready ? { refs: [] } : planReferencesOf(body.plan_references, repository.name)
      if ('problem' in named) return fail(400, named.problem)
      const item = makeItem({
        id: nextId('wi'), repository_id: repository.id, title: String(body.title), body: String(body.body ?? ''), phase: 'ready',
        plan_references: named.refs, plan_references_editable: !ready,
        next_step: ready ? 'implement' : 'plan',
        commit_type: ready ? String(body.commit_type) : '', branch_slug: ready ? slug : '',
        priority: typeof body.priority === 'number' ? body.priority : 1, attempts: 0, created_at: new Date().toISOString(),
        planned_paths: ready && Array.isArray(body.planned_paths) ? (body.planned_paths as string[]) : [],
        generated_paths: ready && Array.isArray(body.generated_paths) ? (body.generated_paths as string[]) : [],
        limits,
      })
      items.push(item)
      audit(item.id, 0, 'create', 'the owner added the work item')
      return ok(listView(item))
    }
    case 'GET pipelines':
      return ok(mockPipelineList(stepSettings, configRepositoryName(), configActiveCommit()))
    case 'GET pipelines/:id': {
      const found = mockPipelineList(stepSettings, configRepositoryName(), configActiveCommit()).pipelines.find((p) => p.name === id)
      return found ? ok(found) : fail(404, 'no pipeline of that name')
    }
    case 'GET pipelines/:id/source': {
      const list = mockPipelineList(stepSettings, configRepositoryName(), configActiveCommit())
      const found = list.pipelines.find((p) => p.name === id)
      if (!found) return fail(404, 'no pipeline of that name')
      const text = found.built_in ? '' : renderPipeline({ ...found, base: '' })
      return ok({
        pipeline: found,
        text,
        base: text === '' ? '' : mockBase(text),
        commit: list.commit,
        config_repository: list.config_repository,
        open_work_item_id: pipelineOpenChanges.get(String(id)) ?? '',
      })
    }
    case 'POST pipelines/:id/remove': {
      if (!setupComplete()) return { status: 409, body: { error: 'finish the setup first', msg: { key: 'err.setupIncomplete' } } }
      const target = configTarget()
      if (configRepositoryName() === '' || !target) return mockPipelineNoRepository()
      const found = mockPipelineList(stepSettings, configRepositoryName(), configActiveCommit()).pipelines.find((p) => p.name === id)
      if (!found || found.built_in) return { status: 404, body: { error: 'no file', msg: { key: 'err.pipelineNoFile' } } }
      if (body.base !== mockBase(renderPipeline({ ...found, base: '' }))) return mockPipelineBaseChanged()
      if (pipelineOpenChanges.has(found.name)) return mockPipelineFileOpen()
      const item = makePipelineItem(target.id, `Remove pipeline: ${found.name}`, `Delete the file \`pipeline/${found.name}.yaml\` from this configuration repository with \`git rm\`.\n\nChange no other file.\n`, found.name)
      return { status: 201, body: { work_item_id: item.id } }
    }
    case 'POST pipelines/:id': {
      if (id === 'preview') {
        const edit = body as unknown as PipelineEdit
        return ok({ text: renderPipeline(edit), problems: checkPipeline(edit) })
      }
      if (id === 'edit') {
        if (!setupComplete()) return { status: 409, body: { error: 'finish the setup first', msg: { key: 'err.setupIncomplete' } } }
        const edit = body as unknown as PipelineEdit
        const problems = checkPipeline(edit)
        if (problems.length > 0) return { status: 422, body: { error: 'the definition is not a valid pipeline', problems } }
        const target = configTarget()
        if (configRepositoryName() === '' || !target) return mockPipelineNoRepository()
        const current = mockPipelineList(stepSettings, configRepositoryName(), configActiveCommit()).pipelines.find((p) => p.name === edit.name)
        const activeText = current && !current.built_in ? renderPipeline({ ...current, base: '' }) : ''
        if ((edit.base ?? '') !== (activeText === '' ? '' : mockBase(activeText))) return mockPipelineBaseChanged()
        if (activeText !== '' && activeText === renderPipeline(edit)) {
          return { status: 409, body: { error: 'nothing to change', msg: { key: 'err.pipelineUnchanged' } } }
        }
        if (pipelineOpenChanges.has(edit.name)) return mockPipelineFileOpen()
        const verb = activeText === '' ? 'Add' : 'Change'
        const item = makePipelineItem(target.id, `${verb} pipeline: ${edit.name}`, `Add or change one pipeline file of this configuration repository: \`pipeline/${edit.name}.yaml\`. The file is attached to this job and holds the exact text.\n\nChange no other file.\n`, edit.name)
        return { status: 201, body: { work_item_id: item.id } }
      }
      if (id !== 'change') return fail(404, `no route ${method} ${path}`)
      if (!setupComplete()) return { status: 409, body: { error: 'finish the setup first', msg: { key: 'err.setupIncomplete' } } }
      const instruction = String(body.instruction ?? '').trim()
      if (instruction === '') return fail(400, 'instruction must not be empty')
      if ([...instruction].length > 4000) return fail(400, 'instruction is longer than 4000 characters')
      const target = configTarget()
      if (configRepositoryName() === '' || !target) {
        return {
          status: 409,
          body: { error: 'no configuration repository is set', msg: { key: 'err.pipelineNoConfigRepo' } },
        }
      }
      const item = makeItem({
        id: nextId('wi'), repository_id: target.id, title: 'Change the pipelines',
        body: `Change the pipeline definitions of this configuration repository as the owner describes below.\n\nInstruction of the owner:\n\n${instruction}\n`,
        phase: 'ready', next_step: 'implement', commit_type: 'feat', branch_slug: 'change-pipelines', priority: 1, attempts: 0,
        created_at: new Date().toISOString(), planned_paths: ['pipeline'], generated_paths: [], limits: { ...defaultLimits },
      })
      items.push(item)
      audit(item.id, 0, 'create', 'the owner added the work item')
      return { status: 201, body: { work_item_id: item.id } }
    }
    case 'GET work-items/:id': {
      const item = items.find((i) => i.id === id)
      return item ? ok(detailView(item)) : fail(404, 'work item not found')
    }
    case 'PUT work-items/:id/plan-references': {
      const item = items.find((i) => i.id === id)
      if (!item) return fail(404, 'work item not found')
      const target = repositories.find((r) => r.id === item.repository_id)
      const named = planReferencesOf(body.plan_references, target?.name ?? '')
      if ('problem' in named) return fail(400, named.problem)
      if (!item.plan_references_editable) {
        return fail(409, 'the references of the plan can only change before the first session of the work item started')
      }
      item.plan_references = named.refs
      return ok(detailView(item))
    }
    case 'POST work-items/:id/pause': {
      const item = items.find((i) => i.id === id)
      if (!item) return fail(404, 'work item not found')
      item.paused = body.paused === true
      audit(item.id, 0, item.paused ? 'pause' : 'resume', 'the owner changed the pause of the work item')
      return ok(listView(item))
    }
    case 'POST work-items/:id/cancel': {
      const item = items.find((i) => i.id === id)
      if (!item) return fail(404, 'work item not found')
      if (item.phase === 'done' || item.phase === 'cancelled') return fail(409, `work item is already ${item.phase}`)
      cancelItem(item)
      return ok(listView(item))
    }
    case 'POST work-items/:id/cleanup/retry': {
      const item = items.find((i) => i.id === id)
      if (!item) return fail(404, 'not found')
      // The mock cleans up at once, so its cleanup never fails.
      if (!item.cleanup_failed) return fail(409, 'the cleanup of the work item did not fail')
      item.cleanup_failed = false
      return ok(listView(item))
    }
    case 'DELETE work-items/:id': {
      const item = items.find((i) => i.id === id)
      if (!item) return fail(404, 'not found')
      const final = item.phase === 'done' || item.phase === 'cancelled'
      if (!final && query.get('cancel') !== '1') return fail(409, 'cancel the work item first')
      const parent = items.find((other) => other.id === item.parent_id)
      if (parent && parent.phase !== 'done' && parent.phase !== 'cancelled') {
        return fail(409, 'the work item is a slice of an open work item, cancel or delete that one')
      }
      if (!final) cancelItem(item)
      // The mock has no GitHub: the cleanup is done at once, so the item is gone at once.
      for (const other of [item, ...items.filter((child) => child.parent_id === item.id)]) {
        items.splice(items.indexOf(other), 1)
      }
      return ok()
    }

    case 'POST work-items/:id/plan/approve':
    case 'POST work-items/:id/plan/reject': {
      const item = items.find((i) => i.id === id)
      if (!item) return fail(404, 'work item not found')
      const info = item.plan
      if (!info || item.card_reason !== 'plan_gate' || info.state !== 'proposed') return fail(409, 'the work item is not waiting at a plan gate')
      if (body.round !== info.round) return fail(409, `the plan is at round ${info.round}, not round ${String(body.round)}, reload the page`)
      const open = cards.filter((c) => c.work_item_id === item.id && !c.answered_at && !c.withdrawn_at)
      // An approval without edits is routine. A comment and an approval with edits are decisions.
      const closeCards = (answer: string, kind: 'routine' | 'decision'): void => {
        for (const c of open) {
          c.answer = answer
          c.answered_at = new Date().toISOString()
          decisions.unshift(decisionRow({
            id: nextId('dec'), repository_name: item.repository_name, work_item_id: item.id, kind, card_reason: 'plan_gate',
            question: c.question, answer, decided_at: c.answered_at,
          }))
        }
      }
      if (route.endsWith('/reject')) {
        const comment = String(body.comment ?? '').trim()
        if (comment === '') return fail(400, 'comment must have 1 to 4000 characters and no control characters')
        if (item.plan_rounds >= item.limits.max_plan_rounds) return fail(409, `the plan round limit of ${item.limits.max_plan_rounds} is reached, approve, edit or cancel instead`)
        info.state = 'rejected'
        info.comment = comment
        info.decided_at = new Date().toISOString()
        if (info.concept_state === 'proposed') info.concept_state = 'rejected'
        info.adr_states = (info.adrs ?? []).map(() => ({ state: 'discarded' }))
        info.skill_states = (info.global_skills ?? []).map(() => ({ state: 'discarded' }))
        item.phase = 'ready'
        item.card_reason = ''
        closeCards(comment, 'decision')
        audit(item.id, 0, 'plan_rejected', `plan sent back, round ${item.plan_rounds + 1} follows: ${comment}`)
        return ok(listView(item))
      }
      if (info.concept_state === 'proposed') {
        if (body.concept !== 'accept' && body.concept !== 'reject') return fail(400, 'the plan proposes a concept change, set concept to accept or reject')
        if (body.concept === 'accept') {
          // The text is attached to the first slice as a file. It reaches the repository with that pull request.
          info.concept_state = 'accepted'
          audit(item.id, 0, 'concept_updated', `the owner accepted the concept change: ${info.concept_change?.reason ?? ''}`)
        } else {
          info.concept_state = 'rejected'
          audit(item.id, 0, 'concept_rejected', 'the owner rejected the concept change')
        }
      } else if (body.concept) {
        return fail(400, 'the plan proposes no concept change')
      }
      const proposals = info.adrs ?? []
      const choices = Array.isArray(body.adrs) ? (body.adrs as Array<{ decision?: string; proposal?: Record<string, string> }>) : []
      if (choices.length !== proposals.length) return fail(400, 'decide on every record proposal of the plan')
      let rewrote = typeof body.concept_text === 'string' && body.concept_text !== '' && body.concept_text !== info.concept_change?.text
      const states: ADRState[] = []
      for (const [index, proposal] of proposals.entries()) {
        const choice = choices[index]
        if (choice?.decision !== 'accept' && choice?.decision !== 'reject') return fail(400, 'decide on every record proposal of the plan')
        const accepted = choice.decision === 'accept'
        const text = accepted && choice.proposal ? { ...proposal, ...choice.proposal } : proposal
        // The slice is no text: moving the file to another slice is no edit.
        const { slice: _slice, ...own } = text
        const { slice: _original, ...before } = proposal
        rewrote = rewrote || (accepted && choice.proposal !== undefined && JSON.stringify(own) !== JSON.stringify(before))
        states.push({ state: accepted ? 'accepted' : 'rejected' })
        audit(item.id, 0, accepted ? 'adr_accepted' : 'adr_rejected', `the owner ${accepted ? 'accepted' : 'rejected'} the record proposal: ${proposal.title}`)
      }
      info.adr_states = states
      const skills = info.global_skills ?? []
      const skillChoices = Array.isArray(body.skills) ? (body.skills as Array<{ decision?: string; proposal?: Record<string, string> }>) : []
      if (skillChoices.length !== skills.length) return fail(400, 'decide on every skill proposal of the plan')
      const skillStates: ADRState[] = []
      for (const [index, proposal] of skills.entries()) {
        const choice = skillChoices[index]
        if (choice?.decision !== 'accept' && choice?.decision !== 'reject') return fail(400, 'decide on every skill proposal of the plan')
        const accepted = choice.decision === 'accept'
        rewrote = rewrote || (accepted && choice.proposal !== undefined && choice.proposal.text !== proposal.text)
        skillStates.push({ state: accepted ? 'accepted' : 'rejected' })
        audit(item.id, 0, accepted ? 'skill_accepted' : 'skill_rejected', `the owner ${accepted ? 'accepted' : 'rejected'} the skill proposal: ${proposal.name}`)
      }
      info.skill_states = skillStates
      const edited = body.plan as { plan?: string; slices?: Slice[] } | undefined
      if (edited?.slices) {
        info.slices = edited.slices
        info.plan = edited.plan ?? info.plan
        info.edited = true
      }
      info.state = 'approved'
      info.decided_at = new Date().toISOString()
      closeCards(info.edited || rewrote ? 'Approved with edits' : 'Approved', info.edited || rewrote ? 'decision' : 'routine')
      item.card_reason = ''
      if (info.slices.length === 1) {
        item.phase = 'ready'
        item.next_step = 'implement'
        item.skills = info.slices[0]?.skills ?? []
        item.references = info.slices[0]?.references ?? []
        item.pipeline = info.slices[0]?.pipeline || 'default'
      } else {
        item.phase = 'waiting_children'
        item.children_total = info.slices.length
      }
      audit(item.id, 0, 'plan_approved', `plan approved with ${info.slices.length} slices: Approved`)
      return ok(listView(item))
    }

    case 'POST work-items/:id/learnings/decide': {
      const item = items.find((i) => i.id === id)
      const learning = item?.learning
      if (!item || !learning || learning.state !== 'proposed') return fail(409, 'no learning proposals wait for a decision')
      const adrs = learning.adrs ?? []
      const skills = learning.global_skills ?? []
      const adrChoices = Array.isArray(body.adrs) ? (body.adrs as Array<{ decision?: string }>) : []
      const skillChoices = Array.isArray(body.skills) ? (body.skills as Array<{ decision?: string }>) : []
      if (adrChoices.length !== adrs.length || skillChoices.length !== skills.length) return fail(400, 'decide on every proposal of the learnings')
      const states = (choices: Array<{ decision?: string }>): ADRState[] | null =>
        choices.every((choice) => choice.decision === 'accept' || choice.decision === 'reject')
          ? choices.map((choice) => ({ state: choice.decision === 'accept' ? 'accepted' : 'rejected' }))
          : null
      const adrStates = states(adrChoices)
      const skillStates = states(skillChoices)
      if (!adrStates || !skillStates) return fail(400, 'decide on every proposal of the learnings')
      // An accepted proposal that came back with a text is the edited one, as on the server: the
      // file holds exactly the text the owner accepted.
      type Edited = { decision?: string; proposal?: Record<string, unknown> }
      adrChoices.forEach((choice, index) => {
        const edited = (choice as Edited).proposal
        if (choice.decision === 'accept' && edited && adrs[index]) Object.assign(adrs[index]!, { ...edited, global: adrs[index]!.global })
      })
      skillChoices.forEach((choice, index) => {
        const edited = (choice as Edited).proposal
        if (choice.decision === 'accept' && edited && typeof edited.text === 'string' && skills[index]) skills[index]!.text = edited.text
      })
      learning.adr_states = adrStates
      learning.skill_states = skillStates
      learning.state = 'done'
      learning.decided_at = new Date().toISOString()
      audit(item.id, 0, 'skill_accepted', 'the owner decided on the learnings')
      return ok(listView(item))
    }

    case 'GET cards': {
      const all = query.get('state') === 'all'
      const list = cards.filter((c) => all || (c.answered_at === null && c.withdrawn_at === null))
      // The open learning proposals of a finished item stand in the inbox, as the server lists them.
      for (const item of items) {
        const count = openProposals(item)
        if (count === 0) continue
        list.push({
          id: `learning-${item.id}`,
          work_item_id: item.id,
          work_item_title: item.title,
          repository_name: item.repository_name,
          reason: 'learning_proposals',
          question: `${count} learning proposals wait for your decision at this finished work item.`,
          msg: { key: 'card.learningProposals', params: { count } },
          options: [],
          recommend: 0,
          answer: null,
          opened_at: item.learning?.updated_at ?? new Date().toISOString(),
          answered_at: null,
          withdrawn_at: null,
        })
      }
      return ok([...list].sort((a, b) => a.opened_at.localeCompare(b.opened_at)))
    }
    case 'POST cards/:id/answer': {
      const found = cards.find((c) => c.id === id)
      if (!found) return fail(404, 'card not found')
      if (found.answered_at || found.withdrawn_at) return fail(409, 'the card is already closed')
      if (found.reason === 'plan_gate') return fail(409, 'answer a plan gate with approve or reject')
      const answer = String(body.answer ?? '').trim()
      if (answer === '') return fail(400, 'answer is required')
      found.answer = answer
      found.answered_at = new Date().toISOString()
      const item = items.find((i) => i.id === found.work_item_id)
      const chosen = (found.options ?? []).find((option) => option.label === answer)?.key ?? ''
      if (item && chosen === 'cancel') {
        // The server cancels the item, which also closes the card.
        cancelItem(item)
        found.withdrawn_at = null
      } else if (item && chosen === 'done' && found.reason === 'branch_ready') {
        item.phase = 'done'
        item.card_reason = ''
        audit(item.id, 0, 'answer', 'the owner marked the branch as used, the work is done')
      } else if (item) {
        item.phase = 'ready'
        item.card_reason = ''
        if (found.reason === 'commit_signature' && answer === 'Sign the commits again') {
          // The server then starts the re-sign job, which has no session.
          item.next_step = 'resign'
          audit(item.id, 0, 'resign_requested', 'the owner asked to sign the commits of the branch again', item.head_sha)
        } else {
          audit(item.id, 0, 'answer', 'the owner answered the card, the step returns to the queue')
        }
      }
      // A fixed option of the server is a routine answer, free text and a chosen option of a session are decisions.
      const fixed = (found.options ?? []).some((option) => option.key !== undefined && option.key !== '' && option.label === answer)
      decisions.unshift(decisionRow({
        id: nextId('dec'), repository_name: found.repository_name, work_item_id: found.work_item_id, kind: fixed ? 'routine' : 'decision',
        card_reason: found.reason, question: found.question, answer, decided_at: found.answered_at,
      }))
      return ok(found)
    }

    case 'GET decisions': {
      const q = (query.get('q') ?? '').toLowerCase()
      const kind = query.get('kind') ?? 'decision'
      if (!['decision', 'routine', 'all'].includes(kind)) return fail(400, 'kind must be decision, routine or all')
      const repo = query.get('repo') ?? ''
      const list = decisions.filter((d) => {
        if (kind === 'decision' && d.kind === 'routine') return false
        if (kind === 'routine' && d.kind !== 'routine') return false
        if (repo !== '' && d.repository_id !== repo) return false
        return q === '' || `${d.question} ${d.answer} ${d.repository_name}`.toLowerCase().includes(q)
      })
      return ok([...list].sort((a, b) => b.decided_at.localeCompare(a.decided_at)).slice(0, 100))
    }

    case 'GET decision-records': {
      const q = (query.get('q') ?? '').toLowerCase()
      const scope = query.get('scope') ?? ''
      const repo = query.get('repo') ?? ''
      const status = query.get('status') ?? ''
      const list = records.filter((r) => {
        if (scope !== '' && r.scope !== scope) return false
        if (repo !== '' && r.repository_id !== repo) return false
        if (status !== '' && r.status !== status) return false
        return q === '' || `${r.title} ${r.summary}`.toLowerCase().includes(q)
      })
      return ok(list.map((r) => recordView(r, false)))
    }
    case 'POST decision-records': {
      const created = createRecord(body)
      return typeof created === 'string' ? fail(created.includes('replace') || created.includes('promoted') ? 409 : 400, created) : { status: 201, body: created }
    }
    case 'GET decision-records/:id': {
      const found = records.find((r) => r.id === id)
      return found ? ok(recordView(found, true)) : fail(404, 'not found')
    }

    case 'GET devices':
      return ok(
        devices.map((device) => {
          // The keys of the device, each with the labels of the profiles that name it.
          const lines = device.inventory.signing_key ? [device.inventory.signing_key] : []
          const keys = lines.map((line) => {
            const bare = line.split(/\s+/).slice(0, 2).join(' ')
            return { key: bare, fingerprint: fingerprintOf(bare), profiles: identities.filter((entry) => entry.signing_key === bare).map((entry) => entry.label) }
          })
          return { ...device, keys }
        }),
      )
    case 'GET limits':
      return ok(mockLimits)
    case 'PATCH devices/:id': {
      const device = devices.find((d) => d.id === id)
      if (!device) return fail(404, 'device not found')
      if (typeof body.slots === 'number') {
        if (body.slots > 16) return fail(400, 'slots must be at most 16')
        device.slots = body.slots
      }
      if (typeof body.name === 'string') {
        const name = body.name.trim()
        if (name.length < 1 || name.length > 64) return fail(400, 'name must have 1 to 64 characters')
        if (devices.some((d) => d.id !== device.id && d.name === name)) return fail(409, `the name ${name} is taken`)
        device.name = name
      }
      return ok(device)
    }
    case 'POST devices/:id/revoke': {
      const device = devices.find((d) => d.id === id)
      if (!device) return fail(404, 'device not found')
      device.revoked = true
      device.online = false
      device.busy = 0
      return ok(device)
    }
    case 'POST enrolment-tokens': {
      const token = `mock-enrol-${between(100000, 999999)}`
      return ok({ token, expires_at: new Date(Date.now() + 15 * MINUTE).toISOString(), command: `argus-runner enrol --server http://localhost:5173 --token ${token}` })
    }

    case 'GET usage': {
      const wanted = Number(query.get('days') ?? '14')
      const days = Number.isFinite(wanted) && wanted >= 1 ? Math.min(90, Math.floor(wanted)) : 14
      return ok(usageReport(days))
    }

    case 'GET push/key':
      // A syntactically valid P-256 public key. The mock never sends a push.
      return ok({ public_key: 'BEl62iUYgUivxIkv69yViEuiBIa-Ib9-SkvMeAtA3LFgDzkrxZJjSgSnfckjBJuBkr3qBUYIHBQFLXYp5Nksh8U' })
    case 'POST push/subscriptions':
    case 'DELETE push/subscriptions':
      return typeof body.endpoint === 'string' ? ok() : fail(400, 'endpoint is required')
  }
  return fail(404, `no route ${method} ${path}`)
}
