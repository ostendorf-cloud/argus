// Wire types of the owner API. They mirror internal/api/api.go field by field.
// Times are RFC 3339 strings in UTC.

export interface Me {
  subject: string
  name: string
  /** How the user signed in: "github", "oidc" or "owner". For "github" the subject is the numeric account id. */
  kind: string
  /**
   * The state of the workspace of the user. With "reauth" GitHub rejects the stored token, and
   * the user stores a new one in the profile.
   */
  account_state: 'active' | 'reauth' | 'suspended'
  /** False while the profile lacks the author name, the email or the token. */
  setup_complete: boolean
}

/** What GitHub reported when the token was stored. The token itself never leaves the server. */
export interface GitHubToken {
  /** "classic" or "fine_grained", or "oauth" for the token of Sign in with GitHub. */
  kind: string
  /** The GitHub account the token acts for. */
  login: string
  /** The scopes of a classic token. A fine-grained token has none. */
  scopes: string[]
  repositories: number
  repositories_truncated: boolean
  verified_at: string
}

/** One identity the commits of a repository can carry. Exactly one profile is the default. */
export interface IdentityProfile {
  id: string
  label: string
  git_name: string
  git_email: string
  /** The public key line without comment. Empty means the own key of the device. */
  signing_key: string
  /** The SHA256 fingerprint of the key, empty without a key. */
  fingerprint: string
  default: boolean
  confirmed: boolean
  /** The number of repositories that use the profile. */
  repositories: number
}

export interface IdentityProfileInput {
  label: string
  git_name: string
  git_email: string
  signing_key: string
}

/** The state of a signing key in the GitHub account of the user. */
export type KeyState = 'registered' | 'not_registered' | 'unavailable' | 'unknown'

export interface SigningKeyStatus {
  key: string
  fingerprint: string
  state: KeyState
  /** True when the user can confirm the registration. */
  can_register: boolean
}

export interface SigningKeyStatuses {
  keys: SigningKeyStatus[]
}

/** Registers a key after the user confirmed it. One of profile_id and device_id names the source. */
export interface SigningKeyRegistration {
  key: string
  profile_id?: string
  device_id?: string
}

/** The key an open signature card offers to register. */
export interface CardKey {
  key: string
  fingerprint: string
  profile_id: string
  profile_label: string
  can_register: boolean
}

export interface Profile {
  git_name: string
  git_email: string
  /** True once the identity was saved. A GitHub user confirms the email once. */
  confirmed?: boolean
  /** Every identity profile, the default first. */
  profiles: IdentityProfile[]
  /** Null while no token is stored. */
  token: GitHubToken | null
}

export interface ProfileUpdate {
  /** For a GitHub user empty, or the name of the account. */
  git_name: string
  git_email: string
}

/** A verified email address of the GitHub account of the user. */
export interface ProfileEmail {
  email: string
  primary: boolean
  /** The private address GitHub keeps for the account. */
  noreply: boolean
}

export interface ProfileEmails {
  emails: ProfileEmail[]
}

/** What the app needs before anyone is logged in. GET /api/v1/config, without a session. */
export interface PublicConfig {
  /** A BCP 47 tag such as "en-US". The server reads it from ARGUS_DEFAULT_LOCALE. */
  default_locale: string
  /** True when the server is set up for webhooks (ARGUS_WEBHOOK_URL). The app hides the option otherwise. */
  webhooks?: boolean
}

export interface AuthConfig {
  /** Sign in with GitHub. At most one of the three is true. */
  github?: boolean
  oidc: boolean
  token: boolean
}

export interface TokenLogin {
  token: string
}

/**
 * A sentence of the server as data: a key and its parameters. A parameter is text, a number,
 * another message or a list of those. See lib/servertext.ts.
 */
export interface Msg {
  key: string
  params?: Record<string, unknown>
}

export interface Settings {
  global_pause: boolean
  /** The language of the texts sessions write to the owner, a tag like "de-DE". */
  owner_locale?: string
  /** False while the owner never chose a language. owner_locale then holds the server default. */
  owner_locale_set?: boolean
  /** The switch "Propose learnings after a merge". It has its own route. */
  propose_learnings?: boolean
  /** The switch "Let the plan read repositories of earlier work". It has its own route. */
  plan_reads_earlier_work?: boolean
}

/** The model and the reasoning effort of one step that runs a session. */
export interface StepSetting {
  /** plan, implement, rework, review or learnings. */
  step: string
  model: string
  /** low, medium, high, xhigh or max. */
  effort: string
}

export interface StepSettings {
  steps: StepSetting[]
}

export interface Repository {
  id: string
  name: string
  default_branch: string
  paused: boolean
  created_at: string
  /** The identity profile the repository uses. Always set. */
  profile_id: string
  profile_label: string
  webhook: Webhook
  /** What the index read from the agent files of the repository. Always set. */
  knowledge: RepoKnowledge
  /** The advanced settings. Always set. */
  policy: RepositoryPolicy
}

