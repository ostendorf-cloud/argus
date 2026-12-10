# Argus concept

Status: approved by the owner on 2026-12-07 as the basis for stage 1.
Updated on 2026-12-08 for the plan step, slicing and the plan gate of stage 2.

The concept of a repository is a file in the repository: `docs/concept.md`. This file is the concept of Argus itself.
Argus shows the file read-only and indexes it. A change goes through a work item and a pull request, like any other change.
The folder `docs/user/` holds user documentation, `docs/decisions/` holds decision records and `docs/concept.md` holds the concept.

## Goal

Argus runs many AI development tasks in parallel with little attention from the owner.
The owner drops in an idea. Argus asks, researches, plans, builds, reviews, merges and prepares releases.
The owner is called only for decisions that need a human.

## Non goals for now

- No SaaS, no multi tenant product, no billing.
- No privacy filter and no gateway for other applications.
- No desktop app, mobile app or terminal UI. The web app is installable as a PWA.
- No own agent loop. Argus starts the unmodified `claude` binary.
- No MCP server. Decided 2026-12-07, the CLI covers the need.

## Why the current setup is expensive

Source: the owner's 14 day analysis of session transcripts, 2026-11-23 to 2026-12-07.

- 77 percent of the cost is reading and rebuilding context, 23 percent is output.
- The main session holds about 130,000 tokens permanently and compacts up to 208 times.
- One session grew to 966,000 tokens across four repositories.
- Review agents cause 27 percent of the cost.
- Sessions are not linked to issues, so cost per task is unknown.

The cause is that an LLM session holds the state of the work. Argus moves that state into a database.

## Principles

1. The scheduler is code. No agent decides order, merge, repository scope or budget.
2. State lives in the database. A session never has to remember anything across steps.
3. One step, one fresh session, one small brief. A step ends before its context grows large.
4. A question to the owner is a card in the inbox, never text in a chat.
5. Everything is measured per work item and step from the first day.
6. What code can check, code checks. An agent is used only for judgement.

## Architecture

| Component | Runs on | Job |
|---|---|---|
| Server | Kubernetes cluster, public behind OIDC login | API, scheduler, database access, web push, GitHub polling |
| Database | PostgreSQL | All state: work items, steps, runs, cards, decisions, usage |
| Web app | Browser, installable as PWA | Inbox, intake, pipeline view, usage charts |
| Runner | Each connected device | Starts sessions, streams events and usage to the server |
| Agent CLI | Inside a session | Lets the agent ask, report and search |

Language: Go for server, runner and CLI.
One repository holds all components.
Shared code starts as internal packages. A package moves to a library when a second application needs it.

### Runner

- One static binary per device. First targets: macOS and Linux. Windows is untested.
- It opens an outgoing connection to the server. No device needs an open port.
- It registers the device: operating system, available repositories, logged in Claude account.
- The Claude login stays on the device. The server never sees a credential.
- For each job it creates a git worktree, writes the brief and starts `claude -p` with stream output.
- It maps the session id from the stream to the job and forwards events and token counts.
- It enforces the limits of the step: token budget, wall time, repository scope.
- It stops a session that exceeds its budget and reports the step as `over budget`.

### Device base setup

A device needs as little as possible. Everything else comes per repository from `mise.toml`.

| Requirement | Source | Why |
|---|---|---|
| git | OS package | Clone and worktrees |
| mise | Installed by the runner setup | Provides every project tool per repository |
| `claude`, logged in once | Installed by the runner setup, login by the owner | Runs the sessions |
| Argus runner | One binary | Connects the device to the server |
| Sandbox packages on Linux and WSL | OS package | Session sandbox. Exact package names to verify. |
| Container runtime | Optional | Only for repositories whose tests need it |

- No GitHub login and no SSH key on a device. The runner gets the GitHub token of the user per job from the server. A personal access token cannot be narrowed to the repository of the job.
- The session itself gets no GitHub credential. It commits locally. The runner pushes and opens the pull request.
- This makes the repository scope a technical limit, not a rule.
- Enrolment: the web app issues a one time token. `argus-runner enroll <token>` registers the device and installs the service.
- `argus-runner doctor` checks every requirement and reports it to the server.
- The web app shows per device: operating system, versions of runner, `claude`, mise and git, login state, sandbox state, optional capabilities.
- The required versions are one base setup definition in Argus. A device that differs is shown as outdated and gets no jobs that need the missing part.
- The scheduler sends a job only to a device whose capabilities match the repository.
- To verify: non interactive `mise trust` for a fresh worktree, `claude` installation through mise, sandbox support in WSL, keeping a WSL distribution alive for a service.

### Agent CLI

A session talks to Argus through a small CLI. The CLI adds no tool descriptions to the context.

| Command | Effect |
|---|---|
| `argus ask` | Creates an inbox card and ends the step as `waiting`. With `--option` (2 to 6) the card shows one button per option, `--recommend` marks one. |
| `argus report` | Stores the structured result of the step. A plan step adds its plan with `--plan <file>`. |
| `argus propose` | Proposes a new work item, for example work in another repository |
| `argus search` | Searches decisions, ADRs and conventions (stage 4) |

An agent that wants to change another repository proposes a work item. It never works outside its own worktree.

