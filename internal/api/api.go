// Package api holds the wire types of Argus: the owner API the web app calls and the
// runner protocol. It is the contract between server, runner and web app.
//
// All bodies are JSON with snake_case fields. Times are RFC 3339 in UTC.
// An error response has a 4xx or 5xx status and the body {"error": "<text>"}.
//
// # Owner API, session cookie, prefix /api/v1
//
// Every request that is not GET or HEAD must carry the header "X-Argus-CSRF: 1".
// Without a valid session every route answers 401.
//
//	GET    /api/v1/me                          -> Me
//	GET    /api/v1/profile                     -> Profile
//	PUT    /api/v1/profile                     ProfileUpdate -> Profile (400 for a name or email that fails the rules of a commit identity)
//	PUT    /api/v1/profile/token               TokenUpload -> Profile (422 when GitHub rejects the token, nothing is stored then; 502 when GitHub fails)
//	DELETE /api/v1/profile/token               -> Profile (409 for a user who signed in with GitHub: the token comes from the login)
//	GET    /api/v1/profile/emails              -> ProfileEmails (409 unless the user signed in with GitHub, 502 when GitHub fails)
//	POST   /api/v1/profile/identities          IdentityProfileInput -> Profile (400 for a bad label, name, email or key, 409 for a label in use)
//	PUT    /api/v1/profile/identities/{id}     IdentityProfileInput -> Profile
//	DELETE /api/v1/profile/identities/{id}     -> Profile (409 for the default profile, repositories of the profile fall back to the default)
//	POST   /api/v1/profile/identities/{id}/default  -> Profile
//	GET    /api/v1/signing-keys                -> SigningKeyStatuses (looks at GitHub for a user who signed in with GitHub)
//	POST   /api/v1/signing-keys                SigningKeyRegistration -> SigningKeyStatus (409 without GitHub sign-in or scope, 422 with the reason when GitHub refuses the key)
//	GET    /api/v1/settings                   -> Settings
//	PUT    /api/v1/settings                    Settings -> Settings
//	PUT    /api/v1/settings/owner-locale       OwnerLocale -> OwnerLocale (400 for a tag that is no language and region)
//	PUT    /api/v1/settings/learnings          LearningSettings -> LearningSettings (the switch "Propose learnings after a merge")
//	GET    /api/v1/settings/steps              -> StepSettings
//	PUT    /api/v1/settings/steps              StepSettings -> StepSettings (400 for an unknown step, a bad model or a bad effort, nothing is stored then)
//	GET    /api/v1/repositories                -> []Repository
//	POST   /api/v1/repositories                NewRepository -> Repository (409 with the message key err.setupIncomplete while the profile lacks the name, the email or the token)
//	GET    /api/v1/github/repositories         -> GitHubRepositories (?refresh=1 skips the cache of one minute, 502 when GitHub fails)
//	PATCH  /api/v1/repositories/{id}           RepositoryPatch -> Repository (400 with err.forkInvalid, err.forkNotFound, err.forkNotAFork, err.forkWrongParent or err.forkNoPush for a bad fork, 409 while a work item of the repository holds a branch and the fork changes)
//	DELETE /api/v1/repositories/{id}           -> 204 (409 while a work item is not done or cancelled)
//	POST   /api/v1/repositories/{id}/webhook   -> Repository. Creates the webhook at GitHub (409 with err.webhookOff while ARGUS_WEBHOOK_URL is empty). A GitHub login without the scope answers webhook.state "needs_scope" and changes nothing.
//	DELETE /api/v1/repositories/{id}/webhook   -> Repository. Removes the webhook at GitHub (?force=1 drops only the row when GitHub refuses)
//	GET    /api/v1/repositories/{id}/concept   -> Concept (read-only: the text of docs/concept.md from the index of the repository)
//	POST   /api/v1/repositories/{id}/concept/generate  -> WorkItem (409 with err.conceptExists when the file exists or such a work item is open)
//	GET    /api/v1/work-items?state=open|all   -> []WorkItem   (default open, newest first, all is capped at 200)
//	POST   /api/v1/work-items                  NewWorkItem -> WorkItem (409 with err.setupIncomplete as above)
//	GET    /api/v1/work-items/{id}             -> WorkItemDetail
//	POST   /api/v1/work-items/{id}/pause       PauseRequest -> WorkItem
//	POST   /api/v1/work-items/{id}/cancel      -> WorkItem   (also cancels the open slices)
//	POST   /api/v1/work-items/{id}/plan/approve  PlanApproval -> WorkItem
//	POST   /api/v1/work-items/{id}/plan/reject   PlanRejection -> WorkItem
//	POST   /api/v1/work-items/{id}/learnings/decide  LearningDecision -> WorkItem (409 while no proposals wait or without a configuration repository)
//	GET    /api/v1/intake/sources              -> []IntakeSource
//	POST   /api/v1/intake/sources              NewIntakeSource -> IntakeSourceCreated (the key of an api source is in the answer once; 400 for a bad name, mode, repository or label, 409 for a name in use)
//	PATCH  /api/v1/intake/sources/{id}         IntakeSourcePatch -> IntakeSource
//	DELETE /api/v1/intake/sources/{id}         -> 204 (the items of the source go, work items made from them stay)
//	POST   /api/v1/intake/sources/{id}/key     -> IntakeKey (a new key for an api source, the old one stops working, the key is shown once)
//	DELETE /api/v1/intake/sources/{id}/key     -> IntakeSource (revokes the key)
//	GET    /api/v1/intake/items?state=new|all  -> []IntakeItem (default new, oldest first, all is capped at 200, bodies are cut to 600 characters)
//	GET    /api/v1/intake/items/{id}           -> IntakeItem (with the whole body)
//	POST   /api/v1/intake/items/{id}/accept    IntakeAccept -> IntakeAccepted (409 when the item is decided, changed since the owner saw its version, or while the setup is incomplete)
//	POST   /api/v1/intake/items/{id}/reject    -> IntakeItem (409 when the item is decided)
//	GET    /api/v1/intake/summary              -> IntakeSummary
//	GET    /api/v1/cards?state=open|all        -> []Card       (default open, oldest first)
//	POST   /api/v1/cards/{id}/answer           Answer -> Card
//	GET    /api/v1/decisions?kind=&q=&repo=    -> []Decision   (newest first, capped at 100; kind is decision (default), routine or all)
//	GET    /api/v1/decision-records?scope=&repo=&status=&q= -> []DecisionRecord (read-only cache of the record files, capped at 200; scope is repository or global)
//	GET    /api/v1/decision-records/{id}       -> DecisionRecord (with its body)
//	POST   /api/v1/decision-records            NewDecisionRecord -> DecisionRecordCreated (a work item that adds the file; also promotes a decision and replaces an accepted record)
//	GET    /api/v1/devices                     -> []Device
//	PATCH  /api/v1/devices/{id}                DevicePatch -> Device
//	POST   /api/v1/devices/{id}/revoke         -> Device
//	POST   /api/v1/enrolment-tokens            -> EnrolmentToken
//	GET    /api/v1/usage?days=<n>              -> UsageReport  (default 14, at most 90)
//	GET    /api/v1/push/key                    -> PushKey
//	POST   /api/v1/push/subscriptions          PushSubscription -> 204
//	DELETE /api/v1/push/subscriptions          PushSubscription -> 204 (only endpoint is read)
//
// # Login, no prefix
//
//	GET  /api/v1/config  -> PublicConfig, public: no session
//	POST /api/v1/intake/{source}/items  IntakeIncoming -> IntakeReceipt, no session: the key of the source in the header "Authorization: Bearer <key>" (201 for a new item, 200 for a known one, 400, 401, 404, 409 for a paused source, 413, 429)
//	GET  /auth/config    -> AuthConfig, public
//	GET  /auth/login     redirects to the OIDC provider, then back to /auth/callback, then to /. Only with OIDC.
//	GET  /auth/github/login      redirects to GitHub, then back to /auth/github/callback, then to a local path (?next=, default /). Only with Sign in with GitHub.
//	POST /auth/token     TokenLogin -> 204, sets the session cookie. Only for the owner token login, which is off while OIDC or Sign in with GitHub is configured.
//	POST /auth/logout    -> 204
//
// # Runner protocol, prefix /runner/v1
//
// Every request except enrol is signed with the device key, see Sign.
//
//	POST /runner/v1/enrol                  EnrolRequest -> EnrolResponse
//	POST /runner/v1/poll                   PollRequest -> PollResponse
//	POST /runner/v1/runs/{id}/heartbeat    HeartbeatRequest -> HeartbeatResponse
//	POST /runner/v1/runs/{id}/token        -> GitToken
//	POST /runner/v1/runs/{id}/finish       FinishRequest -> 204
//	POST /runner/v1/knowledge              KnowledgeRequest -> the exact bytes of the bundle (application/octet-stream, at most 4 MiB; 404 for a hash that is no state of the workspace of the device)
//	GET  /runner/v1/version                -> ServerVersion (unsigned, version numbers only)
//
// The runner states its protocol version in Inventory.Protocol, in the enrol and poll bodies.
// A poll of a runner whose protocol does not fit answers 426 with ProtocolRefusal and hands
// out no job. See ProtocolVersion.
//
// A heartbeat or finish for a run that is no longer running answers 409. The runner then
// stops the session and drops the job.
//
// # Agent CLI
//
// Inside a session the agent talks to Argus with the command `argus`, which the runner puts
// on the PATH. It needs no network. It writes into the directory named by ARGUS_OUT, which
// the runner reads when the session ends.
//
//	argus ask "<question>" [--option "<label>"]... [--recommend <n>]
//	    Stores a question for the owner. The agent must stop working after it. The options
//	    (2 to 6) become one button each, checked with CleanOptions.
//	argus report --summary "<text>" [--verdict approve|rework] [--finding "<text>"]... [--plan <file>]
//	    Stores the result of the step. A review step must give a verdict. A plan step must
//	    give a plan file, which the command checks with Plan.Validate.
//
// The brief the server writes into Job.Prompt explains these commands to the agent.
package api

