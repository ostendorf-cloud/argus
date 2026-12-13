import type {
  Answer,
  AuthConfig,
  Card,
  Concept,
  ConfigDiff,
  ConfigOverview,
  ConfigStateDetail,
  Decision,
  DecisionRecord,
  DecisionRecordCreated,
  Device,
  DevicePatch,
  EnrolmentToken,
  GitHubRepositories,
  IntakeAccepted,
  IntakeItem,
  IntakeKey,
  IntakeSource,
  IntakeSourceCreated,
  IntakeSourcePatch,
  IntakeSummary,
  KnowledgeList,
  Me,
  Msg,
  NewDecisionRecord,
  NewIntakeSource,
  NewRepository,
  NewWorkItem,
  PauseRequest,
  PipelineChangeCreated,
  Pipeline,
  PipelineEdit,
  PipelineList,
  PipelinePreview,
  PipelineSource,
  PlanApproval,
  LearningDecision,
  PlanRejection,
  IdentityProfileInput,
  Profile,
  ProfileEmails,
  SigningKeyRegistration,
  SigningKeyStatus,
  SigningKeyStatuses,
  ProfileUpdate,
  PushKey,
  PushSubscriptionBody,
  RateLimit,
  RepoKnowledgeDetail,
  Repository,
  RepositoryPatch,
  Settings,
  SliceReference,
  StepSettings,
  TokenLogin,
  UsageReport,
  WorkItem,
  WorkItemDetail,
} from './types'
import { serverText } from '../lib/servertext'

/** An HTTP error of the API. Status 0 means the request never got an answer. */
export class ApiError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

let unauthorizedHandler: (() => void) | null = null

/** Registers what happens when the API answers 401. The app sends the owner to the login. */
export function onUnauthorized(handler: (() => void) | null): void {
  unauthorizedHandler = handler
}

interface RequestOptions {
  /** A 401 of a login attempt is an error of the form, not a lost session. */
  skipUnauthorizedHandler?: boolean
}

async function errorText(response: Response): Promise<string> {
  const fallback = `Request failed with status ${response.status}`
  try {
    const data: unknown = await response.json()
    if (data && typeof data === 'object' && 'error' in data) {
      const body = data as { error: unknown; msg?: Msg | null }
      // An error the server keyed is shown in the language of the app, else as it is.
      if (typeof body.error === 'string' && body.error !== '') return serverText(body.msg, body.error)
    }
  } catch {
    // The body is not JSON. The status has to do.
  }
  return fallback
}

