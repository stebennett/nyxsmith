# Local Agent Orchestrator — Product Requirements Document

**Version:** 1.0  
**Date:** 21 December 2026  
**Status:** MVP specification; technical integration to be validated in Phase 0  
**Audience:** Engineering agents implementing the product

## 1. Product vision

Build a personal, local software delivery platform that enables a human driver to turn an idea, feature or bug into a merged code change through a coordinated team of AI agents. The driver interacts with a dedicated web application, manages work on a Kanban board, collaborates with agents when required, and retains control over what is built and released.

The product is a software delivery orchestrator. It owns work scheduling, workflow transitions, agent coordination, isolation, approval gates and recovery. It delegates the actual coding-agent loop to supported execution runtimes, initially using the driver's existing ChatGPT and Claude subscriptions. The driver must not need to interact with a separate terminal-based agent interface.

The target is a single user running the application on their Mac against one GitHub repository per project instance. Multiple projects may run concurrently. No application account or login is required for local use. Authentication with GitHub and the AI providers is still required.

### Product goals

- Reduce the driver's involvement in routine planning, implementation and review while retaining human control over requirements and release.
- Provide a single place to see the backlog, active work, agent ownership, blocking questions, review findings, CI and PRs.
- Deliver small, independently understandable changes, using continuous integration practices and test-driven development (TDD).
- Run multiple work items concurrently without agents overwriting each other's work or allowing branches to drift indefinitely.
- Recover work automatically after application restarts, temporary provider failures and subscription limits.
- Retain the backlog in GitHub Issues independently of the orchestrator.
- Allow different agent runtimes and models to be configured without redesigning the delivery workflow.

### Non-goals for the MVP

- Multi-user authentication, roles, team collaboration, remote access, distributed workers or Kubernetes.
- Windows or Linux support, mobile clients, local model hosting or usage-based API integrations (including OpenRouter).
- Deployment, publishing releases, production operations, or triggering deployment pipelines intentionally. Repository workflows that deploy on merge are outside this product's control and must be disclosed during project setup.
- Application preview/dev-server hosting, IDE replacement, advanced merge queues hosted by the application, or an external issue tracker integration.
- A general-purpose low-code workflow builder or arbitrary new workflow stages. Agent definitions are configurable; the delivery workflow is fixed for the MVP.

## 2. Product decisions and authority boundaries

| Concern | Decision |
| --- | --- |
| Backlog authority | GitHub Issues, including title, problem/requirements, acceptance criteria, priority/type labels, issue lifecycle and inter-issue dependencies. |
| Operational authority | One local SQLite database per project: workflow stage, owner, subtasks, scheduling, run state, findings, approvals, conversations, checkpoints, local references to remote objects and events. |
| Source code authority | Git repository and corresponding GitHub branches. |
| PR/CI authority | GitHub: PR head/base, state, merges, status checks, repository rules. |
| Agent configuration authority | Repository-owned YAML/Markdown files, editable in the UI. |
| Agent execution | Subscription-authenticated native coding agents; ACP is the preferred integration to validate. Native provider adapters are permissible if ACP does not meet requirements. |
| Human gates | Explicit refinement approval; explicit movement of a review-ready card to Release. Clarification and exceptional intervention are separate from routine stage approval. |
| Release | Merge the approved PR(s) into the configured target branch. |
| Loop bound | Default maximum of three complete autonomous review passes per build episode. |
| Subscription exhaustion | Pause/queue affected work until the configured provider is available. No provider fallback, API-key fallback or automatic additional spending. |

GitHub Issues is the authoritative backlog; SQLite may cache issue fields for rendering and recovery, but is not a second independently editable backlog. GitHub is not the source of truth for detailed delivery state or human approvals. An issue being closed, labelled or commented on in GitHub must never be interpreted as a release approval.

## 3. Project setup and runtime

**FR-01 — Project context.** Start the orchestrator with a local Git checkout, a GitHub repository and target branch (default: the repository default branch). The initial launcher may be a macOS application or command that opens the local web interface; all subsequent agent, backlog, Git, review and release activities must be available through the web interface. Validate that the checkout and selected GitHub repository refer to the intended remote; show configuration errors before work is scheduled.

**FR-02 — Local operation.** Bind HTTP to loopback by default and allocate a usable port if another project is running. Enforce same-origin requests and CSRF protection on mutating routes. No user login is required; do not expose a remotely accessible unauthenticated server. Use one authoritative orchestrator per project/repository and prevent a second instance from dispatching the same work. Multiple distinct projects can run independently.

**FR-03 — Connections.** A Settings screen provides GitHub, Codex and Claude connection status, model choices where available, sign-in/re-authentication and diagnostics. Launch supported native browser/device authorization flows from the UI. Permit reuse of existing native sign-ins; no separate CLI interaction should be required, including a first-run connection flow. If a provider requires an interactive step, it must be achievable through the app or provider's browser flow. Verify this in Phase 0; report a setup blocker rather than silently requiring a terminal or bypassing authentication.

**FR-04 — Subscription billing.** Validate that selected execution is using a supported subscription authentication mode. Do not substitute API credentials from the host environment, inject unauthorised subscription tokens into model APIs, enable paid overage or switch providers automatically. Detect and expose rate-limit/account exhaustion using the runner's supported signals; if a reset deadline is known, persist it and wait until it passes; otherwise back off with bounded retries. Credentials and refresh tokens remain in the native provider store or macOS Keychain. Where the provider has an independent paid-overage setting, the setup flow must explain that the driver must disable it and verify the setting where a supported interface exposes it. If subscription-only behaviour cannot be established, surface the limitation before enabling that runner.