import (
	"time"

	"github.com/ostendorf-cloud/argus/internal/core"
)

// ---- owner API ----------------------------------------------------------------------

// Me is the logged in user and the state of the account. The web app reads it after the login
// and decides from it whether to show the setup flow or the notice for a broken token.
type Me struct {
	Subject string `json:"subject"`
	Name    string `json:"name"`
	// Kind is the way the user signed in: "github", "oidc" or "owner".
	Kind string `json:"kind"`
	// AccountState is the state of the workspace of the user: "active", "reauth" or "suspended".
	// With "reauth" GitHub rejects the stored token. A GitHub user signs in again, the others
	// store a new token in the profile.
	AccountState string `json:"account_state"`
	// SetupComplete is false while the profile lacks the author name, the email or the token.
	// The server then refuses to create repositories and work items.
	SetupComplete bool `json:"setup_complete"`
}

// Profile is the profile of the user: the identity profiles and the GitHub token.
type Profile struct {
	// GitName, GitEmail and Confirmed are those of the default profile.
	GitName  string `json:"git_name"`
	GitEmail string `json:"git_email"`
	// Confirmed is true once the user saved the identity. A GitHub user gets name and email from
	// the account and confirms the email once.
	Confirmed bool `json:"confirmed"`
	// Profiles lists every identity profile, the default first.
	Profiles []IdentityProfile `json:"profiles"`
	// Token says what is known about the stored token. It is null without one. The token
	// itself never leaves the server.
	Token *GitHubToken `json:"token"`
}

// ProfileUpdate is the body of PUT /profile. Both fields are checked like the identity of a
// commit. The name is free text for every login way. For a user who signed in with GitHub an
// empty GitName keeps the stored name, and GitEmail must be a verified address of the account.
type ProfileUpdate struct {
	GitName  string `json:"git_name"`
	GitEmail string `json:"git_email"`
}

// IdentityProfile is one identity the commits of a repository can carry: author, committer,
// sign-off and signing key.
type IdentityProfile struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	GitName  string `json:"git_name"`
	GitEmail string `json:"git_email"`
	// SigningKey is the public key line without comment. Empty means the own key of the device
	// that runs the job.
	SigningKey string `json:"signing_key"`
	// Fingerprint is the SHA256 fingerprint of SigningKey, empty without a key.
	Fingerprint string `json:"fingerprint"`
	Default     bool   `json:"default"`
	Confirmed   bool   `json:"confirmed"`
	// Repositories is the number of repositories that use the profile.
	Repositories int `json:"repositories"`
}

// IdentityProfileInput is the body of POST /profile/identities and PUT /profile/identities/{id}.
// The label is 1 to 64 characters. Name and email follow the rules of a commit identity. For a
// user who signed in with GitHub the email must be a verified address of the account at the time
// of saving. SigningKey is optional, one public key line.
type IdentityProfileInput struct {
	Label      string `json:"label"`
	GitName    string `json:"git_name"`
	GitEmail   string `json:"git_email"`
	SigningKey string `json:"signing_key"`
}

// Registration states of a signing key in the GitHub account of the user.
const (
	// KeyRegistered means the account lists the key as a signing key.
	KeyRegistered = "registered"
	// KeyNotRegistered means the account does not list the key.
	KeyNotRegistered = "not_registered"
	// KeyUnavailable means Argus cannot look: the user did not sign in with GitHub, or the
	// sign-in did not grant the scope for signing keys. The user registers the key by hand.
	KeyUnavailable = "unavailable"
	// KeyUnknown means GitHub did not answer.
	KeyUnknown = "unknown"
)

// SigningKeyStatus is the registration state of one key.
type SigningKeyStatus struct {
	Key         string `json:"key"`
	Fingerprint string `json:"fingerprint"`
	State       string `json:"state"`
	// CanRegister is true when the user can confirm the registration: the key is not in the
	// account and the sign-in granted the scope to add it.
	CanRegister bool `json:"can_register"`
}

// SigningKeyStatuses is the answer of GET /signing-keys: the state of every key a profile names
// and every key an active device offers.
type SigningKeyStatuses struct {
	// Keys has one entry per distinct key.
	Keys []SigningKeyStatus `json:"keys"`
}

// SigningKeyRegistration is the body of POST /signing-keys. The user sends it after confirming
// on a button: nothing is added to the account without it. Exactly one of ProfileID and
// DeviceID names where the key comes from. The server adds a key only when that profile or
// device has it, and it names the key at GitHub after the profile label or the device name.
type SigningKeyRegistration struct {
	Key       string `json:"key"`
	ProfileID string `json:"profile_id"`
	DeviceID  string `json:"device_id"`
}

// ProfileEmails is the answer of GET /profile/emails: the verified addresses of the GitHub
// account of the user.
type ProfileEmails struct {
	Emails []ProfileEmail `json:"emails"`
}

// ProfileEmail is one verified address of a GitHub account.
type ProfileEmail struct {
	Email   string `json:"email"`
	Primary bool   `json:"primary"`
	// Noreply is true for the private address GitHub keeps for the account.
	Noreply bool `json:"noreply"`
}