export async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  options: RequestOptions = {},
): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (method !== 'GET' && method !== 'HEAD') headers['X-Argus-CSRF'] = '1'
  if (body !== undefined) headers['Content-Type'] = 'application/json'

  let response: Response
  try {
    response = await fetch(path, {
      method,
      headers,
      credentials: 'same-origin',
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch (cause) {
    const detail = cause instanceof Error ? cause.message : String(cause)
    throw new ApiError(0, `The server is not reachable: ${detail}`)
  }

  if (!response.ok) {
    const error = new ApiError(response.status, await errorText(response))
    if (response.status === 401 && !options.skipUnauthorizedHandler) unauthorizedHandler?.()
    throw error
  }
  if (response.status === 204) return undefined as T
  const text = await response.text()
  if (text === '') return undefined as T
  try {
    return JSON.parse(text) as T
  } catch {
    throw new ApiError(response.status, `The server sent no JSON for ${method} ${path}`)
  }
}

/** A list endpoint may answer null for an empty Go slice. */
async function list<T>(path: string): Promise<T[]> {
  return (await request<T[] | null>('GET', path)) ?? []
}

const v1 = '/api/v1'
const id = (value: string): string => encodeURIComponent(value)

export type ListState = 'open' | 'all'

export interface DecisionQuery {
  /** decision (the default), routine or all. */
  kind?: 'decision' | 'routine' | 'all'
  repo?: string
  q?: string
}

/** The query string of the filters that are set. An empty value is left out. */
function queryString(params: object): string {
  const parts = Object.entries(params as Record<string, string | undefined>)
    .filter(([, value]) => value !== undefined && value !== '')
    .map(([key, value]) => `${key}=${encodeURIComponent(value as string)}`)
  return parts.length === 0 ? '' : `?${parts.join('&')}`
}

export const api = {
  authConfig: () => request<AuthConfig>('GET', '/auth/config'),
  tokenLogin: (body: TokenLogin) =>
    request<void>('POST', '/auth/token', body, { skipUnauthorizedHandler: true }),
  logout: () => request<void>('POST', '/auth/logout'),

  me: () => request<Me>('GET', `${v1}/me`),
  profile: () => request<Profile>('GET', `${v1}/profile`),
  /** The verified addresses of the GitHub account. Only for a user who signed in with GitHub. */
  profileEmails: () => request<ProfileEmails>('GET', `${v1}/profile/emails`),
  putProfile: (body: ProfileUpdate) => request<Profile>('PUT', `${v1}/profile`, body),
  /** Stores a personal access token after GitHub accepted it. The answer never holds the token. */
  putToken: (token: string) => request<Profile>('PUT', `${v1}/profile/token`, { token }),
  deleteToken: () => request<Profile>('DELETE', `${v1}/profile/token`),
  createIdentity: (body: IdentityProfileInput) => request<Profile>('POST', `${v1}/profile/identities`, body),
  putIdentity: (id: string, body: IdentityProfileInput) =>
    request<Profile>('PUT', `${v1}/profile/identities/${encodeURIComponent(id)}`, body),
  deleteIdentity: (id: string) => request<Profile>('DELETE', `${v1}/profile/identities/${encodeURIComponent(id)}`),
  defaultIdentity: (id: string) =>
    request<Profile>('POST', `${v1}/profile/identities/${encodeURIComponent(id)}/default`),
  /** The state of every signing key of the profiles and the devices in the GitHub account. */
  signingKeys: () => request<SigningKeyStatuses>('GET', `${v1}/signing-keys`),
  /** Registers a key in the account. Only after the user confirmed it. */
  registerSigningKey: (body: SigningKeyRegistration) =>
    request<SigningKeyStatus>('POST', `${v1}/signing-keys`, body),
  settings: () => request<Settings>('GET', `${v1}/settings`),
  // Only the switch is sent.
  putSettings: (body: Pick<Settings, 'global_pause'>) => request<Settings>('PUT', `${v1}/settings`, body),

  /** The language of the texts that sessions write to the owner. */
  putOwnerLocale: (ownerLocale: string, onlyIfUnset = false) =>
    request<{ owner_locale: string }>('PUT', `${v1}/settings/owner-locale`, {
      owner_locale: ownerLocale,
      // The server then writes only when no language is stored, and answers with the one that stands.
      ...(onlyIfUnset ? { only_if_unset: true } : {}),
    }),

  /** The switch "Propose learnings after a merge". */
  putLearningSettings: (proposeLearnings: boolean) =>
    request<{ propose_learnings: boolean }>('PUT', `${v1}/settings/learnings`, { propose_learnings: proposeLearnings }),

  /** The switch "Let the plan read repositories of earlier work". */
  putPlanReferenceSettings: (on: boolean) =>
    request<{ plan_reads_earlier_work: boolean }>('PUT', `${v1}/settings/plan-references`, { plan_reads_earlier_work: on }),

  stepSettings: () => request<StepSettings>('GET', `${v1}/settings/steps`),
  putStepSettings: (body: StepSettings) => request<StepSettings>('PUT', `${v1}/settings/steps`, body),

  repositories: () => list<Repository>(`${v1}/repositories`),
  addRepository: (body: NewRepository) => request<Repository>('POST', `${v1}/repositories`, body),
  githubRepositories: (refresh = false) =>
    request<GitHubRepositories>('GET', `${v1}/github/repositories${refresh ? '?refresh=1' : ''}`),
  patchRepository: (repositoryId: string, body: RepositoryPatch) =>
    request<Repository>('PATCH', `${v1}/repositories/${id(repositoryId)}`, body),
  removeRepository: (repositoryId: string) =>
    request<void>('DELETE', `${v1}/repositories/${id(repositoryId)}`),
  repositoryKnowledge: (repositoryId: string) =>
    request<RepoKnowledgeDetail>('GET', `${v1}/repositories/${id(repositoryId)}/knowledge`),
  /** Reads the agent files of the repository now. */
  refreshRepositoryKnowledge: (repositoryId: string) =>
    request<RepoKnowledgeDetail>('POST', `${v1}/repositories/${id(repositoryId)}/knowledge/refresh`),
  /** Makes the work item that adds the agent files. The server answers 409 while one is open. */
  prepareRepository: (repositoryId: string) =>
    request<WorkItem>('POST', `${v1}/repositories/${id(repositoryId)}/prepare`),
  /** The skills and the decision records of the active configuration state and of every repository. */
  knowledge: (filters: { q?: string; scope?: string; repository_id?: string; tag?: string; kind?: string }) => {
    const query = Object.entries(filters)
      .filter(([, value]) => typeof value === 'string' && value.trim() !== '')
      .map(([key, value]) => `${key}=${encodeURIComponent(String(value))}`)
    return request<KnowledgeList>('GET', `${v1}/knowledge${query.length > 0 ? `?${query.join('&')}` : ''}`)
  },
  /** Creates the webhook. A GitHub login without the scope answers the state needs_scope. */
  createWebhook: (repositoryId: string) =>
    request<Repository>('POST', `${v1}/repositories/${id(repositoryId)}/webhook`),
  /** Removes the webhook at GitHub. force drops only the row when GitHub refuses. */
  removeWebhook: (repositoryId: string, force = false) =>
    request<Repository>('DELETE', `${v1}/repositories/${id(repositoryId)}/webhook${force ? '?force=1' : ''}`),
  concept: (repositoryId: string) =>
    request<Concept>('GET', `${v1}/repositories/${id(repositoryId)}/concept`),
  generateConcept: (repositoryId: string) =>
    request<WorkItem>('POST', `${v1}/repositories/${id(repositoryId)}/concept/generate`),

  workItems: (state: ListState = 'open') => list<WorkItem>(`${v1}/work-items?state=${state}`),
  addWorkItem: (body: NewWorkItem) => request<WorkItem>('POST', `${v1}/work-items`, body),
  workItem: (workItemId: string) =>
    request<WorkItemDetail>('GET', `${v1}/work-items/${id(workItemId)}`),
  /** Replaces the references the owner named for the plan. Works until the first session started. */
  putPlanReferences: (workItemId: string, references: SliceReference[]) =>
    request<WorkItemDetail>('PUT', `${v1}/work-items/${id(workItemId)}/plan-references`, { plan_references: references }),
  pauseWorkItem: (workItemId: string, body: PauseRequest) =>
    request<WorkItem>('POST', `${v1}/work-items/${id(workItemId)}/pause`, body),
  cancelWorkItem: (workItemId: string) =>
    request<WorkItem>('POST', `${v1}/work-items/${id(workItemId)}/cancel`),
  /**
   * Deletes a finished work item. With cancelFirst an open one is cancelled and deleted once
   * the cleanup is done: the answer is the item, still there, with delete_requested set.
   */
  deleteWorkItem: (workItemId: string, options: { cancelFirst?: boolean; force?: boolean } = {}) => {
    const query = [options.cancelFirst ? 'cancel=1' : '', options.force ? 'force=1' : '']
      .filter((part) => part !== '')
      .join('&')
    return request<WorkItem | undefined>(
      'DELETE',
      `${v1}/work-items/${id(workItemId)}${query === '' ? '' : `?${query}`}`,
    )
  },
  /** Starts the cleanup at GitHub again after it gave up. */
  retryCleanup: (workItemId: string) =>
    request<WorkItem>('POST', `${v1}/work-items/${id(workItemId)}/cleanup/retry`),
  approvePlan: (workItemId: string, body: PlanApproval) =>
    request<WorkItem>('POST', `${v1}/work-items/${id(workItemId)}/plan/approve`, body),
  rejectPlan: (workItemId: string, body: PlanRejection) =>
    request<WorkItem>('POST', `${v1}/work-items/${id(workItemId)}/plan/reject`, body),
  /** Accepts, edits or rejects each learning of a finished work item. */
  decideLearning: (workItemId: string, body: LearningDecision) =>
    request<WorkItem>('POST', `${v1}/work-items/${id(workItemId)}/learnings/decide`, body),

  cards: (state: ListState = 'open') => list<Card>(`${v1}/cards?state=${state}`),
  answerCard: (cardId: string, body: Answer) =>
    request<Card>('POST', `${v1}/cards/${id(cardId)}/answer`, body),

  decisions: (filter: DecisionQuery = {}) => list<Decision>(`${v1}/decisions${queryString(filter)}`),

  /** The cache of the record files. The files are the truth. */
  decisionRecord: (recordId: string) => request<DecisionRecord>('GET', `${v1}/decision-records/${id(recordId)}`),
  /** Makes the work item that adds a record as a file. */
  addDecisionRecord: (body: NewDecisionRecord) =>
    request<DecisionRecordCreated>('POST', `${v1}/decision-records`, body),

  devices: () => list<Device>(`${v1}/devices`),
  limits: () => list<RateLimit>(`${v1}/limits`),
  patchDevice: (deviceId: string, body: DevicePatch) =>
    request<Device>('PATCH', `${v1}/devices/${id(deviceId)}`, body),
  revokeDevice: (deviceId: string) =>
    request<Device>('POST', `${v1}/devices/${id(deviceId)}/revoke`),
  /** Hides a revoked device. The server answers 409 for one that is not revoked. */
  removeDevice: (deviceId: string) => request<void>('DELETE', `${v1}/devices/${id(deviceId)}`),
  enrolmentToken: () => request<EnrolmentToken>('POST', `${v1}/enrolment-tokens`),

  config: () => request<ConfigOverview>('GET', `${v1}/knowledge/config`),
  putConfigRepository: (repository: string) =>
    request<ConfigOverview>('PUT', `${v1}/knowledge/config/repository`, { repository }),
  deleteConfigRepository: () => request<void>('DELETE', `${v1}/knowledge/config/repository`),
  checkConfig: () => request<ConfigOverview>('POST', `${v1}/knowledge/config/check`),
  configState: (stateId: string) =>
    request<ConfigStateDetail>('GET', `${v1}/knowledge/config/states/${id(stateId)}`),
  configDiff: (stateId: string) =>
    request<ConfigDiff>('GET', `${v1}/knowledge/config/states/${id(stateId)}/diff`),
  /** confirm is the loosening token of the diff the owner saw. It is empty when the diff has no loosening. */
  /** gates maps each group of review changes to the token of the diff the owner saw. */
  activateConfig: (stateId: string, confirm: string, gates: Record<string, string> = {}) =>
    request<ConfigOverview>('POST', `${v1}/knowledge/config/states/${id(stateId)}/activate`, {
      confirm_loosening: confirm,
      confirm_gates: gates,
    }),
  rollbackConfig: (confirm: string, gates: Record<string, string> = {}) =>
    request<ConfigOverview>('POST', `${v1}/knowledge/config/rollback`, {
      confirm_loosening: confirm,
      confirm_gates: gates,
    }),

  /** The pipelines of the active configuration state, or the built-in ones. */
  pipelines: () => request<PipelineList>('GET', `${v1}/pipelines`),
  pipeline: (name: string) => request<Pipeline>('GET', `${v1}/pipelines/${id(name)}`),
  /** Makes the work item in the configuration repository that carries out the change. */
  changePipelines: (instruction: string) =>
    request<PipelineChangeCreated>('POST', `${v1}/pipelines/change`, { instruction }),
  /** What the editor starts from: the definition, the active file and the base a save sends back. */
  pipelineSource: (name: string) => request<PipelineSource>('GET', `${v1}/pipelines/${id(name)}/source`),
  /** The file the definition produces and the problems of the validation. It changes nothing. */
  previewPipeline: (edit: PipelineEdit) => request<PipelinePreview>('POST', `${v1}/pipelines/preview`, edit),
  /** Makes the work item that adds or changes the file of the pipeline. */
  savePipeline: (edit: PipelineEdit) => request<PipelineChangeCreated>('POST', `${v1}/pipelines/edit`, edit),
  /** Makes the work item that removes the file of the pipeline. */
  removePipeline: (name: string, base: string) =>
    request<PipelineChangeCreated>('POST', `${v1}/pipelines/${id(name)}/remove`, { base }),

  intakeSources: () => list<IntakeSource>(`${v1}/intake/sources`),
  /** Makes a source. For an api source the answer holds the key, this once. */
  addIntakeSource: (body: NewIntakeSource) => request<IntakeSourceCreated>('POST', `${v1}/intake/sources`, body),
  patchIntakeSource: (sourceId: string, body: IntakeSourcePatch) =>
    request<IntakeSource>('PATCH', `${v1}/intake/sources/${id(sourceId)}`, body),
  /** Removes the source and its items. Work items made from them stay. */
  removeIntakeSource: (sourceId: string) => request<void>('DELETE', `${v1}/intake/sources/${id(sourceId)}`),
  /** Makes a new key of an api source. The old one stops working. */
  rotateIntakeKey: (sourceId: string) => request<IntakeKey>('POST', `${v1}/intake/sources/${id(sourceId)}/key`),
  revokeIntakeKey: (sourceId: string) => request<IntakeSource>('DELETE', `${v1}/intake/sources/${id(sourceId)}/key`),
  /** The items that wait, or with all the newest 200 of every state. */
  intakeItems: (state: 'new' | 'all' = 'new') => list<IntakeItem>(`${v1}/intake/items?state=${state}`),
  intakeItem: (itemId: string) => request<IntakeItem>('GET', `${v1}/intake/items/${id(itemId)}`),
  /** Accepts the item as the owner saw it. The server answers 409 when the item changed since that version. */
  acceptIntakeItem: (itemId: string, version: number) =>
    request<IntakeAccepted>('POST', `${v1}/intake/items/${id(itemId)}/accept`, { version }),
  rejectIntakeItem: (itemId: string) => request<IntakeItem>('POST', `${v1}/intake/items/${id(itemId)}/reject`),
  intakeSummary: () => request<IntakeSummary>('GET', `${v1}/intake/summary`),

  usage: (days: number) => request<UsageReport>('GET', `${v1}/usage?days=${days}`),

  pushKey: () => request<PushKey>('GET', `${v1}/push/key`),
  addPushSubscription: (body: PushSubscriptionBody) =>
    request<void>('POST', `${v1}/push/subscriptions`, body),
  removePushSubscription: (body: PushSubscriptionBody) =>
    request<void>('DELETE', `${v1}/push/subscriptions`, body),
}