## 4. Backlog and GitHub integration

**FR-05 — Issues as cards.** Each primary card represents exactly one GitHub issue, uniquely referenced by stable repository and issue IDs (display as `#123`). Import existing open issues in the configured repository and classify previously unseen issues as Backlog. Exclude PRs from the Issues API results. The driver can create, edit, prioritise, search and filter cards via the harness; those edits write through to GitHub. An issue created externally appears in the board after synchronisation. Importing or creating an issue does not start agent work automatically.

**FR-06 — Requirements.** The issue body contains the problem, refined requirements and acceptance criteria in Markdown. Preserve user-authored content and unrelated labels/comments. Refinement changes must be reviewable before approval. On approval, save the approved requirements to the GitHub issue and persist a local immutable snapshot, its content hash and the remote revision observed. If remote persistence fails, the issue is not considered approved or eligible to run. Store approved specification revisions so later edits are auditable.

**FR-07 — Priority and dependency management.** Use configurable GitHub labels for type and priority (initial defaults: bug, feature, chore; high, normal, low priority). An issue without a recognised priority defaults to normal. Use GitHub's issue dependency relationships for dependencies between main cards. The scheduler considers these dependencies before dispatching; do not interpret textual mentions as dependencies. Display blockers and detect circular dependencies before writing a new edge or dispatching work. Imported cycles are flagged and their affected work held until resolved. For a dependency managed by this orchestrator, completion means its required PRs are merged and its issue is closed as completed. An external dependency may be satisfied by GitHub completion or an explicit recorded driver resolution; a cancelled/not-planned issue is not automatically a satisfied dependency. Unavailable external dependency information blocks dispatch.

**FR-08 — Synchronisation.** Synchronise on startup, on demand, and through periodic incremental polling appropriate to a localhost application. Respect pagination, rate limits, server retry instructions, conditional requests and backoff. A webhook integration is not required. Show last successful sync and connection errors. When disconnected, preserve the cached board and local history, but do not claim a remote edit, issue creation or merge succeeded, or begin a new build/release based on unverified GitHub state. Refresh issue and PR state immediately before consequential transitions.

**FR-09 — External edits and closure.** Detect changed approved requirements (including acceptance criteria) and dependency changes during synchronisation. Pause affected work at a safe boundary, highlight changes, and require refinement approval for material scope changes. Priority/label changes that do not affect requirements need no new approval. If an issue is closed externally while active, stop scheduling it and flag the external action for reconciliation; do not discard a worktree or close a PR automatically. An externally reopened issue is again eligible for refinement but does not silently reuse an old release approval. Before updating an issue, compare the latest remote version with the revision edited in the app; surface conflicting edits for reconciliation rather than silently overwrite changed text. Reconcile ambiguous/failed writes by reading the remote object before retrying.

**FR-10 — Completion.** Link every associated PR to its issue and display links within the card. Do not use an issue-closing keyword for an intermediate stacked PR. After all required PRs are confirmed merged, close the primary issue as completed, unless GitHub has already done so. If issue closure fails, keep the card in Release with a recoverable `merged; issue closure pending` status. Reconcile PRs merged externally and make it clear the merge occurred outside the harness; do not represent it as a driver-approved release. Do not duplicate PR creation during retries or restart.

## 5. Kanban and work lifecycle

The board has seven columns. Column represents the delivery stage; an independent status and assigned actor represent who needs to act. Moving a card is a domain action validated by the workflow engine, not an arbitrary edit of its stage.

| Column | Behaviour |
| --- | --- |
| Backlog | Open GitHub issues not yet in refinement; select a card to refine. |
| Refine | Driver and Refiner interact. Wait for the driver's explicit approval. |
| Plan | Approved card queues or runs with Planner. |
| Implement | Implementer performs work and TDD; orchestrator pushes its assigned branch. |
| Review | Reviewer assesses; cycles back autonomously as needed. After acceptance, card is assigned to driver for pre-release review. |
| Release | Driver's move authorises the reviewed change set; Release agent coordinates guarded merge(s). |
| Done | All required merges confirmed and issue completed. |

```mermaid
flowchart TD
  B[Backlog] --> F[Refine]
  F -->|Driver approves| P[Plan]
  P --> I[Implement]
  I --> R[Review]
  R -->|Material plan change| P
  R -->|Blocking finding| I
  R -->|Accepted, CI passes| H[Review: driver]
  R -->|Review limit or clarification| E[Paused: driver]
  E -->|Guidance and resume| R
  H -->|Driver moves to Release| L[Release]
  H -->|Changes requested| I
  L -->|Merge and close issue| D[Done]
  L -->|Changed reviewable content| R
```

**FR-11 — State machine.** Persist every transition, including previous/new stage, reason, actor, timestamp, specification revision and relevant run or PR references. Stage changes occur only through valid commands or validated agent results. Keep assignment distinct from stage: Driver, Refiner, Planner, Implementer, Reviewer, Release agent, or scheduler as applicable. Statuses include queued, running, waiting for dependency, waiting for CI, waiting for driver, waiting for provider, paused, recovering, failed, complete and cancelled. A blocked card stays in its current stage with the reason visible. No automatic advancement from Refine to Plan or Review to Release without the corresponding recorded driver approval.