// GitHubToken is what GitHub reported when the token was stored.
type GitHubToken struct {
	// Kind is "classic" or "fine_grained", or "oauth" for the token of Sign in with GitHub.
	Kind string `json:"kind"`
	// Login is the GitHub account the token acts for.
	Login string `json:"login"`
	// Scopes are the scopes of a classic token. A fine-grained token has none.
	Scopes []string `json:"scopes"`
	// Repositories is the number of repositories the token reaches. RepositoriesTruncated says
	// there are more than counted.
	Repositories          int       `json:"repositories"`
	RepositoriesTruncated bool      `json:"repositories_truncated"`
	VerifiedAt            time.Time `json:"verified_at"`
}

// TokenUpload is the body of PUT /profile/token.
type TokenUpload struct {
	Token string `json:"token"`
}

// PublicConfig is what the web app needs before anyone is logged in. It holds nothing
// secret. The web app image itself carries no configuration: one image serves every
// deployment, and the server is the one place that is configured.
type PublicConfig struct {
	// DefaultLocale is the locale of the web app when neither the path, the stored choice
	// nor the browser names a supported one. A BCP 47 tag such as "en-US". The server reads
	// it from ARGUS_DEFAULT_LOCALE, default "en-US".
	DefaultLocale string `json:"default_locale"`
	// Webhooks is true when ARGUS_WEBHOOK_URL is set: GitHub can reach the server, so a
	// repository can have a webhook. The web app hides the option otherwise.
	Webhooks bool `json:"webhooks"`
}

// AuthConfig tells the login page which ways to log in exist.
type AuthConfig struct {
	// GitHub is true when Sign in with GitHub is the way. At most one of the three is true.
	GitHub bool `json:"github"`
	OIDC   bool `json:"oidc"`
	Token  bool `json:"token"`
}

// TokenLogin is the body of POST /auth/token.
type TokenLogin struct {
	Token string `json:"token"`
}

// Settings are the switches of the workspace.
type Settings struct {
	GlobalPause bool `json:"global_pause"`
	// OwnerLocale is the language of the texts sessions write to the owner, such as the
	// summary of a plan or a question: a tag like "de-DE". A GET always names one, the
	// default locale of the server when the owner chose none. A PUT without it keeps the
	// stored value.
	OwnerLocale string `json:"owner_locale"`
	// OwnerLocaleSet is false while the owner never chose a language. OwnerLocale then holds
	// the default. The web app sets it once from its active locale after login.
	OwnerLocaleSet bool `json:"owner_locale_set"`
	// ProposeLearnings is the switch "Propose learnings after a merge". It has its own route.
	// What a PUT of the settings says about it is ignored.
	ProposeLearnings bool `json:"propose_learnings"`
	// PlanReadsEarlierWork is the switch "Let the plan read repositories of earlier work". It
	// has its own route. What a PUT of the settings says about it is ignored.
	PlanReadsEarlierWork bool `json:"plan_reads_earlier_work"`
}

// PlanReferenceSettings is the body of PUT /settings/plan-references and its answer.
type PlanReferenceSettings struct {
	// PlanReadsEarlierWork lets the server pick the repositories of the best earlier work as
	// references of a plan when the owner named none. It is on by default.
	PlanReadsEarlierWork bool `json:"plan_reads_earlier_work"`
}

// Sources of a plan reference.
const (
	// PlanReferenceOwner marks a reference the owner named.
	PlanReferenceOwner = "owner"
	// PlanReferenceEarlier marks a reference the server picked from the earlier work.
	PlanReferenceEarlier = "earlier"
)

// PlanReference is one repository the plan session of an idea reads. Why is one line.
type PlanReference struct {
	Repository string `json:"repository"`
	Why        string `json:"why"`
	// Source is PlanReferenceOwner or PlanReferenceEarlier.
	Source string `json:"source"`
}

// PlanReferenceUpdate is the body of PUT /work-items/{id}/plan-references. It replaces the
// references the owner named. It works until the first session of the item started.
type PlanReferenceUpdate struct {
	PlanReferences []SliceReference `json:"plan_references"`
}

// OwnerLocale is the body of PUT /settings/owner-locale and its answer.
type OwnerLocale struct {
	OwnerLocale string `json:"owner_locale"`
	// OnlyIfUnset makes the server write only when no language is stored yet. The answer then
	// holds the language that stands, which may differ from the one sent.
	OnlyIfUnset bool `json:"only_if_unset,omitempty"`
}

// StepSetting is the model and the reasoning effort of one step that runs a session.
type StepSetting struct {
	// Step is plan, implement, rework, review or learnings.
	Step string `json:"step"`
	// Model is an alias or a model id: 1 to 64 letters, digits, '-', '.', '_', '[' and ']', starting with a letter or digit.
	Model string `json:"model"`
	// Effort is low, medium, high, xhigh or max.
	Effort string `json:"effort"`
}

// StepSettings lists the settings per step. A GET lists every step in pipeline order. A PUT
// may list only the steps to change, each at most once.
type StepSettings struct {
	Steps []StepSetting `json:"steps"`
}

// GitIdentity is the author and committer of the commits Argus makes, and the name in
// their sign-off.
type GitIdentity struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Repository is a connected GitHub repository. Name is "owner/repo".
type Repository struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	DefaultBranch string    `json:"default_branch"`
	Paused        bool      `json:"paused"`
	CreatedAt     time.Time `json:"created_at"`
	// ProfileID is the identity profile the repository uses. It is always set: a repository
	// without a profile of its own shows the default profile.
	ProfileID string `json:"profile_id"`
	// ProfileLabel is the label of that profile.
	ProfileLabel string `json:"profile_label"`
	// Webhook is the state of the webhook of the repository. It is always set.
	Webhook Webhook `json:"webhook"`
	// Knowledge is what the index read from the agent files of the repository. It is always set.
	Knowledge RepoKnowledge `json:"knowledge"`
	// Policy holds the advanced settings. It is always set.
	Policy RepositoryPolicy `json:"policy"`
}

// RepositoryPolicy holds the advanced settings of a repository. The defaults are what Argus did
// before the settings existed. See docs/user/2.guides/7.foreign-repositories.md.
type RepositoryPolicy struct {
	// WriteAgentFiles off refuses "Prepare this repository" and the planned creation of AGENTS.md,
	// CLAUDE.md and the skills link.
	WriteAgentFiles bool `json:"write_agent_files"`
	// ChangeInstructionFiles off refuses a planned change to an AGENTS.md, a CLAUDE.md or a skills
	// link that exists.
	ChangeInstructionFiles bool `json:"change_instruction_files"`
	// WriteSkills off refuses a planned path below .agents/skills or .claude/skills.
	WriteSkills bool `json:"write_skills"`
	// WriteDecisions off: no decision record is proposed or made for the repository.
	// WriteConcept off: no concept change is proposed, applied or generated for it.
	WriteDecisions bool `json:"write_decisions"`
	WriteConcept   bool `json:"write_concept"`
	// UseRepositoryKnowledge off keeps the skills of the repository out of the briefs.
	UseRepositoryKnowledge bool `json:"use_repository_knowledge"`
	// ArgusMerges off means Argus never merges. It has an effect only in the mode ready: a
	// draft is never merged and without a pull request there is nothing to merge.
	ArgusMerges bool `json:"argus_merges"`
	// PullRequestMode is ready, draft or none.
	PullRequestMode string `json:"pull_request_mode"`
	// BranchDone is owner or upstream. It matters only in the mode none.
	BranchDone string `json:"branch_done"`
	// Fork is "owner/name" of the fork that receives the branches, or empty.
	Fork string `json:"fork"`
}

// RepositoryPolicyPatch changes the settings that are set. The server checks the result as a
// whole before it stores it.
type RepositoryPolicyPatch struct {
	WriteAgentFiles        *bool   `json:"write_agent_files"`
	ChangeInstructionFiles *bool   `json:"change_instruction_files"`
	WriteSkills            *bool   `json:"write_skills"`
	WriteDecisions         *bool   `json:"write_decisions"`
	WriteConcept           *bool   `json:"write_concept"`
	UseRepositoryKnowledge *bool   `json:"use_repository_knowledge"`
	ArgusMerges            *bool   `json:"argus_merges"`
	PullRequestMode        *string `json:"pull_request_mode"`
	BranchDone             *string `json:"branch_done"`
	Fork                   *string `json:"fork"`
}