export type PullRequestMode = 'ready' | 'draft' | 'none'
export type BranchDone = 'owner' | 'upstream'

/** The advanced settings of a repository. The defaults are what Argus did before they existed. */
export interface RepositoryPolicy {
  write_agent_files: boolean
  change_instruction_files: boolean
  write_skills: boolean
  write_decisions: boolean
  write_concept: boolean
  use_repository_knowledge: boolean
  /** Effective only with the mode ready: a draft is never merged and without a pull request nothing is. */
  argus_merges: boolean
  pull_request_mode: PullRequestMode
  /** Matters only with the mode none. */
  branch_done: BranchDone
  /** "owner/name" of the fork that receives the branches, or empty. */
  fork: string
}

/**
 * The agent files of a repository as the last read of its default branch found them. The
 * marks show the last good read, also when the latest read failed (see error).
 */
export interface RepoKnowledge {
  /** False until the first read ended. */
  indexed: boolean
  refreshed_at: string | null
  /**
   * The code of the cause of the last failed read: not_found, token, rate_limited, truncated,
   * unexpected or failed. Empty after a good read. It is never text from GitHub.
   */
  error: string
  /** A remark about the last good read, for example that skills were left out. */
  note: string
  has_agents_md: boolean
  has_claude_md: boolean
  /** True when .claude/skills is a link. */
  has_skills_link: boolean
  /** True when AGENTS.md or CLAUDE.md exists as a link. It counts as present. */
  instruction_link: boolean
  skill_count: number
  skill_problems: number
  /** True when docs/concept.md exists on the default branch. */
  has_concept: boolean
  head_sha: string
  /** True while a read of the repository runs. */
  refreshing: boolean
  /** True while an open work item adds the agent files. */
  prepare_open: boolean
}

export interface RepoSkill {
  name: string
  path: string
  description: string
  tags: string[]
  paths: string[]
  ci_job: string
  /** Why the skill is never used. Empty for a skill that is fine. */
  problem: string
  source_url: string
}

export interface RepoKnowledgeDetail extends RepoKnowledge {
  skills: RepoSkill[]
}

/**
 * One skill or one decision record in the Knowledge view. Text from a repository: render it as
 * text only. A record has an id, a number, a title and a status, and its name reads "ADR-0003".
 */
export interface KnowledgeItem {
  kind: 'skill' | 'decision'
  id?: string
  number?: number
  title?: string
  status?: string
  duplicate?: boolean
  /** True for a decision record the configuration repository keeps for a repository of other people. */
  from_config?: boolean
  /** owner is a skill that the configuration repository keeps for one repository of other people. */
  scope: 'global' | 'owner' | 'repository'
  repository_id: string
  repository_name: string
  name: string
  description: string
  tags: string[]
  paths: string[]
  ci_job: string
  /** The GitHub URL of the file at the indexed commit. */
  source_url: string
  /** The active configuration commit, or the commit the repository was read at. */
  version: string
  /** Why the skill is never used. Empty for a skill that is fine. */
  problem: string
}

export interface KnowledgeList {
  items: KnowledgeItem[]
  /** Every tag of any skill, so the filter offers them whatever else is selected. */
  tags: string[]
}

/**
 * The state of the webhook of a repository: off (none), pending (made, no signed delivery yet),
 * verified, failed (see reason_code), needs_scope (the GitHub login must add a scope) or
 * no_deliveries (nothing arrived for a day while pull requests wait).
 */
export type WebhookState = 'off' | 'pending' | 'verified' | 'failed' | 'needs_scope' | 'no_deliveries'

export interface Webhook {
  state: WebhookState
  /** "permission" or "error" for a failed hook. */
  reason_code: string
  reason: string
  /** classic, fine_grained or oauth. */
  token_kind: string
  verified_at: string | null
  last_delivery_at: string | null
}

export interface NewRepository {
  name: string
  default_branch: string
  /** Empty means the default profile. */
  profile_id?: string
  /** Asks for the webhook of the repository. */
  webhook?: boolean
}

/** A repository the GitHub credentials of the server can reach. */
export interface GitHubRepository {
  name: string
  default_branch: string
  private: boolean
  archived: boolean
  /** True when Argus has the repository already. */
  added: boolean
}

export interface GitHubRepositories {
  repositories: GitHubRepository[]
  /** True when GitHub offers more repositories than the list holds. */
  truncated: boolean
}

export interface RepositoryPatch {
  paused?: boolean | null
  default_branch?: string | null
  profile_id?: string | null
  policy?: Partial<RepositoryPolicy> | null
}