## Pipeline

| Step | Actor | Owner is called |
|---|---|---|
| Intake | Owner | Writes free text |
| Grill | Agent | Yes, all questions in one card |
| Research, critique, plan and slicing | Agent, one session | Always, at the plan gate. A threshold that skips the gate on a clean plan comes later. |
| Implement | Agent | Only on a blocker |
| Pre-checks | Code | No |
| Review | Agent | No |
| Rework | Agent, same session as implement where possible | No |
| Merge | Scheduler | No |
| Release | Scheduler with release-me | Yes, confirms |

Until the configuration repository exists, the model and the reasoning effort of each step that runs a session are set in the web app under Settings, Pipeline.
The environment variables `ARGUS_MODEL_*` only seed them. The configuration repository will take them over, see Backlog.

### Slicing

- Default: one pull request per feature.
- The planner splits only a feature that is too large for one step budget or one readable diff.
- The planner states the expected size.
- Start values, settings per step type and repository: 5,000 changed lines per pull request without generated files, 150,000 tokens of context per step, 5 rework rounds.

### Plan step

Built in stage 2. A new work item starts with the plan step. A work item created with `ready_slice` skips it.

- The plan step is a session that reads the repository and changes nothing. It runs detached on the default branch and never pushes. The runner holds the GitHub token of the user for it, as a personal access token cannot be narrowed to read only.
- The runner fails the step when the session commits or changes a tracked file.
- The session gives its result through `argus report --summary <text> --plan <file>`. The file is JSON with the plan text and one to twelve slices.
- A slice has a key, a Conventional Commits type, a branch slug, a title, a description, acceptance criteria, dependencies on other slices, an estimated size and planned paths. Generated paths are optional. The branch is `<type>/<slug>`, see the owner rules.
- One check in code decides what a valid plan is. The agent CLI, the runner, the server and the owner's edit all use it. It checks every length, the character set, the size limit of the work item, the paths and cycles in the dependencies.
- The plan step uses the context limit of the work item. A budget per step type comes with the step definitions.
- The brief holds the idea, the decisions of the owner, the accepted ADRs and, after a send back, the last plan with the comment. It tells the session to read `docs/concept.md` itself and holds no text of it. All of it is data, not instructions.
- A slice that is built as one pull request is the work item itself. Several slices turn the work item into a parent. Each slice becomes a child work item with its own planned paths and a body that stands alone.
- A child starts only when the slices it depends on are merged. Children with overlapping paths run one after the other, as all work items of a repository do.
- The parent is done when every child is finished and at least one merged. It is cancelled when none merged. Cancelling a parent cancels its open children. Cancelling a child cancels the open slices that wait for it.
- A cancel stops the running session with its process group, removes the clone, closes the open cards, closes the open pull request with the short comment "Closed without merging." and deletes the branch of the work item. Argus deletes only a branch that a push of Argus created for the item (a record in the database), under the exact stored name, never the default branch or `main`, `master`, `develop` and `release/*`, and waits until no run of the item is left. A failed GitHub call does not block the cancel. The loop retries it after 1, 5, 15, 60 and 240 minutes, five tries at most, and records each try in the timeline. A failed cleanup blocks the delete (409 naming the leftover) until the owner retries it or forces the delete. One pass after the branch delete the loop checks the branch once more. A push token is refused for a run of a cancelled item.
- The owner can delete a done or cancelled work item. A parent takes its children with it. A child of an open parent, and an item that open items wait for, cannot be deleted. "Cancel and delete" cancels, waits for the cleanup and then deletes. A delete is soft: the row is hidden and the scheduler ignores it, but the runs stay, so the usage statistics keep their totals over time.
- Pausing a parent pauses its open children. Resuming the parent resumes only the children it paused, so a child the owner paused alone stays paused. Children created under a paused parent start paused.
- The plan step gives a work item no start position. The first step that changes files does, so an approved slice waits for any item that started changing overlapping paths meanwhile.
- A runner that predates the plan step fails a plan job as an unknown step. The devices update first.

### Plan gate

The owner decides on every plan.

- Approve, edit and approve, or send back with a comment. An edit passes the same checks as the session's plan.
- A send back starts the next round of the plan step with the plan and the comment in the brief. A work item allows three rounds. At the limit the owner can still approve, edit or cancel.
- The gate is an inbox card of the reason `plan_gate`. It is decided on the work item page, never with free text.
- Every approval and every send back is stored as a decision, with a kind, see Decisions and ADRs.

#### Concept change at the gate

The plan may propose a change to the concept document of the repository.

- The plan JSON has an optional `concept_change` with a reason and the full new text. The brief asks for one only when the idea adds something the concept does not cover or contradicts it, and asks to keep everything else unchanged.
- The plan session does not edit the file. The change is a proposal that waits at the gate. After the owner accepts it, the session of the first slice copies the accepted text into the file.
- The owner decides on it apart from the slices: accept, edit and accept, or reject. A decision is required when a change is proposed.
- The web app shows the reason and the lines that change, with added and removed lines marked by symbol and text as well as colour.
- Accepting writes the concept in the same transaction as the approval and adds an audit entry to the work item.
- The plan stores a hash of the concept the session read. When the concept differs at the time of the decision, the approval answers 409. The owner can then reject the change or send the plan back.
- Sending the plan back discards the proposed change of that round.
- A proposal that equals the current concept is dropped. A concept longer than the brief shows takes no proposals.