// The states of Webhook.State.
const (
	WebhookOff          = "off"
	WebhookPending      = "pending"
	WebhookVerified     = "verified"
	WebhookFailed       = "failed"
	WebhookNeedsScope   = "needs_scope"
	WebhookNoDeliveries = "no_deliveries"
)

// Webhook is the state of the optional webhook of a repository. It never holds the URL or the
// secret.
type Webhook struct {
	// State is off (none asked for), pending (made, no signed delivery yet), verified (a signed
	// delivery came), failed (GitHub refused, see ReasonCode), needs_scope (the GitHub login
	// lacks the scope, a second authorization adds it) or no_deliveries (the hook delivered
	// nothing for a day while pull requests wait).
	State string `json:"state"`
	// ReasonCode is "permission" or "error" for a failed hook, else empty.
	ReasonCode string `json:"reason_code"`
	// Reason is the text GitHub gave for a failed hook.
	Reason string `json:"reason"`
	// TokenKind is the kind of the stored token: classic, fine_grained or oauth. The web app
	// names the permission the kind needs.
	TokenKind      string     `json:"token_kind"`
	VerifiedAt     *time.Time `json:"verified_at"`
	LastDeliveryAt *time.Time `json:"last_delivery_at"`
}

// NewRepository is the body of POST /repositories. DefaultBranch defaults to "main". ProfileID
// names the identity profile, empty means the default profile. Webhook asks for the webhook of
// the repository, see Webhook.
type NewRepository struct {
	Name          string `json:"name"`
	DefaultBranch string `json:"default_branch"`
	ProfileID     string `json:"profile_id"`
	Webhook       bool   `json:"webhook"`
}

// GitHubRepository is a repository the GitHub credentials of the server can reach.
// Added is true when it is connected in Argus already.
type GitHubRepository struct {
	Name          string `json:"name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	Archived      bool   `json:"archived"`
	Added         bool   `json:"added"`
}

// GitHubRepositories is the answer of GET /github/repositories. Truncated is true when
// GitHub offers more repositories than the list holds. Nothing is added by listing.
type GitHubRepositories struct {
	Repositories []GitHubRepository `json:"repositories"`
	Truncated    bool               `json:"truncated"`
}

// RepositoryPatch changes the fields that are set.
type RepositoryPatch struct {
	Paused        *bool   `json:"paused"`
	DefaultBranch *string `json:"default_branch"`
	// ProfileID moves the repository to another identity profile of the user.
	ProfileID *string `json:"profile_id"`
	// Policy changes the advanced settings.
	Policy *RepositoryPolicyPatch `json:"policy"`
}

// Concept is the concept file docs/concept.md of a repository as the index shows it. The text
// is data from the repository. It is empty when the file does not exist or is too large to be
// kept. Exists is true when the file exists.
type Concept struct {
	Text      string `json:"text"`
	SourceURL string `json:"source_url"`
	HeadSHA   string `json:"head_sha"`
	Exists    bool   `json:"exists"`
}

// Limits mirror core.Limits. A zero field in a request means the default.
type Limits struct {
	MaxChangedLines  int `json:"max_changed_lines"`
	MaxContextTokens int `json:"max_context_tokens"`
	MaxReworkRounds  int `json:"max_rework_rounds"`
	MaxAttempts      int `json:"max_attempts"`
	MaxCIReruns      int `json:"max_ci_reruns"`
	MaxPlanRounds    int `json:"max_plan_rounds"`
}

// WorkItem is one unit of work in a list.
type WorkItem struct {
	ID             string `json:"id"`
	RepositoryID   string `json:"repository_id"`
	RepositoryName string `json:"repository_name"`
	Title          string `json:"title"`
	// Priority is 0 low, 1 normal, 2 high.
	Priority int `json:"priority"`
	// Phase is triage, ready, running, waiting_ci, waiting_owner, waiting_children, done or
	// cancelled.
	Phase string `json:"phase"`
	// NextStep is plan, implement, precheck, review, rework or merge.
	NextStep     string `json:"next_step"`
	ReworkRounds int    `json:"rework_rounds"`
	Attempts     int    `json:"attempts"`
	Paused       bool   `json:"paused"`
	HeadSHA      string `json:"head_sha"`
	// Branch is the full branch name, `<commit_type>/<branch_slug>` for items made after the
	// naming rule. It is empty until the first session step starts.
	Branch string `json:"branch"`
	// CommitType is the Conventional Commits type of the change. Empty for an item that still
	// waits for its plan, and for items made before the naming rule.
	CommitType string `json:"commit_type"`
	// BranchSlug is the planned slug of the branch name.
	BranchSlug string     `json:"branch_slug"`
	PRNumber   int        `json:"pr_number"`
	PRURL      string     `json:"pr_url"`
	CardReason string     `json:"card_reason"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	// ParentID is the work item this one is a slice of. Empty for a top level item.
	ParentID string `json:"parent_id"`
	// PlanRounds counts the plans proposed so far.
	PlanRounds int `json:"plan_rounds"`
	// WaitsFor lists the ids of the slices this item waits for until they are merged.
	WaitsFor []string `json:"waits_for"`
	// ChildrenTotal and ChildrenDone count the slices of a parent.
	ChildrenTotal int `json:"children_total"`
	ChildrenDone  int `json:"children_done"`
	// Usage is the sum over all runs of the item.
	Usage Usage `json:"usage"`
	// CleanupPending is true while Argus still stops runs, closes the pull request and
	// deletes the branch of a cancelled item.
	CleanupPending bool `json:"cleanup_pending"`
	// CleanupFailed is true when the cleanup gave up. The pull request or the branch may be
	// left at GitHub. The owner can retry the cleanup or delete the item anyway.
	CleanupFailed bool `json:"cleanup_failed"`
	// DeleteRequested is true while the item waits for that cleanup, then to be deleted.
	DeleteRequested bool `json:"delete_requested"`
	// WaitMsg says why a ready item does not start, as a message the web app renders. It is
	// set while no active device offers the signing key of the identity profile of the
	// repository (key wait.noKeyDevice), and absent otherwise. Nothing is retried: the item
	// starts when a device that offers the key polls.
	WaitMsg *Msg `json:"wait_msg,omitempty"`
	// Pipeline is the name of the development pipeline the item runs by, empty until it has
	// one: an idea that is not planned yet, or an item that did not start.
	Pipeline string `json:"pipeline"`
	// Stage is the id of the own step of the pipeline the item stands at, empty at a fixed step.
	Stage string `json:"stage"`
	// OpenProposals is the number of learning proposals that wait for the owner at this done
	// work item, 0 for none. The phase stays done.
	OpenProposals int `json:"open_proposals"`
}

// NewWorkItem is the body of POST /work-items. Body is the idea, or with ReadySlice the
// plan, Markdown.
type NewWorkItem struct {
	RepositoryID string `json:"repository_id"`
	Title        string `json:"title"`
	Body         string `json:"body"`
	Priority     *int   `json:"priority"`
	// ReadySlice true says the body is a finished plan: the work item skips the plan step
	// and implements at once, with PlannedPaths and GeneratedPaths. False, the default, says
	// the body is an idea, which may be empty. A plan step works it out, and the paths are
	// ignored.
	ReadySlice bool `json:"ready_slice"`
	// CommitType and Branch name the change of a ready slice: a Conventional Commits type, which
	// is required, and the slug of the branch name, which defaults to the slug of the title.
	// An idea gets both from its plan, so they are ignored there.
	CommitType     string   `json:"commit_type"`
	Branch         string   `json:"branch"`
	PlannedPaths   []string `json:"planned_paths"`
	GeneratedPaths []string `json:"generated_paths"`
	Limits         Limits   `json:"limits"`
	// PlanReferences are up to MaxSliceReferences repositories of the workspace, other than
	// the target, that the plan session reads. The reason is optional. They apply to an idea
	// and are refused with 400 for a ready slice, which has no plan step.
	PlanReferences []SliceReference `json:"plan_references"`
}