**FR-12 — Driver actions.** Support new issue, start/refine, approve refinement, submit feedback, answer questions, pause, resume, cancel/archive (with explicit GitHub issue closure when requested), reprioritise, refresh/synchronise, and move to release. A pause stops future scheduling and safely interrupts or drains the current run; resume/retry continues at a reconciled checkpoint. Cancellation must retain history and must not silently destroy or merge code. A driver can request changes in human review, which routes back to implementation or refinement if scope has changed. The UI must explain why a move is disallowed.

## 6. Agent definitions and collaboration

**FR-13 — Five initial roles.** Role definitions are reusable. Each card gets the relevant role-specific sessions/instances; a different card must not inherit another card's private working context. Preferences are configurable per role and repository. Agents do not choose their own workflow transitions or schedule unbounded additional agents.

| Role | Interaction | Required output | Permission boundary |
| --- | --- | --- | --- |
| Refiner | Driver conversation | Requirements, acceptance criteria, scope, dependency/subtask proposal | Read repository; no application source changes |
| Planner | Autonomous | Technical approach, affected areas, risks, implementation task graph, test plan and PR strategy | Read-only source; plan output via harness |
| Implementer | Autonomous, with exceptional driver input | TDD evidence, commits, test results, completed subtasks and handoff summary | Write only assigned worktree and local commits to its branch; permitted build/test commands; remote pushes via orchestrator; no merge authority |
| Reviewer | Autonomous, independent context; driver chat when needed | Severity-classified findings with file/line evidence, disposition and verdict tied to reviewed commit(s) | Read source/diff and run allowed checks; no production source edits or merge authority |
| Release | Autonomous after driver action | Reconciliation of approved PR set, merge outcomes and release summary | Requests guarded GitHub operations from orchestrator; no unrestricted main-branch writes |

**FR-14 — Interactive refinement.** A conversational interface lets the driver describe the problem, answer questions, request alternatives and iterate on a requirements document. Cover intent, scope, constraints, acceptance criteria and dependencies proportionate to the work. For larger features propose small implementable increments, dependencies and options for splitting into independent main tickets or internal subtasks. Only the driver can approve the main ticket. If the driver chooses multiple independently releasable main tickets, each is a GitHub issue with its own approval lifecycle. Internal subtasks are delegated to the Implementer and never require separate driver approval.

**FR-15 — Planning.** After refinement approval and dependency eligibility, produce a structured plan tied to the requirements snapshot and current base commit. Include architecture/constraints, tests to write, ordered subtasks and their dependencies, affected code areas (for overlap scheduling) and whether a single PR or stack is appropriate. The plan is internal; no routine human approval. A material change to design/approach re-enters Plan; a small implementation fix returns directly to Implement. A material requirements change returns to Refine for human approval.

**FR-16 — Implementation and TDD.** Implement in small increments using red–green–refactor: add a meaningful failing test before the corresponding behaviour change where feasible, observe its failure, make it pass, then refactor while preserving passing tests. Record commands, exit codes, evidence and commits. Run project-specified tests and linting before handing off. The orchestrator pushes verified worktree commits to the assigned remote branch and starts/observes remote CI. For non-behavioural changes or an exceptional case where a red test is infeasible, explicitly describe the reason and alternative validation for reviewer assessment; never fabricate TDD evidence. Respect project and role practices, existing repository conventions and instruction files such as `AGENTS.md` or `CLAUDE.md`. Keep scope within approved requirements. Produce a summary including changes, tests, risks and issues requiring reviewer attention.

**FR-17 — Independent review and convergence.** Reviewer receives the approved requirements, plan, implementation diff and evidence; inspect the real code and test results independently. Review correctness, acceptance criteria, regressions, TDD, security, architectural fit, maintainability and unnecessary complexity. Classify findings:

| Severity | Effect |
| --- | --- |
| Blocking | Must be resolved before progression to driver review. |
| Recommendation | Address when proportionate; does not block progression on its own. |
| Nit | Optional; record without blocking. |
| Out of scope | Record as a potential separate issue; driver can choose to create it from the card. |

Findings have stable IDs, evidence, disposition (open, addressed, challenged, accepted/withdrawn, deferred) and rationale. Implementer can challenge a finding; Reviewer must explicitly resolve the challenge or maintain the blocking finding with reasoning. Reuse prior findings and avoid inventing alternate nits solely to prolong the loop. The loop passes when all blocking findings are resolved/withdrawn, acceptance criteria are met and configured quality gates pass. CI failures are actionable findings routed to implementation for repair (infrastructure-only failures may be retried); they cannot be represented as a successful review. If a repo has no configured PR CI, surface that clearly and require the driver to explicitly configure local checks as its quality gate during setup, without overriding rules enforced by GitHub. Three complete autonomous review passes is the default; persist the counter to prevent restart reset. Transient failures or an interrupted pass do not consume a completed review pass. After three passes with unresolved blockers, pause and assign to the driver with a concise disagreement summary. The driver can chat with Reviewer and/or Implementer, give guidance, and explicitly resume a new bounded episode; record the new episode. The driver cannot route a card with unresolved blockers directly to release.

