<div align="center">

# 👁️ Argus

**Run many AI development tasks in parallel and get called only when a human decision is needed.**

[![License: Elastic-2.0](https://img.shields.io/badge/license-Elastic--2.0-blue?style=flat-square)](LICENSE)
[![checks](https://img.shields.io/github/actions/workflow/status/ostendorf-cloud/argus/checks.yaml?branch=main&label=checks&style=flat-square)](https://github.com/ostendorf-cloud/argus/actions/workflows/checks.yaml)

</div>

---

## 🤔 Why

An AI session that holds the state of a task grows large, compacts often and costs most of its money on re-reading context.
Argus moves that state into a database.
A scheduler written in code decides order, merge and budget.
Each pipeline step runs as one fresh, short session with a small brief.
Questions for you arrive as cards in an inbox, never as text in a chat.

## ⚙️ How it works

| Part | What it is |
|---|---|
| Server | `argus-api` with PostgreSQL. Holds all state, runs the scheduler, talks to GitHub. |
| Web app | A Vue app behind nginx, installable as a PWA. Inbox, work items, devices, usage charts. |
| Runner | `argus-runner` on each device. Starts sessions of the `claude` CLI, pushes their commits, reports back. |

The pipeline of a work item: plan, implement, pre-checks, review, rework, merge, then a step that proposes learnings.
Pipelines defined in your configuration repository can change models, add instructions and add own steps.

## 🚀 Quick start

The local trial needs Docker with compose, Go (from `mise install`) and the `claude` CLI.
The runner signs in to it once for its sessions, which use a configuration directory of their own.

```sh
cp .env.example .env         # set the owner token and the token key, see the comments in the file
docker compose up --build    # PostgreSQL, API and web app at http://localhost:8080
scripts/dev-runner.sh        # enrols this machine as a device, signs in, runs the runner
```

An installation has one way to sign in: Sign in with GitHub (an OAuth app), OIDC, or the owner token. The trial uses the owner token.
Log in with it. The web app then asks for the name and the email of your commits and for a GitHub personal access token.
With Sign in with GitHub the identity and the token come from the login, see the [GitHub guide](docs/user/2.guides/3.github.md).
Add a repository and a work item, and watch the pipeline run.
The device that the script enrols must register its signing key at GitHub, see the trial page.
The full walk through is in [docs/user/1.getting-started/1.local-trial.md](docs/user/1.getting-started/1.local-trial.md).

## ✨ Features

- **🧠 Scheduler in code.** No session decides order, merge, repository scope or budget.
- **🗄️ State in PostgreSQL.** A lost session costs one step, never the work item.
- **📥 Inbox with web push.** Questions and budget stops reach you as cards.
- **🔍 Pre-checks in code.** Size, scope, lint suppression and test changes are checked before a review starts.
- **🔒 Sandboxed sessions.** A session has no GitHub credential and cannot push.
- **✍️ Signed commits.** The runner re-creates every commit with your identity, a sign-off and a signature of the device key.
- **💻 Runners without open ports.** A device only makes outgoing connections.
- **📊 Usage per work item.** Tokens, context size and estimated cost per run, step and model.
- **☸️ Self hosting.** Compose for a trial, a Helm chart for Kubernetes.

## 🚧 Status

Stage 1 is under construction and nothing is released yet.
The sandbox behaviour of a real runner session and the Kubernetes chart on a live cluster are not verified yet.
That GitHub shows the signed commits of the runner as verified is not verified yet either.
The checklist for the first run against real GitHub is [First real run](docs/user/1.getting-started/4.first-real-run.md).

## 📚 Documentation

- [Local trial](docs/user/1.getting-started/1.local-trial.md): compose, first login, dev runner, first work item.
- [Concepts](docs/user/1.getting-started/2.concepts.md): runner, session, work item, step, card, pipeline.
- [How Argus compares](docs/user/1.getting-started/3.compare.md): what Argus is and is not, by category of tool.
- [First real run](docs/user/1.getting-started/4.first-real-run.md): a checklist for the first run against real GitHub and the real CLI.
- [Devices](docs/user/2.guides/1.devices.md): install, enrol, doctor, autostart, revoke.
- [Kubernetes](docs/user/2.guides/2.kubernetes.md): the chart, the Secret, Ingress, the token key.
- [GitHub](docs/user/2.guides/3.github.md): your token, pull requests, CI, commit rules.
- [Configuration repository](docs/user/2.guides/4.configuration-repository.md): layout, checks, versions, activation.
- [Repository knowledge](docs/user/2.guides/5.repository-knowledge.md): the files a repository carries, how Argus reads them, prepare, the Knowledge view.
- [Decision records](docs/user/2.guides/6.decision-records.md): records as files, how they get into a repository, what Argus checks.
- [Foreign repositories](docs/user/2.guides/7.foreign-repositories.md): advanced settings, pull request modes, forks.
- [Pipelines](docs/user/2.guides/8.pipelines.md): definitions in the configuration repository and how the engine runs them.
- [Intake](docs/user/2.guides/9.intake.md): take work from a script, a tracker or GitHub issues.
- [Backup and restore](docs/user/2.guides/10.backup-and-restore.md): what holds state, the token key, dump and restore.
- [Configuration](docs/user/3.reference/1.configuration.md): every environment variable of the server.
- [Runner CLI](docs/user/3.reference/2.runner-cli.md): every command of `argus-runner` and `argus`.
- [Security](docs/user/3.reference/3.security.md): what a session can reach and what is verified.
- [Versions](docs/user/3.reference/4.versions.md): which runner works with which server.
- [Upgrading](docs/user/3.reference/5.upgrading.md): what an operator does when the runner protocol changes.
- [Operations](docs/user/3.reference/6.operations.md): health routes, shutdown, logs, metrics and the database pool.
- [Troubleshooting](docs/user/3.reference/7.troubleshooting.md): the error texts of the start and the first run, with cause and fix.

## 🤝 Contributing

Issues are welcome.
There is no contribution guide yet.

The workflows run on GitHub's `ubuntu-latest` runners.
The optional repository variable `CI_RUNNER` replaces that label, for example with the label of a self-hosted runner.
Without the variable nothing changes.
Pull requests from forks always run on the hosted runners.
A self-hosted runner should only serve repositories whose contributors you trust.
Requiring approval for workflow runs of outside contributors is a repository setting worth turning on.
A self-hosted Linux runner needs `sudo`, `git`, `curl` and Docker.
The jobs install a C compiler when it is missing.
The macOS job of the runner tests is commented out in `.github/workflows/checks.yaml`.
The comment there says how to turn it on.

## 📄 License

[Elastic License 2.0](LICENSE)