// WorkItemDetail is one work item with its history.
type WorkItemDetail struct {
	WorkItem
	Body string `json:"body"`
	// Summary is the summary of the slice for the owner, empty for an item without one.
	Summary        string   `json:"summary,omitempty"`
	PlannedPaths   []string `json:"planned_paths"`
	GeneratedPaths []string `json:"generated_paths"`
	// Skills are the skills the plan chose for this slice, "global:<name>" or "repo:<name>".
	// The brief adds the skills that match the planned paths when the job starts.
	Skills []string `json:"skills"`
	// References are the repositories the implementer of this slice may read.
	References []SliceReference `json:"references"`
	// PlanReferences are the repositories the plan session of this idea reads, named by the
	// owner or picked from earlier work. Empty for an item without a plan step.
	PlanReferences []PlanReference `json:"plan_references"`
	// PlanReferencesEditable says that the owner may still change PlanReferences, because no
	// session of the item has started.
	PlanReferencesEditable bool   `json:"plan_references_editable"`
	Feedback               string `json:"feedback"`
	Limits                 Limits `json:"limits"`
	// PipelineSteps are the steps of the pipeline the item runs by, as stored with it, in
	// order. Empty while the item has no pipeline. The texts are plain text.
	PipelineSteps []PipelineStep `json:"pipeline_steps"`
	// RefinementSteps are the own steps of the refinement pipeline the item plans by, as stored
	// with it, in order. Empty when it has none.
	RefinementSteps []PipelineStep `json:"refinement_steps"`
	// PipelineDescription is the description of that pipeline.
	PipelineDescription string       `json:"pipeline_description"`
	Runs                []Run        `json:"runs"`
	Cards               []Card       `json:"cards"`
	Audit               []AuditEntry `json:"audit"`
	// Plan is the latest round of the plan. Nil until a plan step gave one.
	Plan *PlanInfo `json:"plan"`
	// Children are the slices of a parent.
	Children []WorkItem `json:"children"`
	// Parent is set on a slice.
	Parent *WorkItemRef `json:"parent"`
	// DependsOn lists the slices this item waits for, merged or not.
	DependsOn []WorkItemRef `json:"depends_on"`
	// EarlierWork lists the similar finished work of the workspace that a plan of this item
	// sees. It is empty for an item without a plan step.
	EarlierWork []EarlierWork `json:"earlier_work"`
	// Learning is the learnings step of a finished work item. Nil for a work item that never
	// reached done, and for a slice.
	Learning *LearningInfo `json:"learning"`
	// Intake says where the work came from when it was made from an intake item. Nil otherwise.
	Intake *IntakeOrigin `json:"intake,omitempty"`
}

// EarlierWork is one finished work item that resembles another one. The texts are data.
type EarlierWork struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Summary        string `json:"summary"`
	RepositoryName string `json:"repository_name"`
	PRNumber       int    `json:"pr_number"`
	PRURL          string `json:"pr_url"`
}

// PauseRequest is the body of POST /work-items/{id}/pause.
type PauseRequest struct {
	Paused bool `json:"paused"`
}

// Cost kinds of Usage.CostKind.
const (
	// CostReported: the amount is total_cost_usd of the session.
	CostReported = "reported"
	// CostEstimated: the amount is computed from the tokens, or a sum with a missing part.
	CostEstimated = "estimated"
	// CostUnknown: no figure exists. The amount is zero and must not be shown as a price.
	CostUnknown = "unknown"
)

// Usage is what one or more runs consumed. The cost is never an invoice. CostKind says how
// far to trust it. For a sum it is the weakest kind of the runs.
type Usage struct {
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	EstimatedCostUSD    float64 `json:"estimated_cost_usd"`
	WallSeconds         float64 `json:"wall_seconds"`
	// CostKind is reported, estimated or unknown.
	CostKind string `json:"cost_kind"`
}

// RateLimit is the last state of one subscription limit window a device saw.
type RateLimit struct {
	// Type is the window, such as five_hour or seven_day.
	Type string `json:"type"`
	// Status is allowed, allowed_warning or rejected.
	Status string `json:"status"`
	// Utilization is the used share of the window as a fraction of 1, null when unknown.
	// The unit is inferred from one observed value (0.24), the docs do not state it.
	Utilization *float64   `json:"utilization"`
	ResetsAt    *time.Time `json:"resets_at"`
	// SeenAt is when the server stored the state. Set by the server.
	SeenAt time.Time `json:"seen_at"`

	// The fields below are set by the server on the way out. A runner does not send them.

	// Model is the model of a model specific window, such as opus, and empty otherwise.
	Model string `json:"model"`
	// WindowSeconds is the length of the window, zero when the window is not known.
	WindowSeconds int64 `json:"window_seconds"`
	// Verdict is the forecast result: ok, warning, reached or unknown.
	Verdict string `json:"verdict"`
	// RunsOutFrom and RunsOutTo are the earliest and the latest time the window is full at the
	// current pace. Both are null without a forecast or at a pace of zero.
	RunsOutFrom *time.Time `json:"runs_out_from"`
	RunsOutTo   *time.Time `json:"runs_out_to"`
	// LastsUntilReset is true when even the faster estimate reaches the limit after the reset.
	// It is null without a forecast or without a reset time.
	LastsUntilReset *bool `json:"lasts_until_reset"`
	// MayRunOut is true on a warning when only the faster estimate is full before the reset.
	// RunsOutTo is then the reset time.
	MayRunOut bool `json:"may_run_out"`
	// SeenOn is the name of the device that saw the state last.
	SeenOn string `json:"seen_on"`
	// Devices are the names of all devices that saw this window with this reset time.
	Devices []string `json:"devices"`
}