**FR-18 — Agent communication.** Handoffs and findings are structured, persisted artefacts, not merely conversational free text. Agents communicate through the orchestrator's card-scoped messaging and tool contract (MCP is the proposed implementation). The harness validates role outputs against schemas before acting. Example review response fields: run ID, reviewed head SHA(s), verdict, findings with stable ID/severity/evidence/resolution, checks performed, next suggested action. Invalid responses are retried within a bounded policy or escalated. The Reviewer sees the relevant findings/responses and can request focused clarification from the Implementer; it does not need the full private internal reasoning chain. Persist user-visible agent messages, decisions, tool activity summaries and evidence; do not require hidden model reasoning. Agent text, issue content, logs and code are untrusted input; only explicit validated operations can control workflow or authorise a merge.

**FR-19 — Clarification and escalation.** Any role may raise a structured blocking question. Surface it prominently, set assignment to Driver, and release the active execution slot when safely paused. The driver can respond in context, optionally open a different role's session on the same card, and resume without losing previous work. No routine human input required within the autonomous build loop.

## 7. Scheduling, isolation and Git

**FR-20 — Durable scheduler.** Queue only approved eligible work, respect dependency ordering and priority, and dispatch using configurable limits. Default: two concurrently active build cards per project and one merge in flight per repository; paused, review-waiting and dependency-blocked cards do not consume execution slots. Support a per-run timeout, retry limits/backoff, cancellation and visible queue reasons. Prevent starvation of normal/low priority work with aging or oldest-first scheduling within priority. If a provider is unavailable, only work assigned to that provider waits; jobs on another explicitly configured provider may continue. Acquire required scheduling and workspace leases atomically or in a fixed order; release execution slots while waiting on dependencies and never hold a merge lease during an indefinite human/provider wait. For multiple projects, share a lightweight provider-level cooldown/concurrency guard so an exhausted subscription is not hammered by independent instances. This is coordination metadata, not a shared backlog.

**FR-21 — Dependency graph and subtasks.** Maintain a directed acyclic graph for internal implementation subtasks. The planner/refiner propose ordering, the orchestrator validates it, and Implementer receives only eligible subtasks. Subtasks can belong to multiple PR units but are not ordinary GitHub issues unless promoted into new main tickets by the driver. Reject cycles and display why a node is blocked. One active writer per worktree at a time; implementation subtasks targeting the same branch execute sequentially. Work on distinct eligible cards/branches may run concurrently. The scheduler should conservatively avoid simultaneous implementation where known planned file/module areas overlap; use plan hints, not guarantees, and permit independent work when appropriate. If unexpected overlap occurs, sync and reconcile rather than rewriting another card's branch.

**FR-22 — Workspace lifecycle.** On eligible build start, fetch the configured target, create a uniquely identifiable topic branch and isolated Git worktree rooted outside the driver's checkout. Plan, Implement and Review all operate against the card's designated workspace/revision. Preserve the driver's existing unstaged and untracked changes; never reset their checkout. Agents cannot edit another card, the canonical checkout, or the target branch. The orchestrator owns remote push/merge operations, with branch-scoped push validation, and keeps remote credentials inaccessible to untrusted agent subprocesses where supported. Use actual filesystem/process and Git permission restrictions; validate the isolation boundary in Phase 0. Keep worktrees and recoverable local changes while paused or failed; remove them only after verified safe completion or explicit cleanup. Git worktrees isolate branches, not all filesystem access: enforce runner permission/sandbox boundaries independently. Use separate working directories for distinct stack units when concurrency is allowed; do not let two workers write the same branch.

**FR-23 — Drift and sync.** Fetch/check the target before planning and between agent passes, and after merges into the target. Sync at safe checkpoints only; never rebase while an agent is modifying a worktree. A card exposes branch freshness and **Sync branch** action, with conflict resolution delegated to the Implementer where safe. Default strategy: clean rebase of orchestrator-owned topic branches with lease-protected pushes; respect repo policy, fall back to a configured allowed merge-from-base workflow if required. Unexpected remote head changes must be reconciled before any push. Conflicts get an automated resolution attempt and required tests/review; unresolved conflicts pause for the driver. Re-run required CI against the resulting PR revision. If the reviewable change content changes, invalidate prior human/agent acceptance and re-enter review; if requirements change, re-enter refinement. Do not treat a successful fetch as proof of branch freshness at merge time.

## 8. Pull requests and release

**FR-24 — Draft PRs.** Create the draft PR at work start as soon as the branch has an eligible pushed commit; until then display `PR pending`. Do not create an artificial source change just to open a PR. Reuse existing matching PRs on recovery and link them to the primary issue. A PR description contains issue reference, motivation, scope, acceptance criteria, validation and relevant limitations; refresh it as the implementation evolves. Keep drafts while building. Mark ready for review when the independent reviewer accepts and required CI passes. Validate project plan/repository capability for draft PRs at setup; where unsupported, block setup and offer an explicit per-project opt-in to an ordinary PR with local draft/build status. Do not silently substitute an ordinary PR.

**FR-25 — Stacked PRs.** A large main ticket may have an ordered set of smaller PRs with explicit base/head relations. The plan defines the split; each PR should be reviewable and safe to merge on its own, and the final review shows the whole stack and its aggregate behaviour. Each PR requires reviewer acceptance, and applicable CI must pass. The driver approves the entire required PR set in one release action. No intermediate automatic merge before the driver's approval. After approval, merge in dependency order. After each parent merge, retarget and rebase descendants as needed to match the intended dependency chain (including when squash/rebase merge changes ancestry); rerun checks and verify the reviewable patch against the approved set. If mechanical sync is clean, the reviewable code is demonstrably unchanged and review/CI revalidation passes, the recorded approval can carry forward to the verified new revision. If equivalence cannot be established, any reviewable code changes or a conflict requires manual resolution, stop remaining merges and return to Review for fresh approval. Intermediate successful merges are recorded, not undone automatically. Resume remaining PRs without repeating completed merges. The whole issue closes only after every required PR is merged.