#### ADR proposals at the gate

The plan may also propose architecture decision records of the repository, see Decisions and ADRs.

- The plan JSON has an optional `adrs` list of at most five proposals, each with a title, a context, a decision and consequences. They are Markdown in the language of the owner. The same check in code bounds the count and every length. A proposal is data like the rest of the plan.
- The brief asks for a proposal only when the change settles a lasting choice. Most plans propose none.
- The owner decides on each proposal apart from the slices and the concept change: accept, edit and accept, or reject. A decision is required for every proposal.
- Accept creates an accepted record. Reject stores a rejected record, so the brief can name the title and the session does not propose it again. The server also drops a proposal whose title matches a record of the repository.
- Sending the plan back discards the proposals of that round. No record is stored for them.

### Pre-checks in code

These run before a review agent starts. A failure goes back to implement without a review.

- CI is green on the head commit.
- The diff adds no lint suppression and changes no linter configuration, unless the plan says so.
- The diff touches test files when it touches code.
- The diff stays inside the paths named by the plan, with a tolerance to be defined.

### Review mandate

The review agent sees the plan, the diff and the CI result. It answers these questions.

1. Does the change do exactly what the plan asked, not more and not less?
2. Do tests cover the new behaviour?
3. Was a check weakened or bypassed?
4. Is the change safe from a security view?

The verdict is structured: approve or rework with a list of findings.
The model for review is a setting per step type. The owner decides it with measured numbers.

### Merge condition

The scheduler merges when the review verdict is approve on the head commit and CI is green on that commit.
A release pull request always needs the owner's confirmation.

### Run lifecycle

- A run holds a lease with a heartbeat. When a device goes silent, the lease expires and the step returns to the queue.
- Every step is resumable from the database. A lost session costs one step, never the work item.
- A gate result has three states: green, red, unavailable. Unavailable is neither a pass nor a failure.
- The implementer opens a draft pull request. Only an approve verdict makes it ready.
- Rework rounds are capped. After the cap the work item becomes an inbox card.
- A failure that no session can fix goes to the owner at once, with no rework round. Example: GitHub does not verify a commit signature because the signing key of the device is not registered. The card says what to do, shows the public key that signed and offers a check again that starts no session. For a key of an identity profile and a user who signed in with GitHub it also offers to register the key first.
- Cards with a closed answer set carry choices: continue or cancel for budget, attempts, unavailable and rework cap, check again or cancel for a signature failure.
- A step that makes no progress within its wall time is stopped and reported.
- No session waits for CI. The scheduler waits and starts the next step.
- Work items in the same repository are ordered by the scheduler when their planned paths overlap.
- The scheduler writes an audit entry for every decision: start, stop, merge, escalate, with the reason.
- Pause exists globally, per repository and per work item.
- Text from an author without authority, such as an outside issue, never counts as an instruction.

### Step definitions as versioned, tested artefacts

- A step definition has a version. Usage and rework rate are reported per version.
- A change to a brief template is compared with its predecessor on cost and outcome.
- Fixture based evals test a step definition before it goes live.

## Data model

| Entity | Meaning |
|---|---|
| Workspace | Separation of contexts. Every row belongs to one workspace, and a store call is bound to one workspace, so no query can forget the filter. A workspace has a state: active, reauth or suspended. Only an active workspace gets a pass of the loop and work for its devices. Every user has one workspace of their own. |
| Repository | A git repository with its devices and conventions |
| Work item | One unit of intent: feature, fix, dependency update, external issue. A slice of a plan is a child work item of its parent. |
| Plan | One round of a plan step for a work item: text, slices, the owner's decision and an optional concept change |
| Step | One pipeline step of a work item with type, state and budget |
| Run | One session execution of a step on a device, with usage |
| Card | A question or notice for the owner, with the answer |
| Decision | A recorded answer of the owner with a kind (routine, decision or adr), searchable |
| ADR | An architecture decision record: number per scope, title, status, scope, context, decision, consequences |
| Device | A registered runner |
| Step definition | Brief template, model, allowed tools, token budget per step type |

A step definition replaces today's agent role files.

## Usage and budget

- Each run stores input, output, cache read and cache creation tokens and an estimated cost.
- The web app shows charts per day, repository, work item, step type and model.
- It also shows context size per run, rework rounds per pull request and the base load of a fresh session.
- Cost figures on a subscription are estimates, not invoices.
- A metrics endpoint for Grafana follows in stage 5.

Throttling, stage 3:

- Argus spreads the weekly subscription limit over the week.
- When the limit runs short, only work items with high priority start. The rest waits.
- Risk: the weekly limit is documented only as status line data of a running session. Whether a headless session exposes it is not verified.

## Knowledge and conventions

- ADRs and decisions live in Argus for now. Conventions and skills come from the configuration repository, see Configuration repository. Writing accepted ADRs into a repository is a backlog item.
- Every inbox answer is stored as a decision from stage 1 on, see Decisions and ADRs.
- The concept of a repository is its file `docs/concept.md`. Argus indexes it, shows it read-only and changes it only through a work item and a pull request. Search follows in stage 4.