// Run is one session execution of a step.
type Run struct {
	ID         string `json:"id"`
	WorkItemID string `json:"work_item_id"`
	Step       string `json:"step"`
	// StepID is the id of the step of the pipeline the run belongs to, empty for a run from
	// before the pipelines. The usage of the run counts for that step.
	StepID     string `json:"step_id"`
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	SessionID  string `json:"session_id"`
	// Model and Effort are what the server asked the session for. ModelUsed is the model id
	// the session stream reported, empty before the first message.
	Model     string `json:"model"`
	Effort    string `json:"effort"`
	ModelUsed string `json:"model_used"`
	// ConfigCommit is the commit of the active configuration state when the run started,
	// empty when no state was active.
	ConfigCommit string `json:"config_commit"`
	// Status is running, succeeded, failed, lost, over_budget or cancelled.
	Status        string     `json:"status"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	Usage         Usage      `json:"usage"`
	ContextTokens int64      `json:"context_tokens"`
	Result        RunResult  `json:"result"`
	Error         string     `json:"error"`
}

// RunResult is the structured result of a step.
type RunResult struct {
	Summary  string   `json:"summary,omitempty"`
	Verdict  string   `json:"verdict,omitempty"`
	Findings []string `json:"findings,omitempty"`
	Question string   `json:"question,omitempty"`
	// Options are the answers the session offers with its question, 2 to 6 of them. Empty
	// means a free text question.
	Options []string `json:"options,omitempty"`
	// Recommend is the 1-based index of the option the session recommends, 0 for none.
	Recommend int `json:"recommend,omitempty"`
	// Plan is the plan of a plan step.
	Plan *Plan `json:"plan,omitempty"`
	// Learnings is the answer of a learnings step. Nil means nothing was proposed.
	Learnings *Learnings `json:"learnings,omitempty"`
}

// Card is a question or notice for the owner.
type Card struct {
	ID             string `json:"id"`
	WorkItemID     string `json:"work_item_id"`
	WorkItemTitle  string `json:"work_item_title"`
	RepositoryName string `json:"repository_name"`
	// Reason is question, budget, attempts, rework_cap, unavailable, plan_gate,
	// commit_signature, commit_subject, branch_ready, concept_stale or learning_proposals.
	// The last one is no row of the card table: the listing adds it for a done work item whose
	// learning proposals wait for the owner. It has no answer route and no effect on the phase.
	Reason   string `json:"reason"`
	Question string `json:"question"`
	// Msg is Question as a message key with parameters, absent for a card without one.
	// The web app renders it in its language and falls back to Question.
	Msg *Msg `json:"msg,omitempty"`
	// Options are the answers the card offers, empty for a free text card. The answer of a
	// chosen option is its label.
	Options []CardOption `json:"options"`
	// Recommend is the 1-based index of the recommended option, 0 for none.
	Recommend   int        `json:"recommend"`
	Answer      *string    `json:"answer"`
	OpenedAt    time.Time  `json:"opened_at"`
	AnsweredAt  *time.Time `json:"answered_at"`
	WithdrawnAt *time.Time `json:"withdrawn_at"`
	// RegisterKey is set on an open commit_signature card when GitHub does not know the key
	// and the key belongs to an identity profile of a user who signed in with GitHub. The web
	// app then offers "Register the key and check again": it registers the key through
	// POST /signing-keys, then answers the card.
	RegisterKey *CardKey `json:"register_key,omitempty"`
	// CompareURL is set on an open branch_ready card: the page at GitHub that compares the
	// branch with the default branch of the repository.
	CompareURL string `json:"compare_url,omitempty"`
}

// CardLearningProposals is the Reason of the inbox entry for open learning proposals. Its ID is
// CardLearningPrefix plus the id of the work item.
const (
	CardLearningProposals = "learning_proposals"
	CardLearningPrefix    = "learning-"
)

// CardKey names the key a card offers to register.
type CardKey struct {
	Key          string `json:"key"`
	Fingerprint  string `json:"fingerprint"`
	ProfileID    string `json:"profile_id"`
	ProfileLabel string `json:"profile_label"`
	// CanRegister is false when the sign-in did not grant the scope for signing keys.
	CanRegister bool `json:"can_register"`
}

// Answer is the body of POST /cards/{id}/answer.
type Answer struct {
	Answer string `json:"answer"`
}

// AuditEntry is one scheduler decision.
type AuditEntry struct {
	At     time.Time `json:"at"`
	Event  string    `json:"event"`
	SHA    string    `json:"sha"`
	Reason string    `json:"reason"`
	// Msg is Reason as a message key with parameters. The web app renders it in its language
	// and falls back to Reason. It is absent for rows without a key.
	Msg *Msg `json:"msg,omitempty"`
}

// Msg is a sentence of the server as data: a key and its parameters. A parameter is a
// string, a number, a Msg or a list of those.
type Msg = core.Msg

// Device is a registered runner.
type Device struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Slots   int    `json:"slots"`
	Busy    int    `json:"busy"`
	Online  bool   `json:"online"`
	Revoked bool   `json:"revoked"`
	// RevokedAt is nil for a device that is not revoked, and for one revoked before the
	// server kept the date.
	RevokedAt  *time.Time `json:"revoked_at"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	Inventory  Inventory  `json:"inventory"`
	// Keys lists the signing keys the device offers with the profiles that use them.
	Keys []DeviceKey `json:"keys"`
	// Protocol says whether the runner protocol of the device fits the server. A device
	// that does not fit gets no job.
	Protocol  DeviceProtocol `json:"protocol"`
	CreatedAt time.Time      `json:"created_at"`
	// RateLimits is the last state of each subscription limit window the device saw.
	RateLimits []RateLimit `json:"rate_limits"`
}

// DevicePatch changes the fields that are set.
type DevicePatch struct {
	Slots *int `json:"slots"`
	// Name renames the device: 1 to 64 characters, unique in the workspace. A taken name
	// answers 409.
	Name *string `json:"name"`
}

// EnrolmentToken is shown once. Command is the full line to run on the device.
type EnrolmentToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Command   string    `json:"command"`
}

// UsageReport feeds the usage charts.
type UsageReport struct {
	Days         []UsageBucket `json:"days"`          // Key is the day, YYYY-MM-DD, every day of the range, oldest first
	ByRepository []UsageBucket `json:"by_repository"` // Key is the repository name
	ByStep       []UsageBucket `json:"by_step"`       // Key is the step type
	// ByPipelineStep groups by the pipeline and the id of its step. A run without a step id is
	// in the bucket of its step type: Key "type:<step>", Label the step type.
	ByPipelineStep []UsageBucket `json:"by_pipeline_step"`
	ByModel        []UsageBucket `json:"by_model"`     // Key is the model, "" when unknown
	ByWorkItem     []UsageBucket `json:"by_work_item"` // Key is the work item id, Label its title, top 20 by cost
	// RecentRuns are the last 50 finished runs, newest first, for the context size chart.
	RecentRuns []Run `json:"recent_runs"`
}

// UsageBucket is the usage of one group.
type UsageBucket struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Runs  int    `json:"runs"`
	Usage Usage  `json:"usage"`
	// Deleted is true in ByWorkItem for a work item the owner deleted. Its usage still counts.
	Deleted bool `json:"deleted,omitempty"`
	// Pipeline and StepID are set in ByPipelineStep for a bucket of a step id. Pipeline is empty
	// for the plan step, which runs before the work item has a pipeline.
	Pipeline string `json:"pipeline,omitempty"`
	StepID   string `json:"step_id,omitempty"`
}

// PushKey is the VAPID public key, base64url without padding, as PushManager.subscribe takes it.
type PushKey struct {
	PublicKey string `json:"public_key"`
}

// PushSubscription is what PushSubscription.toJSON() returns in the browser.
type PushSubscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// PushMessage is the JSON payload of a web push. The service worker shows it.
type PushMessage struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// URL is the path to open on click, for example "/inbox".
	URL string `json:"url"`
}

// ---- runner protocol ----------------------------------------------------------------