**FR-26 — Pre-release human gate.** In Review, make the specification, plan, change summary, diffs, PR links, test evidence, findings and CI accessible in the harness. Assign the card to Driver after reviewer acceptance and CI success. Notify/mention the driver on the PR where appropriate; GitHub notifications are a convenience only. The driver moves the card to Release or uses the equivalent release action, which records explicit approval of the exact requirements revision and reviewed PR set (head SHA, base and patch identity). No additional approval is required if this revision remains valid and merge rules allow it. GitHub-native review approval is not required by the product's own gate (authors cannot approve their own PRs), but repository-required approvals and checks remain mandatory and must not be bypassed.

**FR-27 — Guarded merge.** Release role coordinates preparation and calls a restricted orchestrator merge operation. The orchestrator, not a model's free text, enforces all release conditions: recorded driver approval; current matching specification and valid reviewer verdict; correct PR identity and expected head SHA; required dependencies complete; required successful CI for the current revision; current mergeability and repository protections; no unresolved blockers; and one active merge for the target repository. Respect the configured/repository-allowed merge method (default: squash if permitted). Verify the remote head at merge using GitHub's expected-head-SHA guard where supported. Re-fetch and reconcile if the target or head changes; do not bypass protected branches, force a merge or push directly to the target. Material code changes require renewed review and driver approval. Unchanged mechanical retarget/rebase requires equivalent patch validation and fresh CI/reviewer acceptance before merge. If repository protections require an external review, display the exact blocking requirement; do not pretend local approval satisfies it. Persist merge outcome and resulting commit, close issue when appropriate and move card to Done only when completion is verified. Release never initiates deployment explicitly.

## 9. Dedicated web application

**FR-28 — Kanban board.** Display project/repository, sync and provider status, columns from Section 5, counts, active agent sessions and blocked/waiting work. Cards show issue number/title, type/priority, assigned actor, stage status, relevant dependency blockers, review-loop count, PR/CI indicator and freshness. Provide search and filters for work type, priority, actor, active/waiting/blocked and stage. Distinguish external closure/cancellation from successful delivery. Drag-and-drop where useful; only valid transitions take effect. Buttons and keyboard-accessible equivalents must support all core actions.

**FR-29 — Card detail.** Provide an issue detail view with these sections/tabs: requirements and acceptance criteria; plan/subtasks/dependencies; role-specific conversations; activity/event log; review findings and their dispositions; commits, PRs and diffs; CI/test results and release state. Display blockers, actionable questions and approval actions prominently. Allow a driver to read/answer questions and chat with an applicable role without opening a terminal. Stream public responses, tool summaries and run status with reconnect/replay support. Display raw command output as an optional diagnostic view. Render code/diffs as text, sanitise Markdown and untrusted logs, and link to GitHub for deeper navigation. Support review feedback referencing a finding or a file/line, even when no native GitHub review is submitted.

**FR-30 — Settings and operations.** Configure project/repo, target branch, enabled runners, model/effort, agent instructions, engineering policy, test/lint commands, concurrency, merge settings and provider status. View running and queued jobs, failure causes, cooldown/retry times, and pause/resume/stop actions. Provide a single-driver attention list across the current board. Support project backup/export, diagnostics and restore. Application previews and multi-project overview are deferred.

## 10. Configuration and extensibility

Store version-controlled definitions in a proposed repository path `.harness/`, with a project manifest and Markdown role instructions. The driver may create/edit these files in the harness UI; show the diff and pending Git changes, and support an explicit commit action. Do not silently commit configuration edits or include them in unrelated issue work. Validate configuration before applying. Capture the configuration and role prompt version used for each run; apply later changes to subsequent eligible work at a safe boundary. Repository/role policies may strengthen defaults; protected workflow gates cannot be weakened by agent prompt content or repo-controlled instructions without driver configuration changes.

Illustrative project configuration (format to be finalised during implementation):

```yaml
version: 1
target_branch: main
workflow:
  max_active_cards: 2
  max_review_passes: 3
  max_merges: 1
  subscription_fallback: false
engineering:
  tdd: required
  practices: [simple-design, incremental-commits]
  commands:
    test: go test ./...
    lint: go vet ./...
git:
  merge_method: squash
  sync_strategy: rebase
agents:
  refiner:     {runner: codex, model: default, instructions: agents/refiner.md}
  planner:     {runner: codex, model: default, instructions: agents/planner.md}
  implementer: {runner: claude, model: default, instructions: agents/implementer.md}
  reviewer:    {runner: codex, model: default, instructions: agents/reviewer.md}
  release:     {runner: codex, model: default, instructions: agents/release.md}
```

Example role assignments and commands are illustrative, not a requirement that the driver subscribe to both providers. Support operation with either provider available, by selecting a runner for each role; no implicit substitution. Repository defaults and per-role overrides combine into an explicit effective configuration. For example, reviewers can run tests but cannot modify application code. Use native permission control and restricted orchestrator tools rather than relying on role prompts alone.

## 11. Technical architecture

**Proposed implementation:** Go backend, server-rendered HTML/CSS and plain JavaScript for interactive components, Server-Sent Events for live updates, HTTP/JSON for mutations, SQLite durable state, GitHub API integration, Git operations managed as subprocesses, provider adapters and card-scoped MCP tools. No Kubernetes or separate database server.