### Decisions and ADRs

Asked for by the owner on 2026-12-08: the list of decisions was everything he ever clicked.

Every decision has a kind. The server sets it when it writes the row, because it knows the reason of the card and whether the answer was a fixed option or free text.

| Kind | Meaning | Examples |
|---|---|---|
| `routine` | A fixed option with no content of its own | Continue or check again on a card of the server, a plan approved without edits, a concept change or an ADR proposal accepted or rejected as proposed |
| `decision` | The owner wrote or changed something | A free text answer, a chosen option of a question of a session, a plan sent back with a comment, a plan approved with edits |
| `adr` | A decision the owner promoted to an ADR | The decision stays and links to its record |

- The migration sorts the rows that exist by the same rules as far as the stored data allows. A plan gate answered "Approved" is routine. An answer that equals the label of a fixed option of its card is routine. A card from before the stored options counts "Continue" on a budget, attempts, unavailable or rework cap card as routine. What the data cannot tell stays a decision. The one known case is a plan approved with an edited concept change and no slice edit: the row says "Approved" and was sorted as routine.
- The decisions page has three tabs: ADRs, Decisions and Approvals. Decisions is the default. Routine rows show only on the Approvals tab. The tab, the repository, the status of a record and the search text live in the URL.
- A decision row shows the question in the language of the owner when the card has a message key, the answer, the repository, a link to the work item and the date. A decision that is no ADR yet offers to promote it.
- The brief gets the `decision` and `adr` rows of its work item. A routine answer stays out. Nothing in the flow reads it: what a "Continue" changes is state of the work item (attempts, rework rounds, the next step), not text of the brief.

An ADR is a record of one architecture decision.

- Fields: a number per scope (ADR-0001 and on, one sequence per repository and one for the workspace), a title, a status, a scope, a context, a decision, consequences, an optional record it replaces, an optional source (the work item and the decision) and dates. The text fields are Markdown, at most 8,000 characters each, the title 120.
- Scope is one repository or global for the workspace.
- Status is proposed, accepted, superseded or rejected. Every status is stored with its time. A proposed record may change its text and is accepted or rejected. An accepted record keeps its decision text. A new record that names it replaces it, and the old one becomes superseded. Only the title may be fixed afterwards. A rejected or superseded record stays.
- Three ways create a record: the owner promotes a decision to one with a form that holds the question and the answer, the owner writes one, or the plan step proposes one, see the plan gate.
- The text may be in the language of the owner. It never reaches GitHub, no generator reads it, and the briefs mark it as data.
- The plan brief holds the accepted records of the repository and the global ones: title and decision text, newest first, 8,000 characters at most, each decision cut at 1,000, with a note when older records are left out. It also names the titles of the rejected records of the repository (20 at most), so the session does not propose them again.
- The brief of the implement, rework and review steps holds one line per accepted record, the title and the first line of the decision, 3,000 characters at most with the same note. It is one query per brief. Nothing checks the change against the records yet.
- Conventions have one source and three consumers:
  - CI and linters enforce what can be checked.
  - The planner gets the entries that match the repository.
  - The implementer gets the entries that match the touched paths.
- No rule text is loaded permanently into every session.
- Risk: knowledge that lives only in Argus is lost with it. An export to Markdown is part of stage 4.

## GitHub

- GitHub stays the place for code, pull requests, CI and issues from outside.
- The owner's own work is tracked in Argus only.
- Argus polls issues and pull requests of the connected repositories.
- An issue from outside becomes a work item in state `triage`. Its text is untrusted. No agent acts on it before the owner triages it.
- A Renovate patch update merges on green CI. A minor or major update gets a review step.
- A release-me pull request becomes an inbox card.

## Stages

Each stage is complete and usable on its own.

| Stage | Scope | Done when |
|---|---|---|
| 1 Core | Server, OIDC login, runner on macOS and Linux, work items, steps implement to merge, pre-checks, inbox with web push, usage charts | One repository gets a manually planned work item merged without a chat session |
| 2 Front | Intake, grill, research, plan, slicing, plan gate | A free text idea reaches a merged pull request with at most the defined owner calls |
| 3 Parallel | Several repositories, concurrency limits, priorities, weekly throttle, dependencies between repositories, release control, GitHub intake | Several repositories run for a week inside the limit |
| 4 Knowledge | ADRs and conventions in Argus, search by CLI, brief built from matching entries, Markdown export | A brief contains only matching entries and no permanent rule text |
| 5 Comfort | Free interactive sessions with a browser terminal, timeline per run, harness profiler, Grafana endpoint, more workspaces, second provider, Windows runner | Each item is its own decision |

Stage 2 is built in parts. Plan, slicing and the plan gate with the concept change proposal exist. Intake by chat and the grill step are still open.

From the end of stage 1 Argus builds its own next stages.
The rework of the skills repository, conventions and roles is its first outside task.
All other repositories stay paused until stage 1 runs.

## Assumptions inherited from the current setup

These came from the existing workflow notes and were not derived fresh.