/** The file docs/concept.md of a repository as the index shows it. The text is data of the repository. */
export interface Concept {
  text: string
  source_url: string
  head_sha: string
  exists: boolean
}

export interface Limits {
  max_changed_lines: number
  max_context_tokens: number
  max_rework_rounds: number
  max_attempts: number
  max_ci_reruns: number
  max_plan_rounds: number
}

export type Phase =
  | 'triage'
  | 'ready'
  | 'running'
  | 'waiting_ci'
  | 'waiting_owner'
  | 'waiting_children'
  | 'done'
  | 'cancelled'

export type StepName =
  | 'plan'
  | 'implement'
  | 'precheck'
  | 'review'
  | 'rework'
  | 'merge'
  | 'session_read'
  | 'session_write'
  | 'learnings'
  | 'resign'

/**
 * Where a cost comes from. reported is the figure of the session, estimated is computed from
 * the tokens (or a sum that misses a part), unknown means no figure exists: the amount is 0
 * and must not be shown as a price.
 */
export type CostKind = 'reported' | 'estimated' | 'unknown'

export interface Usage {
  input_tokens: number
  output_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  estimated_cost_usd: number
  wall_seconds: number
  cost_kind: CostKind
}

/** The last state of one subscription limit window a device saw. */
export interface RateLimit {
  /** The window, such as five_hour or seven_day. */
  type: string
  /** allowed, allowed_warning or rejected. */
  status: string
  /** Used share as a fraction of 1, null when unknown. */
  utilization: number | null
  resets_at: string | null
  /** When the server stored the state. */
  seen_at: string
  /** The model of a model specific window, such as opus. Empty for any other window. */
  model: string
  /** The length of the window, 0 when the window is not known. */
  window_seconds: number
  /** The forecast result. A value the app does not know is handled like unknown. */
  verdict: LimitVerdict
  /** Earliest and latest time the window is full at the current pace. Null without a forecast. */
  runs_out_from: string | null
  runs_out_to: string | null
  /** True when even the faster estimate reaches the limit after the reset. Null without a forecast. */
  lasts_until_reset: boolean | null
  /** On a warning: only the earlier end is certain. runs_out_to is then the reset time. */
  may_run_out: boolean
  /** The name of the device that saw the state last. */
  seen_on: string
  /** The names of all devices that saw this window. */
  devices: string[]
}

export type LimitVerdict = 'ok' | 'warning' | 'reached' | 'unknown'

export interface WorkItem {
  id: string
  repository_id: string
  repository_name: string
  title: string
  /** 0 low, 1 normal, 2 high. */
  priority: number
  phase: Phase | string
  next_step: StepName | string
  rework_rounds: number
  attempts: number
  paused: boolean
  head_sha: string
  /** The full branch name, `<commit_type>/<branch_slug>`, empty until the first session step. */
  branch: string
  /** The Conventional Commits type. Empty for an idea without a plan and for old items. */
  commit_type: string
  /** The planned slug of the branch name. */
  branch_slug: string
  pr_number: number
  pr_url: string
  card_reason: string
  /** Why a ready item does not start: no device offers the signing key of its profile. */
  wait_msg?: Msg | null
  created_at: string
  started_at: string | null
  /** The work item this one is a slice of. Empty for a top level item. */
  parent_id: string
  plan_rounds: number
  /** The ids of the slices this item waits for until they are merged. */
  waits_for: string[]
  children_total: number
  children_done: number
  usage: Usage
  /** True while Argus still closes the pull request and deletes the branch of a cancelled item. */
  cleanup_pending: boolean
  /** True when the cleanup gave up. A pull request or a branch may be left at GitHub. */
  cleanup_failed: boolean
  /** True while the item waits for that cleanup, then to be deleted. */
  delete_requested: boolean
  /** The development pipeline the item runs by. Empty until it has one. */
  pipeline?: string
  /** The id of the own step of the pipeline the item stands at. Empty at a fixed step. */
  stage?: string
  /** The learning proposals that wait for the owner at this done item. 0 for none. */
  open_proposals?: number
}

export interface NewWorkItem {
  repository_id: string
  title: string
  /** The idea, or with ready_slice the finished plan. An idea may be empty. */
  body: string
  priority: number | null
  /** True skips the plan step: the body is a finished plan and the paths count. */
  ready_slice: boolean
  /** Of a ready slice: the Conventional Commits type, required. An idea gets it from its plan. */
  commit_type: string
  /** Of a ready slice: the slug of the branch name. Empty lets the server derive it from the title. */
  branch: string
  planned_paths: string[]
  generated_paths: string[]
  limits: Limits
  /** Up to two other repositories of the workspace that the plan session reads. Only for an idea. */
  plan_references?: SliceReference[]
}