```mermaid
flowchart TD
  UI[Browser UI] --> O[Go orchestrator]
  O --> DB[(Project SQLite)]
  O --> GH[GitHub Issues and PRs]
  O --> G[Git worktree manager]
  O --> A[Agent runner interface]
  A --> C[Codex adapter]
  A --> CL[Claude adapter]
  A -. Future .-> F[OpenRouter-capable runner]
```

### 11.1 Components

- **Workflow engine:** validates transitions and gates, persists transitions and approval evidence.
- **Scheduler:** persistent job queue, dependency graph, worktree leases, priority, global/per-project limits, cooldowns, retries and reconciliation.
- **Agent manager:** launches supported local runtimes, negotiates capabilities, manages sessions, streams events, supports questions/resume/cancel, handles structured outcomes and normalises errors.
- **GitHub adapter:** authenticates via supported browser/device flow or existing managed native login, reads/writes issues/dependencies/PRs, polls state and CI, performs guarded merges. Approvals and state transitions remain in the orchestrator. GitHub credentials must never be supplied as raw tokens to agent processes.
- **Workspace manager:** safe branch/worktree creation, synchronisation, leases, commit/push controls and cleanup. Use configured Git credentials from the host's supported credential manager; restrict target-branch writes.
- **Configuration manager:** repository manifest and role files, validation, version snapshots and UI editing.
- **Event store/UI:** public agent events and audit trail, durable replay, SSE reconnection using event cursor; never report success before durable state and external results are confirmed.

### 11.2 Agent runner contract

Define a runtime-independent interface for capabilities, connection status/sign-in, model list, start/resume session with role context/workdir/permission profile, submit prompt, stream events, respond to user/tool requests, interrupt/cancel, obtain structured results, and query quota/cooldown when exposed. Store provider session IDs rather than treating provider-native session files as the application database. Normalise message, question, tool, finding, run status, usage-limit, failure and completion events. Retain public transcript and handoff artefacts locally so work can be reconstructed if native resume is unavailable. Validate agent capabilities required for its role; unsupported behaviour is visible and cannot be silently omitted.

Prefer an ACP client using compatible Codex/Claude Agent SDK adapters. If the protocol/adapter cannot support a required feature or supported subscription login, use the official Codex App Server and/or Claude Agent SDK via a managed sidecar or subprocess behind the same contract. Underlying executables are acceptable implementation details, but not a user interaction requirement. Pin supported adapter/runtime versions and test upgrades. OpenCode is another candidate runner, and Strands may be evaluated for a future OpenRouter-backed agent harness. They are not MVP dependencies. Do not implement unofficial subscription-token proxies.

### 11.3 Persistence model

Use `~/Library/Application Support/<application>/projects/<stable-project-id>/` for the project database, logs and large artefacts, outside the source checkout and worktrees. Bind project identity to the GitHub repository ID and project registration rather than the transient process or port. Maintain a lightweight shared registry/coordination area for project discovery/locks and provider cooldowns across instances. Persist versioned configuration in the source repository. Use SQLite transactions, foreign keys, migrations, WAL on a local filesystem, short write transactions and consistent backups (SQLite backup mechanism; do not copy an open database file alone). Suggested logical entities:

| Entity | Purpose |
| --- | --- |
| Project / repository registration | Stable identity, repository, target branch, canonical checkout and config reference |
| Issue cache / specification revision | Remote issue ID, current snapshot/remote revision, immutable approved requirements and hash |
| Card workflow | Current stage, status, assignee, priority cache, blocked reason, generation and last activity |
| Dependencies / subtasks | Remote links cache and internal task graph, status, PR-unit association |
| Job / run / attempt / lease | Eligible work, retries, scheduling state, execution lease, time limits and checkpoints |
| Agent session / conversation message | Role, runner, model, provider session reference, resumable public transcript |
| Plan / implementation evidence / finding | Versioned card artefacts, test results, findings, disposition and reviewed head identity |
| Worktree / PR record | Branch, directory, base/head revisions, remote PR ID, stack relationships and CI snapshot |
| Approval / release manifest | Driver action, requirement revision, PR identities/hashes, timestamps, revocation and merge outcomes |
| Event / external operation | Ordered audit/event stream, operation intent, attempt/result and remote reconciliation metadata |

This is a logical model, not an inflexible schema. Store the current state and append-only audit events in the same transaction. No full event-sourcing framework is required. Cache only what is necessary; secrets never enter SQLite or logs. Use file artefacts for large logs/diffs with their references persisted. Project backup contains consistent SQLite state and required local artefacts; configuration and code remain Git-managed. Report that unmerged/unpushed code may need its own backup and native session histories may not be portable.

### 11.4 Restart and failure recovery

On restart, recover each project before dispatching jobs. Reconcile durable job leases, interrupted worktree operations, actual branch/head and dirty worktree state, native session availability, GitHub issue and PR status, CI and merge results. Reattach/resume supported existing sessions; otherwise restart only the unfinished stage with its saved inputs, checkpoints and current verified workspace. Do not rerun already completed stages or replay mutations without checking their remote result. Recover interrupted merge operations by reading actual PR merge status before retrying. Persist operation intent and stable idempotency/correlation markers before remote effects, and reconcile ambiguous responses. If a runtime, Git or remote state cannot be reconciled safely, mark that card blocked with specific evidence and a recovery action; continue eligible independent work. Preserve review cycle and cooldown counters across restarts.