- GitHub as the code host and CI system.
- release-me and Renovate as they are.
- The order of the pipeline steps.
- A separate agent for review.

## Decisions, 2026-12-07

| Topic | Decision |
|---|---|
| Web frontend | Vue |
| Login | OIDC against Keycloak |
| Thresholds | 5,000 changed lines, 150,000 tokens per step, 5 rework rounds, all adjustable |
| Parallel runs | Setting per device, default is the number of CPU cores divided by two |
| Queue order | Three priorities, then age. Started work items go before new ones. |
| Runner identity | Device key pair created at enrolment. The server stores the public key and can revoke a device. |
| Repository | The owner creates `ostendorf-cloud/argus`. Work stays local until then. |
| Address | `argus.ostendorf.cloud` |
| Independence | Argus depends on no other repository of the owner |
| Research and plan | One step in one session |
| MCP server | Dropped |
| Failed CI | Shown in Argus. A failure outside the change gets one rerun. Any other failure goes to an agent that fixes the code. The rework cap calls the owner. |
| Images | The server and the web app never share an image or a process. One image per component. |
| Login | An installation has exactly one way to sign in: Sign in with GitHub, or OIDC, or the owner token. GitHub and OIDC together fail the start. The owner token is active only while neither of the other two is configured. With OIDC the provider decides who may sign in, an optional required group narrows it. With GitHub an allowlist of numeric ids of users and organizations decides, and both lists empty let nobody in. |
| Sign in with GitHub | An OAuth app, not a GitHub App. Callback `<public URL>/auth/github/callback`. Scopes `repo`, `user:email`, `write:ssh_signing_key`, and `read:org` only with an organization allowlist. `state` and PKCE (S256) in the flow cookie. The user is the numeric account id. The token has the prefix `gho_`, lives 8 hours and comes with a refresh token of about 6 months. It is refreshed before use when less than 10 minutes remain, one refresh at a time per user. A token without a refresh token is stored as non-expiring. A refusal sets the state reauth and the user signs in again. The allowlist is checked at sign-in, after a refresh and at start. A removed user loses sessions and tokens, the workspace is suspended, the data stays, and a new sign-in on the list reactivates. |
| Users | Every user has an own workspace. An OIDC user is the pair of issuer and subject, never an email. A GitHub user is the numeric account id. The owner token is one fixed user. Login sessions are database rows. |
| GitHub access | Always in the name of the user. With Sign in with GitHub it is the token from the login. With OIDC and the owner token it is a personal access token in the profile, classic or fine-grained. The bot mode of the GitHub App and every token or author setting in the environment are removed. The server checks a personal access token at GitHub before it stores it. Tokens are sealed with AES-256-GCM under `ARGUS_TOKEN_KEY`. |
| Author data | A user has several identity profiles: label, name, email and one optional signing key. Exactly one is the default. With Sign in with GitHub the default profile starts with the account name, else the login, and the email defaults to the noreply address of the account, else the primary verified address. The email of every profile is one of the verified addresses of the account, checked at GitHub when it is saved. The name of a profile is free text with the rule for a commit identity. One short step shows the email of the default profile at the first sign-in. With the other ways name and email are free text in the profile. |
| Identity per repository | A repository has a profile, chosen from the list when it is added, with the default preselected. It can be changed later. A repository whose profile is deleted uses the default profile. The default profile cannot be deleted. There are no pattern rules. The identity of the repository comes from its profile: the job, the pre-check on the commits, the sign-off of the squash commit and the texts of the cards. |
| Signing keys per device | A device reports every key it can offer, at most 20 (a generated key, a key file, or all keys of an SSH agent, `ARGUS_SIGNING_KEY` limits the offer to one). The job names the key of the profile of its repository and the runner signs with exactly that key. A work item goes only to a device that offers the key. When no active device offers it the item says so and nothing is retried in a loop. Runner protocol 2. |
| Keys at GitHub | Only with Sign in with GitHub and the scope `write:ssh_signing_key`. Argus looks at the account first and adds a key only after the user clicks the button, with the label of the profile or the name of the device as title. A key that GitHub refuses shows the reason. With OIDC and the owner token the user registers keys by hand. |
| Setup first | Without name and email of the default profile and without a token the server refuses to create repositories and work items. Devices can be enrolled before or after. |
| Rejected token | GitHub answers 401: the workspace goes to the state reauth, the loop and the job hand-out skip it, a notice links to the profile. A working token sets it active again. |
| Data reset | Migration 0014 deletes all data of the old shared workspace. Devices enrol again. |
| Pipeline definition | Static in code for now. The target is below under Backlog. |
| Publishing | Images and the chart are published only by a release, not from the default branch. Names: `<repo>/api`, `<repo>/frontend` and `<repo>/charts/argus` in the container registry. |

## Decisions, 2026-12-08

Stage 2, plan step with slicing and plan gate.