/** One planned pull request. */
export interface Slice {
  key: string
  /** The Conventional Commits type: feat, fix, docs, refactor, test, chore, ci, build, perf or style. */
  type: string
  /** The slug of the branch name. The branch is `type/branch`. */
  branch: string
  title: string
  /** One or two sentences for the owner, in the language of the owner. Never sent to GitHub. */
  summary?: string
  description: string
  acceptance: string[]
  depends_on: string[]
  estimated_lines: number
  planned_paths: string[]
  generated_paths: string[]
  /** Skills the implementer must follow: `global:<name>` or `repo:<name>`. Absent means none. */
  skills?: string[]
  /** Decision records the implementer must keep: `ADR-0003` or `global ADR-0002`. Absent means none. */
  decisions?: string[]
  /** Repositories of the workspace the implementer may read, at most two. Absent means none. */
  references?: SliceReference[]
  /** The development pipeline the slice runs by. Empty or absent means the default. */
  pipeline?: string
}

/** A repository a slice may read: `owner/name` and one line why. */
export interface SliceReference {
  repository: string
  why: string
}

/** A repository the plan session reads, and who chose it: the owner or the pick from earlier work. */
export interface PlanReference extends SliceReference {
  source: 'owner' | 'earlier'
}

/** A proposal for a new concept document of the repository. */
export interface ConceptChange {
  reason: string
  /** The full new concept document, Markdown. */
  text: string
}

export interface Plan {
  /** The plan as Markdown. */
  plan: string
  slices: Slice[]
  concept_change?: ConceptChange
  /** Records the plan session proposes. The owner decides on each one at the gate. */
  adrs?: ADRProposal[]
  /** Global skills the plan session proposes. The owner decides on each one at the gate. */
  global_skills?: SkillProposal[]
}

export type ConceptState = 'none' | 'proposed' | 'accepted' | 'rejected'

/** One round of the plan of a work item. */
export interface PlanInfo extends Plan {
  round: number
  /** proposed, approved or rejected. */
  state: string
  summary: string
  base_sha: string
  edited: boolean
  comment: string
  created_at: string
  decided_at: string | null
  concept_state: ConceptState | string
  /** True while the concept of the repository is not the one the plan session read. */
  concept_stale: boolean
  /** One state per proposal of adrs, in the same order. */
  adr_states?: ADRState[] | null
  /** One state per proposal of global_skills, in the same order. */
  skill_states?: ADRState[] | null
  /** True while the settings of the repository keep records out of it: an accepted record goes to the configuration repository. */
  records_in_config?: boolean
  /** The development pipelines a slice may run by. Empty when the state defines at most one. */
  pipelines?: PipelineChoice[] | null
  /** The own steps of the refinement pipeline for this round, in order. Empty without own steps. */
  checks?: PlanCheck[] | null
  /** The id of the own step whose findings sent this round back. Empty when the owner did. */
  sent_back_by?: string
}

export type PlanCheckState = 'pending' | 'running' | 'done' | 'failed' | 'skipped'

/** One own step of the refinement pipeline, for one round of the plan. All text is plain text. */
export interface PlanCheck {
  step_id: string
  state: PlanCheckState
  /** True when findings of the step send the plan back. */
  blocking: boolean
  /** approve or rework, set by a blocking step that is done. */
  verdict: string
  summary: string
  findings: string[]
  error: string
  run_id: string
}

export interface PlanApproval {
  round: number
  /** The plan as the owner edited it. Absent means the plan as proposed. */
  plan?: Plan | null
  /** Required when the plan proposes a concept change. */
  concept?: 'accept' | 'reject' | ''
  /** The concept as the owner edited it. Empty means the proposed text. */
  concept_text?: string
  /** One choice per proposal of the plan, in order. Required when the plan proposes records. */
  adrs?: ADRChoice[]
  /** One choice per global skill proposal of the plan, in order. Required when the plan proposes skills. */
  skills?: SkillChoice[]
}

export interface PlanRejection {
  round: number
  comment: string
}

export interface WorkItemRef {
  id: string
  title: string
  phase: string
}

export interface RunResult {
  summary?: string
  verdict?: string
  findings?: string[]
  question?: string
  plan?: Plan
}

export interface Run {
  id: string
  work_item_id: string
  step: string
  /** The id of the pipeline step the run belongs to. Empty for a run from before the pipelines. */
  step_id?: string
  device_id: string
  device_name: string
  session_id: string
  /** What the server asked for. Empty for a run from before the step settings. */
  model: string
  effort: string
  /** The model id the session stream reported. Empty before the first message. */
  model_used: string
  /** The commit of the active configuration state when the run started. Empty when none was active. */
  config_commit: string
  /** running, succeeded, failed, lost, over_budget or cancelled. */
  status: string
  started_at: string
  finished_at: string | null
  usage: Usage
  context_tokens: number
  result: RunResult
  error: string
}