## 12. Non-functional requirements

- **Security and isolation:** Localhost only; validate origins and mutating requests. Native agent processes use least privilege and card worktree scope. Keep secrets out of prompts, logs, tool results and source/configuration. Do not expose unrestricted merge credentials or allow repo content to override approval gates. Explicitly test attempts to access another card's workspace or alter the target branch. Treat GitHub issue/PR content and agent/tool output as untrusted. Provide a clear limited-permission failure rather than globally disabling safeguards.
- **Durability:** Persist committed workflow state and approvals before exposing success. Handle dropped connections, killed workers, process restarts and machine reboot; do not duplicate an issue, branch, PR or merge. Support consistent backups and restore with schema version checks.
- **Responsiveness:** Common board reads and actions should acknowledge locally promptly; long operations run in background. Stream available run updates, reconnect after browser refresh, retain ordering. Closing the browser does not stop the backend or its agents.
- **Concurrency:** Multiple distinct cards and projects can execute concurrently; bounded slots and durable worktree locks prevent double-processing. Coordinate provider backoff across instances. Never hold SQLite write locks across a network or model request.
- **Observability:** Structured logs and per-card event history include agent, role, run, timing, state changes, errors, retry count and links to artefacts; sensitive fields redacted. Surface subscription usage/limits only where the provider exposes reliable values; unknown is explicit. Track card cycle time, review passes, blocked time, merge outcomes and provider waits for future tuning.
- **Maintainability:** Modular Go packages, documented runtime contract and fake runner/remote adapters for deterministic tests. Versioned database and config migrations. Avoid a generic workflow engine or unnecessary infrastructure until product needs justify it.
- **Accessibility:** Keyboard-operable board actions, readable states that do not rely on colour alone, clear focus, responsive layout suitable for a desktop browser on macOS.

## 13. MVP acceptance scenarios

These are system-level tests; use fake runtimes/GitHub integration for deterministic automation and an owned disposable real repository/subscription for integration validation. Do not test merges on a production project.

| ID | Scenario | Expected result |
| --- | --- | --- |
| AC-01 | Start with an existing GitHub repo | Local board opens, imports issues without duplicate cards, excludes PRs, displays connection state. |
| AC-02 | Create/edit an issue from the UI and externally | Changes persist remotely and synchronise back; conflicting edits are detected and not silently overwritten. |
| AC-03 | Refine a feature interactively | Conversation resumes after browser refresh; approval writes approved requirements to GitHub and queues eligible work; without approval no build starts. |
| AC-04 | Create cyclic or unmet dependencies | Cyclic dependency cannot be dispatched; unmet dependency visibly blocks; once completed, eligible downstream work queues. |
| AC-05 | Approve two independent small cards | Distinct branches/worktrees; configured concurrency respected; original checkout and other card unaffected. |
| AC-06 | Execute build and TDD | Red/green/refactor evidence and tests recorded; Planner/Implementer/Reviewer progress without routine human approval; draft PR created at first eligible pushed commit. |
| AC-07 | Reviewer reports blocking and non-blocking findings | Implementer responds; reviewer accepts or challenges with evidence; unresolved blockers prevent progression, nits do not. |
| AC-08 | Three complete reviews fail | Card waits for driver; both role sessions available for interactive resolution; explicit resume opens new bounded episode. |
| AC-09 | Agent requests clarification | Card is assigned to Driver with question, slot safely freed, answer resumes the appropriate agent. |
| AC-10 | Provider limit reached | Card and affected provider pause until available; persistent cooldown and retry; no paid API or provider fallback. |
| AC-11 | Main advances during work | Safe sync; branch conflict handling; new checks and review as required; stale approval cannot authorise changed code. |
| AC-12 | Agent attempts an unauthorised merge or cross-worktree write | Operation denied by actual boundary, recorded, and target/other workspace remains unchanged. |
| AC-13 | Approved implementation, CI fails or required protection denies merge | Release is blocked and shows reason; no merge or protection bypass. |
| AC-14 | Driver moves reviewed card to Release | Explicit approval recorded; merge uses verified reviewed revision; issue closes only after verified merge; card reaches Done. |
| AC-15 | Stacked PRs, parent merges then descendant fails | Parent merge recorded, descendants paused; issue remains open; resume only remaining PRs with appropriate revalidation and no duplicate merge. |
| AC-16 | Issue requirements change after approval | Affected work pauses; revised requirements must be approved before work continues. |
| AC-17 | Restart during refinement, build, backoff or merge | State, conversations, counters and approved manifest survive; work resumes/reconciles from safe checkpoint without duplicate remote effects. |
| AC-18 | Launch a second project | Separate state and worktrees; shared subscription throttling and per-repository release guard; duplicate same-project dispatch prohibited. |
| AC-19 | Connect and use both supported agents through web UI | Supported subscription sign-in, interactive questions, structured handoffs, streaming, recovery and restricted tools demonstrated without using an external terminal interface or usage-based credentials. |
| AC-20 | Edit role config in UI and reopen project | Version-controlled configuration files updated with a visible diff, correct rules applied to subsequent runs, previous run configuration retained. |

## 14. Implementation phases and delivery order

These phases are dependency ordered; each produces a demonstrable increment. Do not begin parallel implementation of dependent phases until their interface contracts are stable. Maintain runnable code, TDD and integration tests throughout.