| Topic | Decision |
|---|---|
| Plan gate | Every plan goes to the owner. Skipping the gate on a clean plan comes later as a setting. |
| Step type | One step type `plan`. Research stays part of it and extends its brief later. |
| Slices | A slice carries planned paths, and optional generated paths, so the path check and the order of overlapping items work. |
| Source of slices | They come through `argus report --plan`. `argus propose` stays for work in other repositories. |
| Budget | The plan step uses the context limit of the work item. A budget per step type comes with the step definitions. |
| Concept in the brief | No brief holds the text of the concept. The plan brief names `docs/concept.md` and the session reads it. |
| Rounds | At most 3 rounds per work item, then approve, edit or cancel. |
| Parent | Done when every child is finished and at least one merged. Cancelled when none merged. |
| Old runners | A runner without the plan step fails a plan job. The devices update first. No version gate. |
| Concept change | The plan may propose a change of `docs/concept.md`. The owner decides at the gate. The accepted text is attached to the first slice as a file, and the session copies it unchanged. |

## Configuration repository

Decided by the owner on 2026-12-08. It replaces the backlog item "Managed session configuration". The user guide is `docs/user/2.guides/4.configuration-repository.md`.

The source of knowledge is a configuration repository per user, not the database.
The database indexes it and the app shows it.

| Topic | Decision |
|---|---|
| Source | One configuration repository per user. The user names it in the profile. It starts empty and new. The old skills are not taken over as they are. |
| Layout | `argus.yaml`, `AGENTS.md`, `skills/<name>/SKILL.md`, `tools/claude/settings.json` with its `hooks/`, `tools/codex/config.toml`, `decisions/`, `docs/decisions/` and `pipeline/<name>.yaml`. The engine does not run the pipeline files yet. |
| Skills | The Agent Skills format. Argus metadata sits under `metadata` with the prefix `argus-`: paths, tags and the CI job. No MCP server. |
| Reading | Through the GitHub API with the token of the user. One archive per commit. No git on the server. |
| Candidates | The tags and the head of the default branch. The head is marked untagged. |
| Identity of a state | The commit SHA. A tag that moves is a new candidate. |
| Checking | Every state is checked in full. An invalid state is stored with its problems and can never be activated. |
| Activation | The owner activates one state. It stays active until the owner activates another one or rolls back. Each run stores the commit that was active. |
| Loosening | A change that loosens sandbox, permissions or hooks is shown apart and confirmed apart. A rollback needs the same confirmation. |
| Hooks | Supported from the first version. The owner needs them to tell sessions when to report back or ask, and to enforce rules. Every change of a hook or a hook script is a loosening change. |
| Floor | A fixed floor in the runner that the repository cannot switch off: sandbox on and failing closed, no command outside the sandbox, no access to keys and credentials, no hooks from the working tree of a target repository. |
| Target repositories | They carry their own conventions in `AGENTS.md` and `.agents/skills/`. There is no switch per repository. |
| Decision records | They become files in `docs/decisions/` of the repository they belong to. The database keeps an index. |

What exists now:

- The user names the repository in the profile. Argus checks it every 5 minutes and on request.
- It validates and stores every candidate state with its files and skills. It shows the diff between the active state and a candidate.
- The user activates a state or rolls back. Loosening changes need their own confirmation. The history records who did it.
- A run stores the commit of the active state.
- A job names the active state. The runner downloads the bundle by its hash, verifies it, installs the skills and the `AGENTS.md` (as `CLAUDE.md`) into the configuration directory of the sessions, and runs the session inside the floor. Hooks run from a content addressed copy and only when their hash matches. Sessions at the same time on one device share one installed state.
- The server indexes the knowledge of each target repository: `AGENTS.md`, `CLAUDE.md`, the link `.claude/skills`, the skills under `.agents/skills` and `docs/concept.md`. The user guide is `docs/user/2.guides/5.repository-knowledge.md`.
- The app searches the skills of the active state and of every repository in the Knowledge view.
- The button Prepare this repository makes a ready slice that adds the missing files. Argus never adds them by itself.

What follows:

1. Briefs name skills and decision records per slice. A session reads a repository skill as a file that the brief names.
2. Decision records and the concept become files.

Repository knowledge, as built:

- Argus reads the head of the default branch with one tree call and an ETag. It reads a file only when its blob changed. It reads on adding a repository, after a merge by Argus, every 15 minutes and on a button.
- A skill of a repository is checked like a global one but gently: a skill with an error is indexed with its problem and never used. A symbolic link is never followed.
- A pull request that adds or changes files in `.claude/` or `.agents/` without the plan naming them turns the pre-check red. The prepare item names exactly its files.
- The index holds the blob and the text of `docs/concept.md`. The Concept page shows the text, and an accepted concept change compares its base blob with it. The plan brief holds no text of the file.

A job carries the state that was active when the server built it, so a device never runs a state that is older than that. Not decided: whether the active state is shown per device.

## Owner rules

Asked for by the owner on 2026-12-07: Argus needs one place for rules that hold everywhere.
Today such rules live in a baseline file, skills and hooks of the owner's own setup. Argus replaces that.

- A rule has a scope: global, one repository, or one step type.
- A rule has one of three forms, in this order of preference:
  1. Enforced in code. Argus itself does it or refuses the violation. No agent can forget it.
  2. Checked in code. A pre-check turns red when the diff or the commits break it.
  3. Text in the brief. Only for what code cannot check. It reaches only the steps it matches.