export type CardReason =
  | 'question'
  | 'budget'
  | 'attempts'
  | 'rework_cap'
  | 'unavailable'
  | 'plan_gate'
  | 'commit_signature'
  | 'commit_subject'
  | 'branch_ready'
  | 'concept_stale'
  | 'pipeline_stale'
  | 'learning_proposals'

/** One answer a card offers. The key is set on options of the server, empty on options of a session. */
export interface CardOption {
  key?: string
  label: string
}

export interface Card {
  id: string
  work_item_id: string
  work_item_title: string
  repository_name: string
  reason: CardReason | string
  question: string
  /** The question as a message, for a card the server wrote. The question is the fallback. */
  msg?: Msg | null
  /** The answers the card offers, empty for a free text card. */
  options?: CardOption[] | null
  /** 1-based index of the recommended option, 0 for none. */
  recommend?: number
  answer: string | null
  opened_at: string
  answered_at: string | null
  withdrawn_at: string | null
  /** Set on an open signature card whose key GitHub does not know and a profile owns. */
  register_key?: CardKey | null
  /** Set on an open branch_ready card: the page at GitHub that compares the branch with the default branch. */
  compare_url?: string
}

export interface Answer {
  answer: string
}

/** routine: a fixed option. decision: the owner wrote or changed something. */
export type DecisionKind = 'routine' | 'decision'

export interface Decision {
  id: string
  repository_name: string
  repository_id: string
  work_item_id: string
  /** True when the work item was deleted. */
  work_item_deleted?: boolean
  kind: DecisionKind | string
  question: string
  /** The question as a message, for a card the server wrote. The question is the fallback. */
  msg?: Msg | null
  answer: string
  /** Why the card of the answer was opened. */
  card_reason: CardReason | string
  /** The work item that adds the record the decision was promoted to. Absent when it was not. */
  record_work_item_id?: string
  decided_at: string
}

export type RecordStatus = 'proposed' | 'accepted' | 'superseded' | 'rejected' | 'deprecated'
export type RecordScope = 'repository' | 'global'

/** The text of a record. The plan proposes it and the owner writes it. Records are English. */
export interface ADRProposal {
  title: string
  context: string
  decision: string
  consequences: string
  /** The key of the slice whose pull request adds the file. Empty means the first slice. */
  slice?: string
  /** True for a record that holds for every repository. It goes to decisions/ of the configuration repository. */
  global?: boolean
}

/** A global skill that a plan proposes for skills/ of the configuration repository. */
export interface SkillProposal {
  name: string
  description: string
  /** The full SKILL.md. */
  text: string
}

export interface SkillChoice {
  decision: 'accept' | 'reject'
  /** The skill as the owner edited it. Only read on accept. Only the text can change. */
  proposal?: SkillProposal
}

/** A decision record file as the index read it. The file is the truth, this is a cache of it. */
export interface DecisionRecord {
  id: string
  scope: RecordScope | string
  /** Empty for a global record. */
  repository_id: string
  /** The repository of the file. For a global record it is the configuration repository. */
  repository_name: string
  number: number
  title: string
  /** Empty when the file does not parse. */
  status: RecordStatus | ''
  superseded_by: number
  superseded_by_id?: string
  date: string
  /** The first line of the decision. */
  summary: string
  /** The Markdown after the front matter. Only the detail has it. */
  body?: string
  path: string
  source_url: string
  /** The commit the file was read at. */
  version: string
  /** Why the file does not parse. Text from a repository: render it as text only. */
  problem: string
  /** True when another file has the same number. */
  duplicate: boolean
  /** True for a record the configuration repository keeps for a repository of other people. */
  from_config?: boolean
}

/** The body of POST /decision-records. It creates a work item that adds the file. */
export interface NewDecisionRecord {
  title: string
  context: string
  decision: string
  consequences: string
  /** Empty with scope global. */
  repository_id?: string
  /** global for a record of the configuration repository. */
  scope?: 'global' | ''
  /** The number of an accepted record of the same scope that the new one replaces. */
  supersedes?: number
  /** A decision to promote. */
  decision_id?: string
}

export interface DecisionRecordCreated {
  work_item_id: string
}

/** The state of one record proposal of a plan. */
export interface ADRState {
  state: 'proposed' | 'accepted' | 'rejected' | 'discarded' | string
}

export interface ADRChoice {
  decision: 'accept' | 'reject'
  /** The proposal as the owner edited it. Only read on accept. */
  proposal?: ADRProposal
}

export interface AuditEntry {
  at: string
  event: string
  sha: string
  reason: string
  /** The reason as a message. The reason is the fallback for rows without one. */
  msg?: Msg | null
}