| Phase | Scope | Exit criteria |
| --- | --- | --- |
| 0: Technical feasibility | Verify Codex and Claude subscription usage, no-terminal connection, ACP capabilities/native adapter alternatives, structured results/questions, cancel/resume, permission boundaries and concurrent workdirs. Verify GitHub authentication, issue/dependency API, draft PR, CI and expected-head merge against a disposable repo. | Document chosen adapters and tested version/auth constraints; demonstrate both runners and GitHub integration, or explicitly escalate a blocking incompatibility. No workaround using paid API keys. |
| 1: Project and backlog | Go app/local UI, configuration, GitHub issue CRUD/sync, per-project SQLite schema/migrations, board, dependency validation, audit events, setup diagnostics. | AC-01/02/04 on a test repo, local persistence and multi-project project locks. |
| 2: Interactive refinement | Runner manager, session/message/event storage, UI conversation, scope/criteria drafting and refinement gate. | AC-03/09/19 for supported interaction; no unapproved dispatch. |
| 3: Autonomous delivery | Planner/Implementer/Reviewer, structured handoff, TDD evidence, durable scheduler, worktree isolation, draft PR, review findings and bounded loops, CI read. | AC-05/06/07/08/10/12; one complete card reaches human review. |
| 4: Review and release | Card diffs, human approval, guarded merge, sync/conflicts, stacked PRs, issue completion, cancellation and recovery semantics. | AC-11/13/14/15/16/17 on disposable repo; full end-to-end feature and bug workflow. |
| 5: MVP hardening | Restart/ambiguous-result tests, quotas across projects, backup/restore, config edits, accessibility, diagnostics and macOS packaging. | All acceptance scenarios; restart and error paths validated; install/run instructions and user documentation available. |

## 15. Decisions to validate and implementation assumptions

The following are proposed implementation defaults where the driver has not specified exact behaviour. They may be refined through the technical feasibility work but must not weaken explicit product constraints:

- ACP is the preferred runner integration, not a committed dependency until proven with both supported subscriptions. Validate actual auth/billing mode and UI-based re-authentication; vendor capabilities and policies can change. Use official native adapters if ACP does not support required functionality. No paid fallback.
- Project granularity is one GitHub repository/target branch per instance. Multi-repo cards and cross-project execution scheduling are outside MVP; external issue dependencies are read as blockers.
- Two active build cards, three review passes, one merge per repository and normal-priority default are initial configurable policies. Claimed work is coordinated across instances. Default merge is squash where allowed; stack retarget mechanics must be tested for configured merge methods.
- GitHub issues are canonical; detailed workflow and ownership are local. The MVP does not require GitHub Projects or status-label mirroring. Imported backlog items never auto-start. Priority/type are configurable label mappings; no custom drag-order persistence required.
- Driver approval is bound to a verified change set. A demonstrably unchanged mechanical rebase/retarget can preserve the approval only with fresh automated review and checks and recorded equivalence; changed or uncertain content returns to the driver. This conservative behaviour supports stacked PRs and short-lived branches without blindly merging stale work.
- Ordinary PR fallback requires explicit driver opt-in only if the current GitHub repo cannot create drafts; local state still distinguishes WIP and ready. No external deployment is a product feature. Inspect existing GitHub rules/workflows and expose missing CI during setup; a local-only gate requires explicit project configuration.
- App startup can use a simple launcher; full day-to-day operation, setup flows and configuration occur in the browser. macOS packaging and the display name are implementation choices.

## 16. Reference documentation

Integration details must be revalidated against installed versions and supported account plans during Phase 0. These primary references informed the proposed architecture:

- [Agent Client Protocol — introduction](https://agentclientprotocol.com/get-started/introduction), [session setup](https://agentclientprotocol.com/protocol/v1/session-setup) and [authentication](https://agentclientprotocol.com/protocol/v1/authentication).
- [Codex ACP adapter](https://github.com/agentclientprotocol/codex-acp), [Claude Agent SDK ACP adapter](https://github.com/agentclientprotocol/claude-agent-acp), [Codex App Server](https://learn.chatgpt.com/docs/app-server), [Codex authentication](https://learn.chatgpt.com/docs/auth).
- [Claude Agent SDK](https://code.claude.com/docs/en/agent-sdk/overview), [user input and approval handling](https://code.claude.com/docs/en/agent-sdk/user-input), [Claude subscription usage for Agent SDK](https://support.claude.com/en/articles/15036540-use-the-claude-agent-sdk-with-your-claude-plan).
- [GitHub Issues REST API](https://docs.github.com/en/rest/issues/issues), [issue dependencies](https://docs.github.com/en/rest/issues/issue-dependencies), [PR REST API](https://docs.github.com/en/rest/pulls/pulls), [required reviews](https://docs.github.com/en/pull-requests/how-tos/review-pull-requests/approving-a-pull-request-with-required-reviews), [REST API best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api).
- [SQLite WAL](https://www.sqlite.org/wal.html), [SQLite backup API](https://www.sqlite.org/backup.html).
- [OpenCode SDK](https://opencode.ai/docs/build/sdk/), [Strands Harness SDK](https://strandsagents.com/docs/user-guide/sdk/), [Strands OpenRouter integration](https://strandsagents.com/docs/integrations/model-providers/openrouter/) — future runtime candidates.
- [OpenAI Symphony specification](https://github.com/openai/symphony/blob/main/SPEC.md) — architectural reference for scheduling and workspace lifecycle.