// ProtocolVersion is the version of the runner protocol this build speaks. A runner sends
// it in Inventory.Protocol. The server hands jobs only to a runner whose version lies in
// [MinRunnerProtocol, ProtocolVersion of the server].
//
// Bump it by one for every change that a peer of the other version would misread:
//   - a new step type or a new value of an existing enum
//   - a new field that the peer must act on, or that a job cannot run without
//   - a changed meaning, unit or format of an existing field
//   - a changed route, status code or signature scheme
//
// Do not bump it for a field that a peer may ignore, or for a change that only one side sees.
// A bump of the server raises the version of the server, so an older runner stays in range
// as long as MinRunnerProtocol is not raised. Raise MinRunnerProtocol only when the server
// can no longer serve the older protocol. Add a row to docs/user/3.reference/4.versions.md with
// the bump, and name it in the release notes.
//
// History:
//
//	1  the protocol as it was when versions were introduced
//	2  Job.SigningKey names the key to sign with and Inventory.SigningKeys lists every key of
//	   the device. A runner that ignores the job field would sign with the wrong key.
//	3  the job carries a reference to the active configuration state (Job.Knowledge) and the
//	   route POST /runner/v1/knowledge hands out its bundle. A runner of protocol 2 or lower
//	   would run a session without the knowledge that the run claims.
//	4  the job carries files (Job.Files) that the runner writes below the out directory of the
//	   session. A runner of protocol 3 would start the session without the files that the
//	   brief tells it to copy.
//	5  the bundle carries the rules of the owner for repositories of other people
//	   (KnowledgeBundle.Repositories and BundleSkill.Repository). The runner passes the rules
//	   of the job's repository to the session. A runner of protocol 4 would run the session
//	   without them.
//	6  the job names the fork that receives the branch (Job.PushRepository). A runner of
//	   protocol 5 would push the branch to the repository itself.
//	7  the job names reference repositories (Job.References) that the runner checks out read
//	   only. A runner of protocol 6 would start the session without the references that the
//	   per-run instructions promise.
//	8  a new step "learnings" (Job.Step) and the result RunResult.Learnings. A runner of
//	   protocol 7 refuses the job as an unknown step.
//	9  the pipelines of the configuration repository run. A plan slice names its pipeline
//	   (Slice.Pipeline), which the agent CLI of a runner of protocol 8 or lower refuses as an
//	   unknown field. A job may end without a commit (Job.AllowNoChange) and the result of a
//	   writing step carries its verdict. An older runner would fail such a step.
//	10 a new step "resign" (Job.Step): the runner signs the commits of the branch again
//	   without a session and force pushes the branch under a lease on Job.HeadSHA. A runner of
//	   protocol 9 refuses the job as an unknown step.
//	11 a plan job and the read steps of a refinement pipeline carry reference repositories
//	   (Job.References). A runner of protocol 10 refuses such a job, because it accepts
//	   references on implement and rework jobs only.
const ProtocolVersion = 11

// PollClientTimeout is the client timeout of a long poll of the runner. The limits of the
// server stay below it, see the constants next to longPollBound in the server package.
const PollClientTimeout = 40 * time.Second

// MinRunnerProtocol is the oldest runner protocol this server still serves. It was raised
// to 11 with the references of a plan job, because an older runner fails the job that
// carries them and the scheduler hands plan jobs to every device.
const MinRunnerProtocol = 11

// Reasons of a protocol mismatch, as ProtocolRefusal.Reason and Device.Protocol.State say them.
const (
	ProtocolOK           = "ok"
	ProtocolRunnerTooOld = "runner_too_old"
	ProtocolServerTooOld = "server_too_old"
)

// ProtocolFit says how a runner of the given protocol version relates to a server that
// serves [minRunner, server]. It returns ProtocolOK, ProtocolRunnerTooOld or
// ProtocolServerTooOld. A runner that sent no version has version 0.
func ProtocolFit(runner, minRunner, server int) string {
	switch {
	case runner < minRunner:
		return ProtocolRunnerTooOld
	case runner > server:
		return ProtocolServerTooOld
	}
	return ProtocolOK
}

// ProtocolRefusal is the body of the 426 answer to a poll of a runner whose protocol does
// not fit. Error is a sentence for the log of the runner.
type ProtocolRefusal struct {
	Error  string `json:"error"`
	Reason string `json:"reason"`
	// RunnerProtocol is what the runner sent, zero when it sent none.
	RunnerProtocol    int    `json:"runner_protocol"`
	MinRunnerProtocol int    `json:"min_runner_protocol"`
	ServerProtocol    int    `json:"server_protocol"`
	ServerVersion     string `json:"server_version"`
}

// ServerVersion is the answer to GET /runner/v1/version. It holds version numbers only.
type ServerVersion struct {
	Version           string `json:"version"`
	Protocol          int    `json:"protocol"`
	MinRunnerProtocol int    `json:"min_runner_protocol"`
}

// DeviceProtocol is how the protocol of a device relates to the server, for the device card.
type DeviceProtocol struct {
	// State is ProtocolOK, ProtocolRunnerTooOld or ProtocolServerTooOld.
	State string `json:"state"`
	// Runner is the protocol the device reported, zero for none.
	Runner            int    `json:"runner"`
	MinRunnerProtocol int    `json:"min_runner"`
	Server            int    `json:"server"`
	ServerVersion     string `json:"server_version"`
}