// Go encodes a nil slice as null, so the list fields may be null.
export interface WorkItemDetail extends WorkItem {
  body: string
  /** The summary of the slice for the owner. Absent for an item without one. */
  summary?: string
  planned_paths: string[] | null
  generated_paths: string[] | null
  /** The skills the plan named for this slice, `global:<name>` or `repo:<name>`. */
  skills: string[] | null
  /** The reference repositories the plan named for this slice. */
  references?: SliceReference[] | null
  /** The repositories the plan session of an idea reads, named by the owner or picked from earlier work. */
  plan_references?: PlanReference[] | null
  /** True while the owner may still change the references of the plan: no session started. */
  plan_references_editable?: boolean
  feedback: string
  limits: Limits
  /** The steps of the pipeline the item runs by, in order. Empty until it has one. */
  pipeline_steps?: PipelineStep[] | null
  /** The own steps of the refinement pipeline the item plans by, in order. Empty when it has none. */
  refinement_steps?: PipelineStep[] | null
  pipeline_description?: string
  runs: Run[] | null
  cards: Card[] | null
  audit: AuditEntry[] | null
  /** The latest round of the plan. Null until a plan step gave one. */
  plan: PlanInfo | null
  /** The slices of a parent. */
  children: WorkItem[] | null
  /** Set on a slice. */
  parent: WorkItemRef | null
  /** The slices this item waits for, merged or not. */
  depends_on: WorkItemRef[] | null
  /** Similar finished work of the workspace that a plan of this item sees. Texts are data. */
  earlier_work?: EarlierWork[] | null
  /** The learnings step of a finished work item. Null for an item that never reached done and for a slice. */
  learning?: LearningInfo | null
  /** Where the work came from, when it was made from an intake item. */
  intake?: IntakeOrigin | null
}

export type IntakeKind = 'api' | 'github_issues'
export type IntakeMode = 'inbox' | 'auto'
export type IntakeSourceState = 'active' | 'paused'
export type IntakeItemState = 'new' | 'accepted' | 'rejected' | 'superseded'

export interface IntakeGitHubSettings {
  /** The label that marks the issues to take. It has no default. */
  label: string
  /** Ids of registered repositories. Empty means all of them. */
  repositories: string[]
  /** Also take issues of other accounts than the owner. */
  other_authors: boolean
}

/** A source of incoming work. The key is never in it, only its hint. */
export interface IntakeSource {
  id: string
  kind: IntakeKind
  name: string
  /** The fixed repository of an api source. Empty for github_issues. */
  repository_id: string
  repository_name: string
  mode: IntakeMode
  state: IntakeSourceState
  github?: IntakeGitHubSettings | null
  has_key: boolean
  /** The last four characters of the key. */
  key_hint: string
  key_created_at: string | null
  /** How many items wait for the owner. */
  new_items: number
  created_at: string
  /** Repositories of a github_issues source whose webhook was made before the event issues existed. */
  hooks_without_issues: string[] | null
  /** What the polls left out: a running count with the last reason, its time and the link of the last issue. */
  skipped: IntakeSkipped
}

export interface IntakeSkipped {
  count: number
  /** Why the last issue was left out. It holds no text of the issue. */
  reason: string
  at: string | null
  /** The address of the last skipped issue. Empty when unknown. */
  link: string
}

export interface NewIntakeSource {
  kind: IntakeKind
  name: string
  repository_id?: string
  mode: IntakeMode
  github?: IntakeGitHubSettings
}

export interface IntakeSourcePatch {
  name?: string
  repository_id?: string
  mode?: IntakeMode
  state?: IntakeSourceState
  github?: IntakeGitHubSettings
}

/** A new source. key is set for an api source, this once. */
export interface IntakeSourceCreated extends IntakeSource {
  key?: string
}

export interface IntakeKey {
  source: IntakeSource
  key: string
}

/** Incoming work. The title and the body are data of the outside system: show them as text. */
export interface IntakeItem {
  id: string
  source_id: string
  source_name: string
  source_kind: IntakeKind
  repository_id: string
  repository_name: string
  external_id: string
  title: string
  body: string
  /** True when the list cut the body. The detail has all of it. */
  body_truncated: boolean
  link: string
  state: IntakeItemState
  work_item_id: string
  received_at: string
  decided_at: string | null
  ignored_updates: number
  /** Counts the changes of the title and the text. An accept names the version the owner saw. */
  version: number
}

export interface IntakeAccepted {
  item: IntakeItem
  work_item: WorkItem
}

export interface IntakeSummary {
  new: number
}

export interface IntakeOrigin {
  source_name: string
  source_kind: IntakeKind
  external_id: string
  /** The link back to the item in the outside system. May be empty. */
  link: string
}

export type LearningState = 'skipped' | 'pending' | 'running' | 'nothing' | 'proposed' | 'done' | 'failed'

/**
 * The learnings step of a finished work item. The proposals have the form of the global
 * proposals of a plan, so the same parts show them.
 */