- The rules live with the other definitions in the configuration repository, see Backlog. Argus loads them by release.
- The web app lists the active rules and shows for each how it is enforced.
- No rule text is loaded into every session. This keeps principle 3.

First rules, stated by the owner on 2026-12-07. All three are enforceable in code:

| Rule | Form | Where |
|---|---|---|
| Commits carry only the owner's name. No co-author trailer, no generated-with line. | Enforced | The runner sets the git identity from a setting and refuses to push a commit with such a trailer. |
| Every commit is signed off. | Enforced | The runner adds or requires `Signed-off-by`. The server puts it into the squash commit. |
| Every commit is cryptographically signed. | Enforced | Every commit of a pull request is signed by the runner with the key of the profile of the repository, or the first key of the device. The squash commit on the default branch is signed by GitHub. |
| Pull requests are squash merged. | Enforced | The merge method is a setting, default squash. |
| A session never takes settings or hooks from the working tree of a repository. | Enforced | The session runs with the setting source `user` only. The runner passes `CLAUDE.md` and `AGENTS.md` of the start commit as system prompt text, so the instructions of the repository still apply. |
| Nothing at GitHub shows that Argus is used. | Enforced | No text Argus writes names the tool: not a branch, a commit, a pull request title or body, a comment or a label. The work item id lives only in the database. Text of a session or of the owner is theirs, so a repository about Argus itself may use the word. |
| Branches are named `<type>/<slug>`. | Enforced | The type is one of feat, fix, docs, refactor, test, chore, ci, build, perf, style. The slug is 3 to 50 characters of a-z, 0-9 and `-`. The plan names both per slice, the owner edits them at the gate. A ready slice gets the type from the owner and the slug from the title. The server picks a free name, with `-2`, `-3` up to `-20` on a clash, and never reuses a branch that exists. |
| Commits and pull request titles are Conventional Commits. | Enforced | `type(scope)!: subject`, at most 72 characters, no final period. The brief tells the session. The runner refuses to push a commit that breaks it and the pre-check turns red for one that arrives otherwise. The pull request title is built from the type and the title of the slice. The squash subject is that title and `(#n)`, the body is the first paragraph of the description and the sign-off. |

Rules about language and about the text of pull requests, stated by the owner on 2026-12-08:

| Rule | Form | Where |
|---|---|---|
| Every text addressed to the owner is in the owner's language. | Enforced and text in the brief | The server sends its own sentences as a key with parameters. The web app renders them in the language of the switch and falls back to the stored English text. A text a session writes for the owner, such as the summary of a plan, a question, an option or a review finding, is in the language of the owner setting. The briefs name the language. The web app sets it when the owner switches the language, the default is `ARGUS_DEFAULT_LOCALE`. |
| Everything for the repository or GitHub is English. | Text in the brief | Code, comments, commit messages, branch slugs, pull request titles and bodies. This includes the title, description and acceptance criteria of a slice, because they become the pull request. Each slice has an optional `summary` in the owner's language for the gate and the work item. It is never sent to GitHub. |
| Every repository keeps `docs/user/` for user documentation, `docs/decisions/` for decision records and `docs/concept.md` for the concept. | Text in the brief | Nothing else sits directly in `docs/`. |
| Texts for GitHub say what changes and why. | Enforced and text in the brief | No tour of the repository, no file list, no restated task, no note on process or tool. Short active sentences of at most 20 words, no filler. The description of a pull request keeps at most 8 lines and 600 characters, cut at a sentence end. The pull request shows at most 5 acceptance criteria. A commit body has at most 5 lines. |

Not built yet. Today the runner commits as "Argus" without a sign-off and without a signature, and the server squashes without a sign-off.

Decided by the owner on 2026-12-07: every commit carries a signature and a sign-off, also every commit inside a pull request. The squash commit alone is not enough.

- The session runs in a sandbox without any signing key. That stays.
- After the session the runner re-creates the commits of the session with the identity of the profile of the repository, a sign-off and a signature, and pushes those. The content of each commit stays the same.
- The signing keys belong to the device. A generated key is created at enrolment. The owner registers the public part at GitHub as a signing key of the account that owns the identity, by hand or with the button of the app.
- The runner refuses to push when it cannot sign.
- A pre-check on the pull request turns red for a commit without a verified signature or without a sign-off, so a push from elsewhere cannot slip through.

## Backlog

### Modular intake

Asked for by the owner on 2026-12-07. Not first in line, but every change to intake keeps it in mind.

Work reaches Argus from several sources. Each source is a small adapter behind one intake interface, so a new source needs no change to the pipeline.

| Source | Example | Trust |
|---|---|---|
| Owner, worked out | The form in the web app | Trusted |
| Owner, short idea | A line sent to a Telegram bot, a voice note, the chat | Trusted, but incomplete |
| Outside | A GitHub issue by a stranger | Untrusted text |
| Agent | A proposal a session made with `argus propose`, for example a new rule or work in another repository | Untrusted text |

- Every source produces the same thing: an intake entry with the source, the author, the raw text and the trust level.
- A triage step, an agent, looks at each entry first: is it a duplicate, which repository does it belong to, how large is it, what is unclear. It writes an assessment and a suggestion.
- The owner then decides on one inbox card: accept as a work item, work it out further in the chat, park it, or drop it.
- Nothing from an untrusted source is ever acted on before the owner decided. Triage reads such text as data.
- The intake by chat below is one of these adapters.