// Inventory is what `argus-runner doctor` finds on a device. Empty means not found.
type Inventory struct {
	// Protocol is the runner protocol version of the runner, see ProtocolVersion. Zero means
	// the runner sent none.
	Protocol      int    `json:"protocol"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	CPUCores      int    `json:"cpu_cores"`
	RunnerVersion string `json:"runner_version"`
	ClaudeVersion string `json:"claude_version"`
	GitVersion    string `json:"git_version"`
	MiseVersion   string `json:"mise_version"`
	// Checks is the full result of `argus-runner doctor`, in display order. A runner that
	// predates the field sends none.
	Checks []Check `json:"checks,omitempty"`
	// SigningKey is the public part of the key the runner signs commits with, in the
	// OpenSSH one line form ("ssh-ed25519 AAAA... comment"). The owner registers it at GitHub
	// as a signing key. Empty when the device has none.
	SigningKey string `json:"signing_key,omitempty"`
	// SigningKeys is every public key the device can sign with, each as "<type> <base64>"
	// without comment, at most MaxSigningKeys. A key file or the generated key gives one, an
	// SSH agent gives all keys it holds (or the one ARGUS_SIGNING_KEY names). SigningKey is the
	// first of them, kept for servers of protocol 1. A runner of protocol 1 sends only
	// SigningKey, and the server then offers that one key for the device.
	SigningKeys []string `json:"signing_keys,omitempty"`
}

// MaxSigningKeys bounds the keys of one device.
const MaxSigningKeys = 20

// DeviceKey is a signing key a device offers, as the owner sees it.
type DeviceKey struct {
	Key         string `json:"key"`
	Fingerprint string `json:"fingerprint"`
	// Profiles are the labels of the identity profiles that name this key.
	Profiles []string `json:"profiles"`
}

// Check is one requirement of a device, as `argus-runner doctor` found it.
type Check struct {
	// ID is a stable key: git, claude, claude_login, knowledge, sandbox, signing, mise, container_runtime.
	// The web app translates the label from it and falls back to the ID for an unknown one.
	ID string `json:"id"`
	// Required is false for an optional capability such as a container runtime.
	Required bool `json:"required"`
	// OK is false when the requirement is missing or unusable.
	OK bool `json:"ok"`
	// Version is what was found. Empty when it has no version or was not found.
	Version string `json:"version,omitempty"`
	// Detail says in one English sentence what is wrong or how to fix it. Empty when OK.
	Detail string `json:"detail,omitempty"`
}

// EnrolRequest registers a device. PublicKey is the ed25519 public key, 32 bytes.
// Slots zero means the server default.
type EnrolRequest struct {
	Token     string    `json:"token"`
	Name      string    `json:"name"`
	PublicKey []byte    `json:"public_key"`
	Slots     int       `json:"slots"`
	Inventory Inventory `json:"inventory"`
}

// EnrolResponse carries the device id the runner signs with from now on.
type EnrolResponse struct {
	DeviceID string `json:"device_id"`
}

// PollRequest asks for work. The runner polls only while it has a free slot.
type PollRequest struct {
	Inventory Inventory `json:"inventory"`
	// LongPoll asks the server to hold a poll that finds no job until work may be due or its
	// bound passes. A server that does not know the field answers at once, as it always did.
	LongPoll bool `json:"long_poll,omitempty"`
	// Nonce makes the body of every poll differ. A signature covers the unix second and the body,
	// and the server accepts one signature once, so two polls of the same second with the same
	// inventory would collide. The runner sets the time in nanoseconds.
	Nonce int64 `json:"nonce,omitempty"`
}

// PollResponse carries at most one job. WaitSeconds is how long to wait before the next poll.
type PollResponse struct {
	Job         *Job `json:"job"`
	WaitSeconds int  `json:"wait_seconds"`
	// Waited says that the server held this poll for a long poll and found no job. The runner
	// then polls again after a short pause and ignores WaitSeconds. Without it the answer is
	// the short poll of old, and WaitSeconds applies.
	Waited bool `json:"waited,omitempty"`
}

// Job is one step to run as one session.
type Job struct {
	// Identity is who the commits of this job belong to. After the session the runner
	// re-creates every commit of the session with this author and committer, a
	// "Signed-off-by" line for it, without any co-author or generated-with line, and signed
	// with the signing key of the device. It pushes only those. A job without an identity
	// is refused by the runner.
	Identity GitIdentity `json:"identity"`
	// SigningKey is the public key line ("<type> <base64>") the runner signs with: the key of
	// the identity profile of the repository. Empty means the first key of the device. The
	// runner signs with exactly this key and fails the job before the session when it cannot
	// offer it. Only a step that pushes (implement, rework) or re-signs carries a key.
	SigningKey string `json:"signing_key,omitempty"`
	RunID      string `json:"run_id"`
	WorkItemID string `json:"work_item_id"`
	Title      string `json:"title"`
	// Step is plan, implement, rework, review, learnings or resign. A resign job has no
	// session: Branch and HeadSHA name the branch and the head to replace, and Prompt is a
	// short note the runner does not use.
	Step string `json:"step"`
	// Repository is "owner/repo". CloneURL is its https URL without a credential.
	Repository string `json:"repository"`
	CloneURL   string `json:"clone_url"`
	// PushRepository is "owner/name" of the fork that receives the branch of the job. Empty
	// means the repository itself. The runner fetches the branch from there, pushes there and
	// pushes nowhere else. The base branch always comes from Repository.
	PushRepository string `json:"push_repository,omitempty"`
	BaseBranch     string `json:"base_branch"`
	// Branch is the branch of the pull request. For implement it may not exist on the remote
	// yet: the runner then creates it from BaseBranch. Otherwise the runner starts from the
	// remote branch. Empty for plan.
	Branch string `json:"branch"`
	// CommitType is the Conventional Commits type of the change. Empty for plan.
	CommitType string `json:"commit_type"`
	// CreateBranch is true while the server has no record that its branch exists. The branch
	// must then not exist on the remote: the runner refuses to adopt one, and a push that
	// creates it is reported as FinishRequest.BranchCreated.
	CreateBranch bool `json:"create_branch"`
	// HeadSHA is the commit a review looks at. Empty for the first implement and for plan.
	HeadSHA string `json:"head_sha"`
	// AllowNoChange is true for an own step of a pipeline that may push. Such a step may end
	// without a commit: the runner then pushes nothing and reports the head it started from.
	AllowNoChange bool `json:"allow_no_change,omitempty"`
	// MaxChangedLines is the largest slice a plan may ask for. The runner passes it to the
	// session as ARGUS_MAX_CHANGED_LINES.
	MaxChangedLines int `json:"max_changed_lines"`
	// Prompt is the complete brief.
	Prompt string `json:"prompt"`
	// Model is passed to --model and Effort to --effort. The server always sets both. A runner
	// leaves a flag out when its field is empty. A runner older than the effort field ignores
	// it and the session uses the default effort of the model.
	Model            string `json:"model"`
	Effort           string `json:"effort"`
	MaxContextTokens int64  `json:"max_context_tokens"`
	MaxWallSeconds   int    `json:"max_wall_seconds"`
	// LeaseSeconds is the lease a heartbeat renews. The runner sends a heartbeat at least
	// every LeaseSeconds/3.
	LeaseSeconds int `json:"lease_seconds"`
	// Git is a short lived credential for fetch and push of this one repository.
	Git GitToken `json:"git"`
	// Knowledge names the state of the configuration repository that the session runs with.
	// Nil means no configuration repository is active: the runner then installs the empty
	// set. The runner fetches the bundle with POST /runner/v1/knowledge.
	Knowledge *KnowledgeRef `json:"knowledge,omitempty"`
	// Files are written by the runner to <out>/files/<name> before the session starts, at
	// most MaxJobFiles of at most MaxJobFile bytes. The brief tells the session to copy
	// them into the work tree unchanged.
	Files []JobFile `json:"files,omitempty"`
	// References are repositories of the workspace that the session may read, at most
	// MaxSliceReferences. Implement, rework, plan and the read steps of a refinement pipeline
	// carry them. The runner checks each one out
	// below its state directory, read only, with Git.Token. A reference that cannot be fetched
	// does not fail the job.
	References []JobReference `json:"references,omitempty"`
}

// JobReference is one reference repository of a job. The runner fetches the DefaultBranch.
type JobReference struct {
	// Repository is "owner/name".
	Repository    string `json:"repository"`
	DefaultBranch string `json:"default_branch"`
	// Why is one line that says why the plan named the repository. It is data.
	Why string `json:"why"`
}

// KnowledgeRequest is the body of POST /runner/v1/knowledge. Hash is the bundle hash of a
// KnowledgeRef.
type KnowledgeRequest struct {
	Hash string `json:"hash"`
}

// GitToken is a short lived https credential. The runner uses user "x-access-token".
type GitToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// HeartbeatRequest renews the lease and reports progress.
type HeartbeatRequest struct {
	SessionID     string `json:"session_id"`
	Usage         Usage  `json:"usage"`
	ContextTokens int64  `json:"context_tokens"`
	// Model is the model id of the last message of the main thread, empty before the first.
	Model string `json:"model,omitempty"`
	// RateLimits holds the limit windows the session saw. SeenAt is ignored.
	RateLimits []RateLimit `json:"rate_limits,omitempty"`
}

// HeartbeatResponse tells the runner to stop the session when Cancel is set.
type HeartbeatResponse struct {
	Cancel bool `json:"cancel"`
}

// Outcome of a finished run.
const (
	// OutcomeSucceeded: implement and rework pushed HeadSHA to Branch. Review gave a verdict.
	// Plan gave a valid plan, and HeadSHA is the base commit it read.
	OutcomeSucceeded = "succeeded"
	// OutcomeFailed: the session failed, produced no commit, or the push failed. Error says why.
	OutcomeFailed = "failed"
	// OutcomeOverBudget: the runner stopped the session at its token or wall time limit.
	OutcomeOverBudget = "over_budget"
	// OutcomeAsked: the agent asked the owner. Result.Question holds the question.
	OutcomeAsked = "asked"
	// OutcomeCancelled: the runner stopped the session on request of the server.
	OutcomeCancelled = "cancelled"
)

// BranchExistsMarker is the text a runner puts into the error of a run that was refused
// because the branch exists although no earlier run created it. The server reads it to pick
// another name.
const BranchExistsMarker = "exists on the remote although no earlier run created it"

// FinishRequest ends a run.
type FinishRequest struct {
	Outcome       string `json:"outcome"`
	SessionID     string `json:"session_id"`
	Usage         Usage  `json:"usage"`
	ContextTokens int64  `json:"context_tokens"`
	// Model is the model id of the last message of the main thread, empty when none came.
	Model string `json:"model,omitempty"`
	// HeadSHA is the pushed head commit of Branch for implement and rework, and the reviewed
	// commit for review.
	HeadSHA string `json:"head_sha"`
	// BranchCreated is true when the push of this run created the branch at the remote.
	BranchCreated bool      `json:"branch_created"`
	Result        RunResult `json:"result"`
	Error         string    `json:"error"`
	// RateLimits holds the limit windows the session saw. SeenAt is ignored.
	RateLimits []RateLimit `json:"rate_limits,omitempty"`
}