export interface LearningInfo {
  state: LearningState
  /** The cause of a skip (switch_off, no_config_repo, config_repo or no_pull_request) or the error of a failure. */
  reason: string
  summary: string
  adrs: ADRProposal[] | null
  adr_states: ADRState[] | null
  global_skills: SkillProposal[] | null
  skill_states: ADRState[] | null
  created_at: string
  updated_at: string
  decided_at: string | null
}

/** The body of POST /work-items/{id}/learnings/decide: one choice per proposal, in order. */
export interface LearningDecision {
  adrs?: ADRChoice[]
  skills?: SkillChoice[]
}

/** One finished work item that resembles another one. */
export interface EarlierWork {
  id: string
  title: string
  summary: string
  repository_name: string
  pr_number: number
  pr_url: string
}

export interface PauseRequest {
  paused: boolean
}

export interface Inventory {
  /** The runner protocol version of the runner. Zero when it sent none. */
  protocol?: number
  os: string
  arch: string
  cpu_cores: number
  runner_version: string
  claude_version: string
  git_version: string
  mise_version: string
  /** The result of `argus-runner doctor`, in display order. An older runner sends none. */
  checks?: Check[] | null
  /** The public key the runner signs commits with, as one OpenSSH line. Empty when none. */
  signing_key?: string
  /** Every public key the device can sign with. An older runner sends only signing_key. */
  signing_keys?: string[] | null
}

/** A signing key a device offers, with the profiles that use it. */
export interface DeviceKey {
  key: string
  fingerprint: string
  /** The labels of the identity profiles that name the key. */
  profiles: string[]
}

export interface Check {
  /** git, claude, claude_login, knowledge, sandbox, signing, mise, container_runtime, or a newer id. */
  id: string
  required: boolean
  ok: boolean
  version?: string
  /** One English sentence on what is wrong. Empty when ok. */
  detail?: string
}

/** How the runner protocol of a device relates to the server. A device that does not fit gets no work. */
export interface DeviceProtocol {
  state: 'ok' | 'runner_too_old' | 'server_too_old'
  /** What the device reported, zero for none. */
  runner: number
  min_runner: number
  server: number
  /** Empty when the server does not know its release. */
  server_version: string
}

export interface Device {
  id: string
  name: string
  slots: number
  busy: number
  online: boolean
  revoked: boolean
  /** When the device was revoked. Null for a device revoked before the server kept the date. */
  revoked_at?: string | null
  last_seen_at: string | null
  inventory: Inventory
  /** The signing keys the device offers. */
  keys?: DeviceKey[]
  protocol: DeviceProtocol
  created_at: string
  rate_limits: RateLimit[]
}

export interface DevicePatch {
  slots?: number | null
  /** 1 to 64 characters, unique in the workspace. A taken name answers 409. */
  name?: string | null
}

export interface EnrolmentToken {
  token: string
  expires_at: string
  command: string
}

export interface UsageBucket {
  key: string
  label: string
  runs: number
  usage: Usage
  /** Set in the work item list for an item the owner deleted. Its usage still counts. */
  deleted?: boolean
  /** Set in the list by pipeline and step for a step id. Empty for the plan step. */
  pipeline?: string
  /** Set in the list by pipeline and step. Absent for a run without a step id. */
  step_id?: string
}

export interface UsageReport {
  days: UsageBucket[] | null
  by_repository: UsageBucket[] | null
  by_step: UsageBucket[] | null
  /** Key "type:<step>" with the step type as label for a run without a step id. */
  by_pipeline_step?: UsageBucket[] | null
  by_model: UsageBucket[] | null
  by_work_item: UsageBucket[] | null
  recent_runs: Run[] | null
}

export interface PushKey {
  public_key: string
}

export interface PushSubscriptionBody {
  endpoint: string
  keys: {
    p256dh: string
    auth: string
  }
}

export interface PushMessage {
  title: string
  body: string
  url: string
}

// The configuration repository and its versions. They mirror internal/api/config.go.

export interface ConfigRef {
  name: string
  /** "tag" or "head". */
  kind: string
}

export interface ConfigProblem {
  path?: string
  line?: number
  message: string
  warning?: boolean
}

export interface ConfigState {
  id: string
  commit_sha: string
  refs: ConfigRef[]
  ref_name: string
  /** True when no tag names the commit: only the head of the default branch, or no ref at all. */
  untagged: boolean
  fetched_at: string
  /** False for a state with an error in a file. It can never be activated. */
  valid: boolean
  problems: ConfigProblem[]
  description: string
  skill_count: number
  has_instructions: boolean
  hook_count: number
}

export interface ConfigActivation {
  id: string
  kind: 'activate' | 'rollback'
  commit_sha: string
  ref_name: string
  from_commit_sha: string
  at: string
  user_id: string
  loosening_count: number
}