### Intake by chat and by voice

Asked for by the owner on 2026-12-07. This is the intake and grill step of stage 2.

- The owner drops in an idea as free text or by voice, the way one writes to an assistant.
- An agent works the idea out and discusses it with the owner in a chat until the plan is clear.
- The result is a work item with a plan. The form stays as the direct way.
- Open: whether the chat runs as sessions on a device like every other step, and how a chat turn maps to a run with a budget.
- Dictation into the text fields of the web app exists already. It uses the speech recognition of the browser.

### Concept change proposals from other steps

Asked for by the owner on 2026-12-08. Not first in line.

The plan step may propose a change to the concept document of a repository, and the owner decides on it at the plan gate. Other steps see the same need.

- Later any step may propose a concept change, for example the review step when a change makes the concept wrong, or the implement step when it finds that the concept does not match the code.
- A proposal has a reason and the full new text, as the plan step's has. It stores the hash of the concept the session read.
- The owner decides on every proposal, apart from the result of the step. It becomes a card or a part of an existing gate.
- No session writes the concept. The write happens in the same transaction as the owner's decision, with an audit entry.
- Open: where a proposal of a step without a gate shows, and how several open proposals for one concept are merged or ordered.

### ADRs as files in the repository

Asked for by the owner on 2026-12-08. Out of scope of the first ADR change.

- Accepted ADRs live in Argus. Later a work item exports them as Markdown files to `docs/decisions` of the repository, one file per record, so they travel with the code.
- The export goes through a pull request like any other change. No session writes the records.
- Open: whether the files or Argus win when both change, and how superseded and rejected records show up in the files.

### Linked GitHub account

Idea of the owner from 2026-12-07. Last in the backlog, concept only.

- Decided on 2026-12-08: access always runs in the name of the user. With a personal access token in the profile and with Sign in with GitHub, an OAuth app, this is built. An OIDC user cannot link a GitHub account.
- Argus then acts with the token from the login: it commits, pushes, opens and merges pull requests in the owner's name.
- Argus can follow work outside the connected repositories, for example a pull request the owner opened in an open source project: review comments, CI results and requests for changes become inbox cards or work items.
- Notifications are a second source: the notification API of the linked account, or GitHub mails forwarded to Argus.
- Open: how a user token signs a commit, how far the scope of such a token may reach, and how text from strangers in foreign repositories stays untrusted.

### Pipeline definition from a configuration repository

Decided by the owner on 2026-12-07. Not built yet.

- Argus becomes the generic executor. It no longer knows a fixed pipeline.
- One configuration repository is the source for all repositories. It holds the definition as YAML.
- An agent edits the definition there, pushes and releases it. Argus loads a release, never a moving branch.
- The web app shows the active version. It does not edit the definition.
- Every run stores the version it ran with, so cost and rework rate are comparable per version.
- The guarantees stay in code and no definition can switch them off: merge only with an approve verdict and green CI on the head commit, budgets, repository scope.

Order of work:

1. Step definitions from the repository: brief template, model, token budget and allowed tools per step type. The order of the steps stays fixed. This replaces `ARGUS_MODEL_IMPLEMENT`, `ARGUS_MODEL_REVIEW` and the briefs in code.
2. Steps and transitions from the repository. This rebuilds the scheduler.

Step 1 starts after the first real run of the static pipeline.

## Open points

1. Whether rework continues the implement session or starts a fresh one. This needs measurement.
2. Answered by `scripts/probe-headless.sh` on 2026-12-07: a headless session never hangs on a prompt. Project `permissions.allow` rules are ignored in a folder nobody trusted, deny rules and the sandbox still apply. The runner passes all settings with `--settings` and the flags `--permission-mode acceptEdits --permission-prompts none`, with the sandbox enabled and `git push` denied. Not verified yet: the sandbox behaviour in a real runner session.
3. Answered by the same probe: the weekly limit is in the stream as `rate_limit_event`, field `rate_limit_info.unifiedWindows.seven_day.utilization` with `resetsAt`. The runner does not read it yet.
4. Answered by the same probe: cache writes live 1 hour. A fresh session loads about 19,000 tokens.
5. Backup and restore of the database, because knowledge lives only in Argus.
6. The claims Argus trusts from Keycloak and how the single owner account is bound.

## Glossary

Fixed by the owner on 2026-12-07. Code, texts and documentation use these words in this sense only.

| Word | Meaning |
|---|---|
| Runner | The Argus service on a device. It fetches jobs, starts sessions and pushes their work. |
| Session | One run of the AI CLI, for example one `claude` process. One step is one session. |
| Agent | A subagent inside a session. Argus does not start agents itself. |

Older parts of this document still say "agent" where they mean a session, for example in the pipeline table and in "Agent CLI". They are read in the sense above and get reworded with the documentation.

## Terms

The owner runs the unmodified `claude` binary under their own subscription login on their own devices.
Anthropic's documentation allows that login for an end user.
It does not address a tool that starts the binary on the user's behalf.
The owner accepted this on 2026-12-07.