export interface ConfigOverview {
  /** "owner/repo", empty when none is named. */
  repository: string
  active: ConfigState | null
  previous: ConfigState | null
  candidates: ConfigState[]
  checked_at: string | null
  check_error: string
  /** "unreachable", "token" or "failed". Empty after a good check. */
  check_error_kind: '' | 'unreachable' | 'token' | 'failed'
  history: ConfigActivation[]
  /** True when the repository has more than 100 tags. Argus reads the first 100 that GitHub lists. */
  tags_truncated: boolean
  /** True while a check runs. */
  syncing: boolean
}

export interface ConfigSkill {
  name: string
  /** The lower case owner/name of the repository the skill belongs to. Empty for a global skill. */
  repository: string
  description: string
  tags: string[]
  paths: string[]
  ci_job: string
  file_count: number
  bytes: number
}

export interface ConfigFile {
  path: string
  size: number
  binary: boolean
}

export interface ConfigStateDetail extends ConfigState {
  skills: ConfigSkill[]
  files: ConfigFile[]
}

export interface FileDiff {
  path: string
  status: 'added' | 'removed' | 'changed'
  old: string
  new: string
  /** True when a side has content that is not shown: a binary file, or one above the cap. */
  omitted: boolean
  binary: boolean
}

export interface LooseItem {
  /** network-allow-added, network-deny-removed, permission-allow-added, permission-deny-removed,
   * write-allow-added, write-deny-removed, read-deny-removed, hook-added, hook-removed,
   * hook-file-added, hook-file-removed or hook-file-changed. */
  kind: string
  value: string
}

/** One change of a pipeline that can weaken a gate. old and new are plain text. An empty model or
 * effort means the setting of the workspace. */
export interface GateChange {
  /** review, own-steps or pipelines. */
  group: string
  /** review-instructions-added, review-instructions-changed, review-instructions-removed,
   * review-model-changed, review-effort-changed, rework-instructions-added,
   * rework-instructions-changed, rework-instructions-removed, own-step-removed, own-step-notes-only,
   * own-step-brief-changed, own-step-writes, pipeline-added, pipeline-removed or
   * default-pipeline-changed. */
  kind: string
  pipeline: string
  step?: string
  old: string
  new: string
}

export interface ConfigDiff {
  /** The commit of the active state the diff is against, empty on a first activation. */
  against: string
  files: FileDiff[]
  loosening: LooseItem[]
  /** What the owner sends back to confirm exactly this list. Empty when the list is. */
  loosening_token: string
  /** The pipeline changes that can weaken a gate, apart from the file diff. */
  gates: GateChange[]
  /** One token per group in gates. The owner sends back the token of every group. */
  gate_tokens: Record<string, string>
}

/** One step of a pipeline. Model and effort are the values that apply. All text is plain text. */
export interface PipelineStep {
  id: string
  /** plan, implement, precheck, review, rework, merge or session. */
  kind: string
  provider?: string
  model?: string
  effort?: string
  instructions?: string
  brief?: string
  /** read or write, on an own step. */
  access?: string
  /** blocking or notes, on an own step. */
  result?: string
}

/** A pipeline of the active configuration state, or a built-in one. */
export interface Pipeline {
  name: string
  /** refinement or development. */
  kind: string
  description: string
  built_in: boolean
  path?: string
  steps: PipelineStep[]
}

export interface PipelineList {
  pipelines: Pipeline[]
  /** True when the list shows the built-in pipelines. */
  built_in: boolean
  /** owner/name of the configuration repository, empty when none is set. */
  config_repository: string
  /** The commit of the active state, empty when none is active. */
  commit: string
}

/** A development pipeline a plan may choose for a slice. */
export interface PipelineChoice {
  name: string
  description: string
  /** True for the pipeline a slice without a choice runs by. */
  default: boolean
}

export interface PipelineChangeCreated {
  work_item_id: string
}

/** What the editor starts from. */
export interface PipelineSource {
  /** The definition as the active file holds it, or the built-in pipeline. */
  pipeline: Pipeline
  /** The file of the active version, or the newer one on the default branch. Empty for a built-in pipeline. */
  text: string
  /** The version of the file the editor started from. A save sends it back. Empty without a file. */
  base: string
  /** True when the text is a version on the default branch that is not active yet. */
  newer_than_active: boolean
  commit: string
  config_repository: string
  /** The open work item that changes this file. Empty when there is none. */
  open_work_item_id: string
}

/** The structured definition from the editor. */
export interface PipelineEdit {
  name: string
  kind: string
  description: string
  steps: PipelineStep[]
  base: string
}

/** A problem of a definition. The field is a path such as "steps[1].model", empty for the whole definition. */
export interface PipelineProblem {
  field: string
  message: string
}

export interface PipelinePreview {
  text: string
  problems: PipelineProblem[] | null
}
