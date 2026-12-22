# Local Agent Orchestrator — Technical Specification

**Version:** 1.0 · **Date:** 22 December 2026  
**Status:** Proposed engineering baseline; Phase 0 integration decisions are conditional  
**Companion documents:** `agent-orchestrator-prd.md` v1.0 and `harness-mockups.html`  
**Audience:** Engineering agents building and testing the harness

## 1. Purpose and implementation constraints

Implement the approved PRD as a small, durable software-delivery orchestrator for one driver on macOS. A project corresponds to one registered local checkout, GitHub repository and target branch. The browser is the driver's operating interface; the harness starts and manages native agent processes internally. Five configurable role definitions implement a fixed delivery workflow.

This specification selects technology, defines component responsibilities and sets integration contracts, invariants and test boundaries. The PRD remains authoritative for product behaviour. The HTML prototype illustrates the interaction model, not a production data model or implementation. Example names, issue numbers, test commands and statuses in the prototype are fixtures.

### 1.1 Architecture-driving requirements

- **Subscription execution is a hard gate.** Use supported ChatGPT/Codex and Claude subscription sign-in paths. No API key substitution, unofficial credential exchange, paid usage fallback or provider failover.
- **Two human gates.** Only the driver can approve refined requirements and authorise release of a specific reviewed change set. A GitHub issue edit or an agent response cannot create either approval.
- **Autonomous convergence.** Plan, implement and review operate without routine driver approval; three complete unsuccessful reviews per episode trigger escalation. The driver can resolve disputes in role-scoped conversations.
- **Concurrent but small changes.** Distinct worktrees, planned overlap avoidance, dependency scheduling, frequent safe branch synchronisation and guarded, serial merges.
- **Recovery above throughput.** Durable intent, idempotent reconciliation, recoverable checkpoints and explicit ambiguous states. Never represent an unverified external side effect as success.
- **Clear authority.** GitHub Issues owns backlog; GitHub and Git own remote PR/CI and source state; SQLite owns workflow, approvals and evidence; Git-versioned files own configuration.

### 1.2 Scope and non-goals

No server database, distributed workers, external authentication service, general workflow DSL, GitHub Projects integration, deployment service, IDE or preview hosting in the MVP. No remote access, mobile application or Linux/Windows runtime support. Multiple project processes may use a common lightweight coordination database; it is not a central backlog.

All values identified as *initial defaults* are proposals, not additional product mandates. Provider and repository integration assumptions must be tested in Phase 0 (Section 15). Do not sacrifice the product constraints to meet a chosen implementation technology.

---

## 2. Technology choices

| Layer | Choice | Why / boundary |
| --- | --- | --- |
| Application | Go, supported stable Go toolchain, version pinned in `go.mod` | Small native binary, concurrency and cancellation, strong typing and testability. |
| HTTP | Go `net/http`, `html/template`, `embed`, JSON | Serve the local interface and API from the same process and origin. No separate frontend server. |
| Frontend | Semantic HTML, CSS, plain JavaScript ES modules | Progressive enhancement, keyboard-accessible actions, modest complexity; no SPA framework or npm runtime. |
| Live UI | Server-sent events (SSE) plus HTTP/JSON commands | Ordered one-way delivery; HTTP POST for driver interactions. Reconnect using event IDs. |
| Database | SQLite via `database/sql` and pure-Go `modernc.org/sqlite` | Local relational state, transactions, migrations, foreign keys, no external DB. |
| Large artefacts | Local content-addressed files with database metadata | Avoid excessively large transactions; retain evidence and logs outside the repo. |
| Configuration | YAML (`go.yaml.in/yaml/v3`, subject to version validation) and Markdown in `.harness/` | Versioned project and role definitions, diffable and editable through UI. |
| Source control | Installed Git, managed by Go subprocess supervisor | Worktree, branch, commit, fetch and push semantics; no reinvention of Git. |
| GitHub | HTTP REST client using Go stdlib; minimal GraphQL operations where required | Issues, dependencies, PRs, checks and merge. Keep a single typed adapter and contract tests. |
| GitHub authentication | Managed GitHub CLI credential bridge, native browser/device login; Keychain-backed credential storage | Reuse supported existing sign-in. Harness may run `gh`; driver should not interact with terminal. Validate secure storage and noninteractive operation first. |
| Agent protocol | ACP v1 (stdio JSON-RPC) behind a Go runner interface, contingent on feasibility | Shared lifecycle and event vocabulary, while preserving native provider auth. |
| Native runners | Codex ACP adapter and Claude Agent SDK ACP adapter; official native Codex App Server and Claude Agent SDK sidecar if necessary | Runtime-specific supported auth, session/execution capabilities. Adapter choice is not provider failover. |
| Agent tools | Card-scoped MCP tool server or equivalent validated bridge | Typed agent handoffs, evidence, questions and restricted Git requests. Tool capability bound to an authenticated local session. |
| Process management | Go `os/exec`, context cancellation, macOS process-group supervisor | Bounded lifetime, structured stdio, managed restart and cleanup. |
| Packaging | Native macOS executable with embedded assets; launcher opens browser, optional app bundle after MVP | No Docker dependency for the app. Test Apple Silicon; test Intel if selected provider binaries support it. |
| Tests | Go `testing`, `httptest`, `-race`, real temporary Git repos; Playwright as development-only browser test tool | Deterministic fake integrations and end-to-end validation; no JS runtime required to use the product. |
| Logs/diagnostics | Go `log/slog`, structured events and redacted diagnostic bundles | Useful local observability without telemetry infrastructure. |

Keep dependencies small. Pin exact Go/modules, Git minimum, adapter versions, sidecar runtime dependencies and checksums when Phase 0 completes. Do not use arbitrary latest packages at runtime. On launch, verify supported binaries and capabilities; never auto-install executable code without an explicit driver action. The frontend has no external CDN or analytics dependency.

**Strands:** do not build the MVP agent loop on Strands. The orchestrator owns the software-delivery loop; native coding agents already implement their own tool-execution loop. Strands would add a second agent framework without solving the supported subscription-authentication requirement. Preserve the runner interface so an explicitly configured future Strands/OpenRouter adapter can be added without changing workflow semantics.

---

## 3. Architecture

### 3.1 System context

```mermaid
flowchart TD
  Driver["Driver • browser"] -->|"Loopback HTTP / SSE"| Harness["Go harness • project instance"]
  Harness <-->|"Issues / dependencies / PRs / checks"| GH["GitHub"]
  Harness -->|"Managed auth & execution"| Codex["Native Codex runtime"]
  Harness -->|"Managed auth & execution"| Claude["Native Claude runtime"]
  Codex -->|"Supported subscription"| OpenAI["OpenAI"]
  Claude -->|"Supported subscription"| Anthropic["Anthropic"]
  Harness <--> DB[("Project SQLite + artefacts")]
  Harness -->|"Fetch / branches / worktrees"| Git["Local Git repository"]
  Harness <--> Registry[("Shared coordination SQLite")]
```

The harness is the control plane. Agent runtimes are execution workers, not workflow authorities. Each project process owns its local state and API, continues when the browser closes, and must not assume the Mac is continuously awake or connected.

### 3.2 Component view

```mermaid
flowchart TD
  UI["HTML / JS • board, card, operations"] <-->|"Loopback HTTP / SSE"| HTTP["HTTP router / request guards / SSE"]
  HTTP --> WF["Workflow / command service"]
  WF --> Store["Transactional state + event store"]
  Store --> DB[("Project SQLite")]
  Store --> Files["Artefact store"]
  WF --> Scheduler["Scheduler / leases / dependency DAG"]
  Scheduler --> Agent["Agent manager / supervisor"]
  Scheduler --> Git["Workspace manager"]
  Scheduler --> Release["Release coordinator"]
  Agent --> Tools["Validated scoped tool gateway"]
  Tools --> WF
  Agent --> Runners["Runner adapters • ACP / native"]
  WF --> Sync["GitHub sync + operation journal"]
  Git --> Sync
  Release --> Sync
  Sync --> GH["GitHub API + credential broker"]
  Git --> Worktrees["Managed Git worktrees"]
  Scheduler --> Shared[("Cross-project registry / quota guard")]
  WF --> Config["Configuration resolver"]
```

Only workflow services may change domain state. The HTTP layer and tool gateway are input boundaries; runner adapters are not allowed to write SQLite or invoke release logic independently. The scheduler submits domain commands and dispatches jobs; it cannot bypass guards. The release coordinator requests GitHub actions through the journaled adapter. Treat Git and API results as observations, not as authorisations.

| Component | Owns | Does not own |
| --- | --- | --- |
| HTTP/UI | Route rendering, same-origin checks, API validation, public event projection | Long jobs, direct GitHub writes |
| Workflow | Commands, transition table, approved revisions, findings, gate evaluation | Agent-specific protocol |
| Scheduler | Durable eligibility, priority, permits, leases, cooldowns and retries | Human approval decisions |
| Agent manager | Runtime capability negotiation, process, session, public events, cancellation | Domain transition decisions |
| Tool gateway | Role/card/run-scoped requests, schema validation, error results | Arbitrary filesystem or network access |
| GitHub sync/broker | Remote objects, comparisons, OAuth/login, external operation reconciliation | Backlog ownership beyond GitHub |
| Workspace manager | Branch/worktree lifecycle, dirty state, snapshots, controlled writes and push | Agent scope expansion or target writes |
| Release coordinator | Manifest validation, ordered merges, post-merge closure and reconciliation | Authority to create approval |
| State/artefact store | Transactions, migrations, append-only audit, read projections, backup | Direct orchestration |
| Config manager | Parse, resolve, validate, snapshot and edit repo files | Changing in-flight run policy silently |

### 3.3 Suggested repository structure

```text
cmd/harness/                 main, launcher, flags
internal/app/                project lifecycle and dependency wiring
internal/domain/             typed IDs, card, plan, finding, invariants
internal/workflow/           commands, guards, transitions
internal/scheduler/          jobs, DAG, claims, cooldowns
internal/store/              repositories, tx, migrations
internal/events/             append, replay, projections
internal/agent/              runner contract, context builder, supervisor
internal/agent/acp/          ACP client and protocol adapter
internal/agent/codex/        runtime-specific support
internal/agent/claude/       runtime-specific support / optional sidecar
internal/tools/              scoped tool gateway
internal/github/             typed client, credential broker, sync, ops journal
internal/workspace/          Git command runner, worktrees, patch verification
internal/release/            manifest, merge preparation, reconcile
internal/config/             schema, role policy and effective snapshots
internal/web/                routes, middleware, handlers, templates
internal/diagnostics/        redaction, backup, export
web/templates/               HTML templates and reusable components
web/static/                  CSS, vanilla JS, icons (embedded)
migrations/                  immutable numbered SQL migrations
test/integration/            temporary repositories, fake services
test/e2e/                     browser tests
docs/                        PRD, ADRs, development and operations guides
```

Use interfaces at side-effect boundaries, not for every internal type. Inject clocks, ID generators, Git commands, runners and remote clients in deterministic tests. Keep domain packages independent of HTTP, provider SDKs and SQL. Compose concrete adapters under `internal/app`.

---

## 4. Local runtime and storage

### 4.1 Process and project lifecycle

1. Start launcher with a registered project or choose a local Git checkout in setup. Register stable project UUID and GitHub repository ID; canonicalise and validate the path, owner/repo and target ref. Do not rely solely on the display name or remote URL for identity.
2. Acquire a process-lifetime advisory lock on the repository's registry entry, keyed by stable GitHub repository ID. A second launcher for the same repo directs the driver to the existing instance or reports the lock. MVP does not permit duplicate orchestration of the same repository even for different target branches.
3. Validate configuration, SQLite schema, Git/runtime capabilities and provider authentication; open the UI with connection or setup blockers visible.
4. Recover interrupted runs and external operations before dispatching. Start sync, scheduler, event stream and background health loops.
5. On shutdown, stop claiming work, cancel/drain active native turns within a bounded grace period, persist interruptions, close resources and release the lock. Never delete paused worktrees.

Initial defaults: dynamic loopback port, 127.0.0.1 IPv4; choose 2 active build cards per project, 1 merge per repository and one active writer per worktree. Provider-level concurrency has a separate configurable coordination limit. Set per-run timeout in settings (proposed 60 minutes; configurable by role/project). Timeout does not count as a completed review.

```text
~/Library/Application Support/Harness/
  registry.sqlite              # registration, provider permits, cooldowns
  locks/                       # repository-scoped lock files
  projects/<project-uuid>/
    project.sqlite             # workflow and cache
    artefacts/sha256/<hash>    # logs, evidence, diffs, snapshots
    worktrees/<card-id>/<unit-id>/
    logs/
    backups/
    instance.json             # ephemeral PID, UI port, start identity
```

Directories and files are user-private (0700/0600 where applicable). Native credential stores remain separate. Never store account tokens in config, instance metadata or SQLite. Keep the canonical checkout unchanged during ordinary delivery.

### 4.2 Authority and synchronisation

| Data | Authoritative store | Local handling |
| --- | --- | --- |
| Issue title/body, labels, closure and dependencies | GitHub Issues | Cached projection with remote observed revision; validated write-through |
| Approved requirements | GitHub issue body as backlog; local immutable approval snapshot | Compare approved scope hash with current remote requirements |
| Workflow, assignment and approval | Project SQLite | Transactional; never derive approval from remote issue/PR labels |
| Code, branches and PR/CI outcomes | Git / GitHub | Record observed identities, timestamps and reconciliation evidence |
| Agent roles and engineering policy | Git-versioned `.harness/` | Use immutable effective config snapshots for runs |
| Native login state | Native runtime / OS credential store | Status/capability only; redact secrets |
| Cross-project dispatch coordination | Registry SQLite + process lock | No issue/plan/conversation content in shared store |

Synchronise GitHub on startup, manual refresh, periodic polling and before guarded commands. Poll open issues, recently updated/closed/reopened items, known dependencies/PRs/checks; paginate, exclude PRs from issue import, use conditional requests where supported and a periodic full reconciliation. Initial polling interval: 30 seconds for active PR state, 60 seconds for issues, idle backoff up to 5 minutes; respect provider/server retry instructions. Webhooks are not required.

User edit uses a base observed revision/content digest. Read latest remote object before mutation; compare independently editable fields. Surface a conflict with remote/local diff instead of overwriting. Preserve unrelated labels and comments; update only intended fields. Read back and verify after writes. GitHub issue updates do not provide a universal compare-and-swap: concurrent remote writers can race between reads and writes. Do not claim atomic optimistic locking across services; record discrepancies and surface reconciliation. Never start a build or merge from stale/unavailable required remote state.

Use structured dependency API associations, not issue text parsing. Detect cycles using a topological sort or DFS before writing a proposed edge and again on each imported graph. Completion requires the dependency's verified state. For external dependencies, maintain explicit recorded driver resolution if allowed by PRD; closed-not-planned is not equivalent to completed.

---

## 5. Domain state and workflow

### 5.1 Separate stage, status and assignment

`stage` is one of `backlog, refine, plan, implement, review, release, done`.  
`status` is one of `queued, running, waiting_dependency, waiting_ci, waiting_driver, waiting_provider, paused, recovering, failed, complete, cancelled`.  
`actor` is `driver, refiner, planner, implementer, reviewer, release_agent, scheduler`.  
A structured blocker has `code, detail, related_id, observed_at, retry_at, allowed_actions`. Assignment means responsible actor, not evidence of a running process.

```mermaid
flowchart TD
  B["Backlog"] -->|"Start refine"| F["Refine • Refiner / Driver"]
  F -->|"Driver approves; remote write verified"| P["Plan"]
  P -->|"Plan accepted by schema & guards"| I["Implement"]
  I -->|"Checkpoint + evidence"| R["Review • Reviewer"]
  R -->|"Blocking finding; within limit"| I
  R -->|"Material plan change"| P
  R -->|"Requirements change"| F
  R -->|"Limit / question"| E["Wait for driver in current stage"]
  E -->|"Guidance + resume"| R
  R -->|"All blockers resolved + checks pass"| H["Review • Driver"]
  H -->|"Request changes"| I
  H -->|"Driver approves reviewed manifest"| L["Release"]
  L -->|"Reviewable content changed"| R
  L -->|"All required PRs merged; issue completed"| D["Done"]
```

All transitions are typed commands or validated outcomes. A generic `PATCH stage` endpoint is prohibited. Persist from/to stage, outcome, actor identity, reason, generation, state version, timestamp and related spec/run/PR references. Waiting conditions do not move a card horizontally. Cancelled/external closure is visibly distinct from Done.

### 5.2 Command and guard table

| Command / event | Allowed source | Required guard / effect |
| --- | --- | --- |
| `StartRefinement` | Backlog, reopened, scoped re-refinement | Issue open, current remote state verified; establish role session |
| `ApproveRefinement` | Refine, driver | Identified draft revision, requirements/constraints/criteria visible, verified issue write; atomically record spec approval then queue Plan |
| `AcceptPlan` | Plan, planner run result | Current spec/base/config, valid acyclic subtasks, affected areas and test/PR plan; schedule Implement |
| `AcceptImplementation` | Implement, implementer | Assigned workspace, current run fence, tests/evidence or documented exception, commits and handoff; schedule independent Review |
| `ReviewResult` | Review, reviewer | Valid current head set and finding dispositions. Increment completed-pass count once per logical pass. Route blockers to relevant phase, or await driver at limit |
| `ChecksObserved` | Any active phase | Bound to PR and head. Only successful configured checks with reviewer acceptance permit driver review; failures enter repair or infrastructure retry |
| `AskDriver` | Active role | Persist blocking question, park safely and free active slot; preserve current stage |
| `AnswerQuestion` | Driver | Current unresolved question and actor/session; preserve history and requeue applicable role if allowed |
| `ResumeEpisode` | Driver, review limit | Record guidance, open new episode and start counter at zero. Unknown/stale state still prevents dispatch |
| `RequestChanges` | Driver, Review | Record feedback; invalidate release manifest; route to Implement, Plan or Refine according to scope |
| `ApproveRelease` | Review, driver | Reviewer verdict, requirements, required checks, PR set, no blockers, dependencies valid, current remote state; snapshot exact manifest and queue Release |
| `SyncBranch` | Active card, driver/scheduler | Acquire workspace lease at safe checkpoint; inspect and reconcile actual refs; recheck evidence |
| `RequestMerge` | Release, restricted tool/service | Revalidate full release conditions including expected SHA; serial PR unit merge; never direct target push |
| `MarkDone` | Release, service | Every required PR confirmed merged; issue confirmed closed completed |
| `Pause/Resume/Cancel` | Driver | Persist intent; stop scheduling and drain/interrupt; preserve source/history. Explicit separate closure action if requested |
| `RemoteScopeChanged` | Sync service | Increment generation, revoke outdated approvals, safely pause and return to Refine |
| `RemoteClosed/Reopened` | Sync service | Flag external action, reconcile before dispatch; never infer release approval |

### 5.3 Generations and approval identity

Maintain an integer `state_version` (every command/state change) and `generation` (changes that invalidate in-flight work, e.g. new spec, reset/re-assignment, cancelled run). Every job is tied to card ID and generation. Version conflicts on driver commands return the current projection; generation mismatches on agent outputs or external continuations prevent old runs from advancing the workflow. Persist all human-gate actions with actor `driver`, time, spec revision, observed remote references and related version. Driver authority is the local same-origin, CSRF-protected UI, not a claimed identity in JSON from agents.

**Review episode:** unique ID, completed-pass count, configured bound at episode creation, escalation evidence, optional guidance. Count an independent verdict once per logical pass, not per retry/turn. Open findings remain stable across passes with severity, current state, evidence and rationale. A reviewer must resolve or maintain challenged blockers explicitly. Nits/non-blocking recommendations can be deferred. No release with a blocking finding open/challenged or stale verdict. On exhausted loop, driver guidance starts a new bounded episode; it cannot waive an unresolved blocker by moving the card.

---

## 6. Persistence and transactional contracts

### 6.1 Logical relational schema

Use UUIDs or stable integer keys internally, GitHub stable IDs as remote uniqueness constraints, UTC ISO-8601 timestamps or integer epoch milliseconds consistently. GitHub display issue number is not the sole identifier. Foreign keys are mandatory. Tables below name the minimum contract; add indexes and normalised tables as needed rather than embedding mutable workflow in a single JSON document.

| Table | Required identity and important columns |
| --- | --- |
| `project` | `id PK, repo_id UNIQUE, owner, repo_name, canonical_path, target_ref, config_ref, created_at` |
| `issue_cache` | `id PK, repo_id, github_issue_id UNIQUE, number, title, body, state, state_reason, labels_json, observed_revision, observed_at, requirements_hash`; unique repo/number |
| `cards` | `id PK, issue_id UNIQUE FK, stage, status, actor, spec_id, plan_id, generation, state_version, blocker_json, active_episode_id, updated_at` |
| `spec_revisions` | `id PK, card_id FK, revision, body, hash, base_remote_revision, approved_remote_revision, approved_at, draft_at`; immutable after materialisation |
| `issue_dependencies` | `card_id FK, upstream_repo_id, upstream_issue_id, observed_state, resolution_id, checked_at`; unique edge |
| `config_snapshots` | `id PK, commit_sha, hash UNIQUE, resolved_config_json, created_at` |
| `plans` | `id PK, card_id FK, spec_id FK, config_id FK, base_sha, version, approach, affected_areas, test_plan, pr_strategy, artefact_id` |
| `subtasks` | `id PK, plan_id FK, pr_unit_id FK, title, criteria, status, ordinal`; `subtask_edges(from_id,to_id)` DAG |
| `jobs` | `id PK, card_id FK, generation, role, kind, state, priority, available_at, attempt_count, lease_token, lease_expires_at, logical_key UNIQUE` |
| `runs` / `attempts` | logical run and attempt IDs, job FK, role, runner/model, config/spec IDs, fence, provider session ref, start/end, exit, failure classification, checkpoint |
| `sessions` / `messages` | session ID + card/role/runner; public message ID, ordinal, speaker, kind, content, related question/finding/run, created_at |
| `questions` | ID, card, session, run, text, status, answer message FK, answered_at |
| `review_episodes` / `review_passes` | episode ID, card, limit, completed count; pass ID unique logical run, reviewed heads, verdict, rationale |
| `findings` / `finding_events` | stable finding ID, card, episode, first/latest pass, severity, evidence ref, disposition, actor, reason, timestamp |
| `workspaces` | ID, card, PR unit, branch UNIQUE, path UNIQUE, expected local/remote head, observed base, state, last checkpoint |
| `pr_units` | ID, card, ordinal, parent FK nullable, branch, base_ref, base_sha, expected_head, PR ID/number, draft/ready/merged state, merged_sha, patch_hash |
| `checks` / `test_evidence` | PR/run/head, stable check identity, status, required flag, command/exit/duration, artefact ref, red/green/refactor type |
| `approvals` | ID, card, kind refinement/release, spec ID, action ID, actor driver, manifest ID if release, created_at, revoked_at/reason |
| `release_manifests` / `manifest_units` | manifest ID, card, spec/config, approved event, aggregate hash; ordered unit IDs, approved head/base/patch, verified equivalence and merge results tracked separately |
| `artefacts` | ID, sha256, relative path, content type, size, retention category |
| `external_ops` | ID, card nullable, kind, logical_key UNIQUE, intent_digest, expected identifiers/revision, state, attempts, outcome, error, retry_at |
| `events` | `seq INTEGER PRIMARY KEY AUTOINCREMENT`, card/run nullable, kind, actor, timestamp, payload_json; append-only audit and replay |

Indexes: jobs by eligible time/state/priority, cards by stage/status, events by card/seq, messages by session/ordinal, findings by card/disposition, PRs by remote repo/number, operations by state/retry time. Enforce one active run lease per card for MVP, one writer per workspace and unique completed review verdict per logical pass. Enforce graph acyclicity and stage invariants in transactional domain logic. Foreign key errors reject the transaction.

```mermaid
erDiagram
  PROJECT ||--o{ ISSUE_CACHE : imports
  ISSUE_CACHE ||--|| CARD : represents
  CARD ||--o{ SPEC_REVISION : defines
  CARD ||--o{ PLAN : plans
  PLAN ||--o{ SUBTASK : partitions
  CARD ||--o{ JOB : schedules
  JOB ||--o{ RUN : attempts
  CARD ||--o{ SESSION : holds
  SESSION ||--o{ MESSAGE : contains
  CARD ||--o{ REVIEW_EPISODE : reviews
  REVIEW_EPISODE ||--o{ REVIEW_PASS : contains
  CARD ||--o{ FINDING : tracks
  CARD ||--o{ PR_UNIT : delivers
  PR_UNIT ||--|| WORKSPACE : uses
  PR_UNIT ||--o{ CHECK : validates
  CARD ||--o{ APPROVAL : requires
  APPROVAL }o--o| RELEASE_MANIFEST : authorises
  RELEASE_MANIFEST ||--o{ MANIFEST_UNIT : lists
  CARD ||--o{ EXTERNAL_OP : reconciles
  CARD ||--o{ EVENT : records
```

Diagram is conceptual: card creation, workspaces and approvals have lifecycle-dependent optionality; historical records remain even after workspace cleanup.

### 6.2 SQLite and event store

- Local filesystem only. Enable WAL, foreign keys on every connection, busy timeout and initial `synchronous=FULL`. One serialised app write path (short transactions) and bounded read pool. Apply and validate connection PRAGMAs with the selected driver. Start critical claims under a writer transaction; use generation/fence comparisons and conditional updates; do not hold transactions over remote calls or model requests.
- Numbered, forward-only SQL migrations in the binary; schema version and migration ledger. Backup before destructive migration; refuse unknown newer schemas. Run integrity/foreign key checks after migration and restore.
- State change, domain event, queued next job and related approval/outcome commit in the same transaction when applicable. Events carry a monotonically increasing integer cursor, not wall-clock ordering. Publish to in-process subscribers *after* commit; SSE replays missed events from SQLite.
- Large artefacts written to a temporary file, checksummed, atomically renamed and referenced in a transaction. Orphan artefacts may be cleaned after a grace period; missing referenced artefacts fail validation. Do not store provider credentials or private reasoning.
- Back up using the supported SQLite consistent-backup mechanism (or validated `VACUUM INTO`), then include referenced artefacts and manifest checksums. Do not copy a live database without its transactional state. Restore into stopped project under registry lock, reconcile with Git/GitHub before dispatch. Warn that unpushed worktrees and native provider session files may require separate backup.

### 6.3 External operation journal

There is no distributed transaction across SQLite and GitHub. Implement durable operation intents rather than blind retry.

```mermaid
sequenceDiagram
  participant W as Workflow
  participant S as SQLite
  participant G as GitHub / Git broker
  W->>S: Commit intent + logical operation key
  W->>G: Execute with expected identifiers
  alt Response received
    G-->>W: Outcome
    W->>G: Verify resulting remote object
    W->>S: Commit outcome + state transition + event
  else Timeout / crash / uncertain response
    W->>S: Mark reconcile required (or recover pending intent)
    W->>G: Read actual state by stable identity
    alt Effect proven
      W->>S: Finalise verified outcome
    else No effect proven and safe to retry
      W->>G: Retry same logical intent
    else Ambiguous / conflicting
      W->>S: Block with driver-visible evidence
    end
  end
```

Use unique command IDs and stable operation logical keys. For create issue, append a scoped hidden correlation marker to issue body where appropriate and search/reconcile candidates before retrying an ambiguous creation (offer driver reconciliation rather than risk duplicates). For PR creation use repository, unique managed head branch and base ref plus correlation marker. For push inspect actual remote branch SHA; for merge check PR merged status and merge commit. For issue closure read current state and state reason. Never treat HTTP success alone as a complete release. Approval commands requiring remote writes remain pending until verification. If a different actor changed the remote object, record what actually happened and block or reconcile; do not invent exactly-once guarantees from an API that lacks them.

---

## 7. Scheduler, concurrency and recovery

### 7.1 Job scheduling

The scheduler is a durable, project-local job queue with independent execution permits. Build eligibility is recomputed on each claim.

1. Read eligible queued jobs ordered by effective priority and age; use priority aging (initial default: promote one effective level per 24 hours waiting). Respect paused/cancelled status and `available_at`.
2. Check current generation, current approved spec, dependency DAG, remote freshness and configuration. Refine jobs are permitted before approval; Plan/Implement/Review require refinement approval. Release requires driver release approval.
3. Acquire necessary provider permit in the registry with expiry and owner identity; enforce shared provider/account cooldown. Validate repo/workspace constraints and known planned overlap before claim. Scope permit to the configured runner/account bucket, never dynamically substitute providers.
4. Atomically claim the local job with unique lease token/fence and status running. If local claim fails, release shared permit. Heartbeat both while working. Never hold either database transaction while acquiring the other.
5. Launch a bounded context and role session. At a safe checkpoint commit validated outcome and enqueue successor; release resources. On transient failure classify and persist retry; on human/dependency/CI/provider wait release execution slot.

Registry and project databases cannot claim together atomically. Use expiring permits, fencing, revalidation and cleanup on failed claims. **Expiry alone is not authorisation to start a second writer.** Verify prior process death or successfully stop it before recovering a workspace; if identity/liveness is uncertain, block. Acquire workspace, run and repository release guards in fixed order; never hold merge guard during an indefinite wait. One active card writer; reviewer/read operations cannot race an active rebase or write on that branch.

Overlap detection uses plan path/module hints (normalised paths, prefix matching). Unknown impact conservatively serialises implementation until assessed; independent work can plan/review concurrently. This is a scheduling hint, not proof of semantic independence. Prefer small increments and recheck drift. Internal subtasks have DAG eligibility but do not appear as independent approval cards.

### 7.2 Failures and provider limits

Classify outcomes as `transient_network, provider_limited, auth_required, unsupported_capability, invalid_output, process_interrupted, command_failed, git_conflict, external_conflict, permanent_policy`. Use supported runner signals, not unbounded text heuristics, to infer exhaustion. Unknown quota is explicitly unknown. Persist provider reset time if available; otherwise exponential backoff with jitter (proposed 1 min to 30 min capped, configurable). Bounded retry sequence for transient failures (initial default 3); rate-limit waits may continue at bounded frequency without consuming completed review passes. Authentication errors pause affected jobs until UI reconnect; invalid outputs have bounded schema repair, then driver escalation. Different explicitly configured provider can proceed.

### 7.3 Restart recovery

```mermaid
flowchart TD
  S["Project start • acquire repository lock"] --> M["Migrate & load durable state"]
  M --> Q["Reconcile interrupted jobs and owner identity"]
  Q --> W["Check actual worktrees / refs / dirty state"]
  W --> O["Reconcile pending external operation intents"]
  O --> G["Refresh issues / PRs / checks / approvals"]
  G --> C{"Safe checkpoint verified?"}
  C -->|"Yes"| A["Resume native session or restart unfinished stage"]
  C -->|"No"| B["Block affected card; preserve work"]
  A --> D["Dispatch other eligible jobs"]
  B --> D
```

Store native session IDs and only reattach/resume where supported and safe. Otherwise reconstruct the stage from spec/plan, confirmed diff/head, evidence, previous findings and relevant public messages. Mark interrupted attempts rather than completed passes. On restart or Mac wake, expire stale evidence and recompute cooldowns; compare PID plus process-start identity before interacting with a managed process group. Do not kill an arbitrary process by PID. Do not automatically reset or clean dirty worktrees. If a locally committed checkpoint is valid but push was interrupted, reconcile the remote before pushing. Review and approval identities survive restarts. Continue other independent cards while one is blocked.

---

## 8. Runner contract and agent collaboration

### 8.1 Runtime-independent Go contract

The following is an interface sketch. Concrete protocol DTOs and validation tests must be committed before implementing downstream roles. All blocking operations accept context; events are normalised and bounded.

```go
type Runner interface {
    Capabilities(ctx context.Context) (Capabilities, error)
    Connection(ctx context.Context) (ConnectionStatus, error)
    BeginSignIn(ctx context.Context) (AuthFlow, error)
    Models(ctx context.Context) ([]Model, error)
    Open(ctx context.Context, start SessionSpec) (Session, error)
    Resume(ctx context.Context, ref NativeSessionRef, start SessionSpec) (Session, error)
}

type Session interface {
    Ref() NativeSessionRef
    Turn(ctx context.Context, prompt TurnInput) (EventStream, error)
    Respond(ctx context.Context, requestID string, answer Reply) error
    Interrupt(ctx context.Context) error
    Close() error
}
```

`Capabilities` covers supported subscription mode, auth flow, role permission profiles, streaming/tool calls, questions, cancellation, session resume, structured outcome channel and quota/reset signals. `SessionSpec` includes card/role identity, runner/model/effort, work directory, spec/config/plan references, approved permissions, tool endpoint and safe environment. `EventStream` contains public text deltas, tool request/result summaries, permission requests, questions, checkpoints, structured outcomes, limit/error and terminal status. No chain-of-thought capture. Version a normalised event envelope: `schema_version, run_id, attempt_id, sequence, kind, timestamp, payload`.

Negotiate ACP protocol/capabilities when opening sessions. Use stdio framing per negotiated protocol; isolate stdout protocol from stderr diagnostics, bound message lengths and cancel on malformed/mismatched responses. Do not assume ACP supports every vendor sign-in or enforcement feature. If ACP adapter fails a required capability, implement an official provider-native adapter behind the same interface. For Claude, a managed Node/TypeScript sidecar may be needed if the official SDK cannot be used directly from Go; keep its protocol and dependencies pinned. This is a narrow internal implementation exception to the preference for Go and plain browser JS.

Phase 0 must demonstrate both subscription flows, including first sign-in and re-auth from the harness/browser, or explicitly identify a blocker. Import only supported auth state; strip usage-based API credential environment variables from launched provider processes where appropriate and verify the actual selected auth mode. Disable independent overage where vendor controls permit; make unknown mode a setup blocker. No browser/session token scraping.

### 8.2 Role profiles and handoffs

| Role | Inputs | Output/validated result | Authority |
| --- | --- | --- | --- |
| Refiner | Issue body, existing context, read-only repo, conversation | Requirements draft, criteria, questions, split/dependency proposal | Suggest only; cannot approve |
| Planner | Approved spec, current base, repository instructions, known dependencies | Versioned plan, path/module hints, subtask DAG, tests, PR strategy | Read-only source |
| Implementer | Approved spec, plan, eligible subtasks, relevant findings/evidence | Checkpoint requests, TDD evidence, commits, summary, responses | Assigned worktree write; orchestrator pushes |
| Reviewer | Approved spec, plan, reviewable diff/head, actual tests, prior findings | Verdict, evidence-backed findings/dispositions, reviewed heads | Independent context, read source and allowed checks; no production edits |
| Release | Driver-approved manifest, verified PR/CI/merge status, outstanding units | Preparation/reconcile request, requested guarded merge, release summary | Tool requests only; no main-branch write |

Record role-specific sessions per card; build context from immutable spec/config/plan and relevant evidence. New role receives a concise structured handoff, not private reasoning or another card's transcript. Reviewer's independent view includes actual diff/tests, not just Implementer's claim. Use repository instructions and role policies but never allow prompts or repo content to overrule hard gates. Subtasks target one PR unit; each card's branch/stack state is prepared before handoff.

### 8.3 Scoped tools

Use local MCP tool endpoints if both selected adapters can enforce a scoped tool list; otherwise typed provider tool bridge with identical domain semantics. Per-run capability token in memory, short lifetime, bound to card/role/generation and tool scopes; no token in prompts or logs. No generic SQL, shell-through-orchestrator or free-form GitHub API tool. Obtain card/run identity from server-side session context; do not trust claimed identity fields.

| Tool | Roles | Validated input and effect |
| --- | --- | --- |
| `get_card_context` | All | Read relevant scoped spec/plan/findings/PR refs |
| `propose_requirements` | Refiner | Draft Markdown, criteria, dependencies/split proposals; no approval |
| `submit_plan` | Planner | Spec/base/config IDs, approach, graph, tests, scope hints; validate DAG and units |
| `ask_driver` | All | Question ID, topic, decision needed, context; set waiting state |
| `record_test_result` | Implementer, Reviewer | Command reference, observed exit/output artefact, revision, classification; service verifies recorded run evidence |
| `request_checkpoint` | Implementer | Subtask, summary, expected workspace/head; broker inspects changes and makes/validates local commit and controlled push |
| `respond_to_finding` | Implementer | Finding ID, challenge/addressed status, rationale/evidence |
| `submit_review` | Reviewer | Reviewed heads, findings/dispositions, checks, verdict, evidence |
| `request_sync` | Implementer, Release | Current unit identity; safe lease/rebase/reconcile, not arbitrary Git command |
| `request_merge` | Release | Manifest/unit identity and expected head; full service validation |
| `submit_handoff` | Applicable roles | Structured summary and evidence refs; domain validates role outcome |

Example review result (illustrative SHA strings, not real commits):

```json
{
  "schema_version": 1,
  "reviewed_units": [{"unit_id": "u-1", "head_sha": "HEAD_SHA"}],
  "verdict": "changes_requested",
  "findings": [{
    "id": "finding-17",
    "severity": "blocking",
    "path": "internal/session/store.go",
    "line": 87,
    "evidence": "test_artefact:ev-22",
    "summary": "Expired sessions are still returned.",
    "disposition": "open"
  }],
  "checks_performed": ["ev-22"],
  "suggested_next": "implement"
}
```

Validate schemas, real IDs, current generation, matching heads, artefact existence, role scope and transition rules. Agent text is never executable workflow logic. Invalid/duplicate tool calls receive explicit structured errors. Use bounded repair attempts and escalation; no unbounded agent self-dispatch.

---

## 9. Git workspace, branch freshness and delivery

### 9.1 Workspace lifecycle and isolation

At eligible build start, trusted Git broker fetches target, creates unique managed branch such as `harness/issue-103/<random-id>` and worktree outside the canonical checkout. For Plan use current designated base/worktree; for Implement use assigned worktree; Reviewer uses read-only view/check workspace on exact relevant head(s) or supported writable scratch for test artefacts without editing production source. Persist local/remote heads, base, dirty state and checkpoint. Never use the driver's checkout for implementation or reset its changes.

Git commands use explicit argument lists (`os/exec`), validated ref/path values, canonical root checks, controlled cwd/env, bounded time/output, and no shell interpolation from issue/agent text. Treat repository config, hooks, filters and executable build/test scripts as untrusted. Use trusted broker configuration and suppress unsafe hooks where feasible, without weakening GitHub policies. Build/test commands run in the restricted execution environment, not with the credential broker's identity. Agents may request commits; orchestrator validates branch and resulting refs; only broker may push. Use limited credentials in broker, not agent env, logs or tool outputs.

**Git worktrees are not a security sandbox.** They share a common Git directory. Native permissions and execution isolation must deny access to other workspaces, target refs, common Git metadata for unauthorised writes, and credential paths. Use role-limited filesystem/tool access, writable scratch/cache and supported runner sandbox/permission modes. Validate attempts involving symlink escape, common Git refs, shell access, credential reads and remote push. If the native runtime can't enforce the required boundary, block that role rather than globally grant access. No claim of adversarial-code containment until tested. Prefer broker-owned Git writes with agents unable to mutate Git metadata; if a native runner requires local Git writes for checkpointing, prove they cannot modify other refs/worktrees or push.

### 9.2 Sync and CI

Fetch at planning, stage/pass checkpoints, on target advance and manual **Sync branch**. Do not rebase while writer active. Compare observed target SHA, branch base and remote head; persist stale/fresh/conflict reason. Rebase only managed branch under lease, or configured merge-from-base if repo policy requires. Push with explicit destination ref and expected old remote head; use `--force-with-lease=<ref>:<expected>` only for owned branch after verified rebase. Unexpected remote head => reconcile, never overwrite. Tests and CI re-run on new revision; material code change invalidates verdict and approval. Conflict resolution is an Implementer task with new evidence; after bounded failed resolution pause for driver.

Draft PR at first eligible commit/push; show PR pending beforehand. Fetch existing matching PR before create/retry. For each unit, record head, base, patch identity, link and remote state. Update description with issue reference (use non-closing reference for intermediates; explicit completion at end), scope and evidence. Mark ready only after reviewer acceptance and required checks. If draft unsupported, explicit setup opt-in for ordinary PR with local WIP status. Read required GitHub rules/checks; do not infer from green icons alone. When no remote CI configured, require driver to explicitly select local quality gates; GitHub rules still mandatory. Associate every test/check with actual evaluated revision. Stale run results cannot satisfy gates.

### 9.3 Stacked PRs

```mermaid
flowchart TD
  M["main @ M0"] --> U1["Unit 1 branch • PR A → main"]
  U1 --> U2["Unit 2 branch • PR B → unit 1"]
  U2 --> U3["Unit 3 branch • PR C → unit 2"]
  U3 --> V["One driver approval • A + B + C"]
  V --> A["Merge A; verify resulting main"]
  A --> B["Retarget/rebase B onto main; review + CI"]
  B --> C["Merge B; verify resulting main"]
  C --> D["Retarget/rebase C; review + CI; merge"]
  D --> Z["Close issue after all merges verified"]
```

Each ordered unit is small and safe to merge independently; the aggregate satisfies the parent issue. No intermediate merges before approval. Before each unit merge, ensure its base is the configured target branch, not a stacked parent still outstanding. After parent merge (including squash/rebase with changed ancestry), compute intended remaining patch relative to the new base, retarget/rebase the child, and revalidate. No cascade of blind merges. If a child conflicts or change equivalence cannot be proven, stop remaining release and return to Review; preserve merged units and their actual outcomes. Resume only outstanding units after gates.

Define patch identity conservatively using deterministic Git diff semantics (no external diff, no textconv, full-index/binary, stable rename policy, include paths, file modes, additions/deletions, binary object identities and submodule refs). Persist exact base/head and canonical diff artefact; hash canonical reviewed patch content plus path/mode identities, not just commit message or Git patch-id. Default to exact canonical comparison; any inability to establish substantive equivalence is a new reviewable change. Validate comparison for squash/rebase, path renames, mode/binary changes, overlap and empty patches. A mechanical rebase may carry forward approval only after recorded equivalence proof, fresh independent review and required checks. Version the canonicalisation algorithm.

---

## 10. Guarded release

### 10.1 Release manifest

A driver release action snapshots immutable:
- card/issue, approved spec revision/hash, effective policy/config version;
- each required PR unit in dependency order, remote PR ID/number, base ref/SHA, head SHA, canonical patch hash, reviewer verdict and relevant check result references;
- aggregate manifest hash, observed remote state and driver action ID/time.

Never update an approved snapshot in place. For unchanged mechanical revisions, append equivalence/revalidation evidence referring to original approval; otherwise revoke and require a new driver action. Store merge result per unit independently. Driver review action is not a native GitHub approval; GitHub-required reviews must be satisfied separately.

```mermaid
sequenceDiagram
  participant D as Driver in harness
  participant W as Workflow
  participant S as SQLite
  participant R as Release coordinator
  participant G as GitHub
  D->>W: Move reviewed card to Release
  W->>G: Refresh issue, PR heads, checks and rules
  W->>S: Commit driver approval and immutable manifest
  W-->>D: Release queued
  R->>S: Claim eligible unit under repo merge guard
  R->>G: Revalidate current head/base/CI/protection
  alt Changed or blocked
    R->>S: Revoke or park with reason; review if needed
  else Release conditions satisfied
    R->>S: Persist merge intent
    R->>G: Request merge with expected head SHA
    R->>G: Read back merge status / resulting commit
    R->>S: Record verified unit outcome
  end
  R->>G: After all units: close issue completed
  R->>S: Mark Done only when closure verified
```

### 10.2 Merge operation invariants

Immediately before each actual merge request, under repository serialisation, confirm:

1. Driver action and manifest still valid; card generation and spec match GitHub issue; dependency eligibility verified.
2. Correct PR identity and current approved/equivalent head, target base ref and known current target SHA, independent accepted verdict tied to that head, no unresolved blockers.
3. Configured checks succeed for current head; GitHub mergeability, merge method, required approvals and branch protection/rules permit merge.
4. No unresolved repository conflict, external modification or unknown remote response. Record current intent, then execute via GitHub merge endpoint with expected head SHA; no direct target push and no protection bypass.
5. Read PR and target outcome, verify merge, persist resulting commit and release step. For a failed/ambiguous response reconcile first; don't retry by creating a new PR. If issue closure fails stay Release with closure pending.

GitHub expected-head SHA protects against a changed PR head, **not an atomic compare-and-swap on target branch**. Local repo lock serialises this harness but not external contributors. Require strict up-to-date branch checks or another supported server-side policy that protects current-base freshness when a repository has concurrent external writers. A final target refetch and mergeability check reduce risk but cannot remove the external race. If strict freshness cannot be guaranteed, surface this during setup and block guarded release for affected policy; do not silently change repository protection. Validate actual GitHub rules and supported methods in Phase 0. If repository requires a merge queue rather than direct guarded merge, expose that as unsupported/blocked unless a tested queue integration can preserve the same explicit approval and final merge verification. Do not claim a queue reservation is a merge.

Merge method is squash by default where allowed; support configured permitted merge/rebase methods after integration tests. No explicit deployment operations. Existing GitHub workflows may deploy on merge; identify and disclose where detectable in setup.

---

## 11. Web interface and API

The companion HTML mockup demonstrates main screens and sample interactions. Production implementation uses server-rendered initial pages and JSON mutations, with SSE updating projections. Use links and buttons for all domain operations; optional drag-and-drop calls the same validated command. No arbitrary stage edits in frontend.

### 11.1 Screen and route map

| UI / browser route (proposed) | Primary interactions | Backend services |
| --- | --- | --- |
| Setup `/setup` | Select repo/target, validate CLI/runtime/GitHub auth, choose gates, set provider connections | Project bootstrap, config, capabilities |
| Board `/board` | Seven columns, search/filters, role/status, start refine, create card, sync | Issue cache, card projection, command service |
| Attention `/attention` | Questions, approval-needed, disagreements, conflicts and failures | Blocker/driver action projection |
| Card `/cards/{id}` | Requirements, role chat, plan, dependencies, findings, diff/PR/CI, activity | Card detail projection and specific commands |
| Execution `/execution` | Running/queued jobs, provider waits, retry reasons, branch sync, pause/stop | Scheduler and supervisor |
| Activity `/activity` | Ordered audit and filtered events, related card links | Event store |
| Agent definitions `/agents` | Edit YAML role settings and Markdown instructions; diff + explicit commit | Config manager |
| Settings `/settings` | Connections/sign-in, policy, concurrency, diagnostics, backup/restore | Config, auth, diagnostics |
 
Driver approval views must display what is being approved. Refinement shows the draft and acceptance criteria; pre-release shows reviewed change set, findings, test/CI state, PR heads/base/freshness and exact disabled-action reason. Driver move to Release is the explicit approval, not an additional confirmation gate. Require clear intentional command selection; drag/drop only when allowed with accessible button alternative.

### 11.2 HTTP API contract

Routes are versioned `/api/v1`. Use application/json, request IDs and explicit command results. Reads expose public projections, not arbitrary storage access. The following is the initial API surface, not a binding to internal table fields.

| Method and path | Purpose |
| --- | --- |
| GET `/project`, `/connections`, `/config` | Project/capability status, effective config and revision |
| POST `/connections/{provider}/signin` | Start supported native flow; display browser URL/code and state, never raw token |
| GET `/cards?stage=&actor=&status=&priority=&q=` | Board projection and counts |
| POST `/issues` | Write-through GitHub issue creation; return operation ID and final card when verified |
| GET `/cards/{id}` | Detail with available actions/disabled reasons, spec/plan/PR refs and version |
| POST `/cards/{id}/commands` | Typed domain command (examples below) |
| GET `/cards/{id}/messages?session_id=&after=` | Public conversation history |
| POST `/cards/{id}/messages` | Submit driver message to selected role/session |
| GET `/cards/{id}/diffs?unit_id=&head=` | Verified revision-bound diff as text/structured safe data |
| GET `/cards/{id}/events?after=` | Paginate persisted activity |
| GET `/jobs`, `/activity`, `/operations/{id}` | Ops projections and pending result |
| POST `/jobs/{id}/commands` | Pause/retry/cancel with same domain guards |
| POST `/sync` | Schedule GitHub reconciliation |
| POST `/config/validate`, `/config/commit` | Resolve/validate config; show diff; explicit expected-revision commit |
| GET `/events?after={cursor}` | SSE stream for project, replay then live |
| POST `/backups`, `/diagnostics` | Background export; use stopped restore flow |

Mutations require stable driver request ID (idempotency key) and expected version/revision for relevant object. Same request key with different payload => reject conflict. HTTP 202 for accepted pending operations; 200/201 only when stated local/remote outcome is confirmed. 409 stale version/conflict; 422 invalid command/schema; 403 wrong origin/capability; 503 dependency unavailable. Stable machine-readable error code and human message in all failures.

```json
{
  "command_id": "driver-request-uuid",
  "type": "approve_release",
  "expected_state_version": 41,
  "payload": {
    "spec_revision_id": "spec-3",
    "reviewed_manifest_candidate_id": "candidate-9"
  }
}
```

Service reconstructs and verifies the manifest from authoritative records and remote observations, not user-supplied SHA strings. A candidate is a short-lived identified projection visible to the driver. If it has changed, reject stale candidate and refresh review display.

```json
{
  "command_id": "driver-request-uuid",
  "operation_id": "op-uuid",
  "status": "pending",
  "state_version": 41,
  "message": "Verifying reviewed PRs and current checks"
}
```

SSE event envelope: `id: <event sequence>`, `event: card.updated | run.event | operation.updated | connection.updated | resync`, JSON public payload (card/run ID, version, explicit status/delta). Initial read returns a consistent snapshot plus event cursor. Client reconnects via `Last-Event-ID` or explicit cursor; server replays events with greater sequence then streams live without gaps (subscribe/replay high-watermark protocol). If cursor is unavailable, send resync signal and refresh projection; do not stream endless stale events. Heartbeats, bounded subscriber buffers and backpressure handling; no long-running read transaction. Browser refresh/close never affects scheduling.

### 11.3 Local web security and usability

- Bind loopback only; validate Host and Origin, exact origin for SSE/commands, CSRF synchroniser token and SameSite cookie, no permissive CORS. Reject DNS-rebinding and cross-origin mutations. Use secure-context-compatible local browser patterns without pretending HTTP loopback is remote-safe. No unauthenticated LAN exposure.
- Agent tool endpoint separate from UI command authority, local per-run authentication; prevent child agents from using UI CSRF/session context (including access to browser data), and enforce tool role checks. Phase 0 validate agent cannot call driver gate via network. If reliable isolation is absent, block unsafe execution.
- Autoescape templates; render code/diff/logs as text (not HTML). Sanitize Markdown, allowlist link protocols, no untrusted scripts; restrictive content security policy, no remote resources. Treat issue content and agent messages as data.
- Status text/icons as well as colour. Keyboard focus and accessible forms, buttons for drag actions, responsive desktop layout. Show run progress/errors without raw log flood; optional diagnostic pane. Never expose tokens in browser UI.
- Maintain UI state from server projections; do not mark merge completed optimistically. Disable duplicate clicks while operation pending, allow safe retry with same command ID.

---

## 12. Configuration and engineering policy

Repository files are version-controlled (proposed):

```yaml
# .harness/project.yaml — illustrative, validate schema in Phase 0
schema_version: 1
target_branch: main
scheduling:
  max_active_build_cards: 2
  max_review_passes: 3
  run_timeout: 60m
  provider_limits:
    codex: 2
    claude: 2
quality:
  tdd: required
  checks:
    - id: unit
      argv: ["go", "test", "./..."]
    - id: vet
      argv: ["go", "vet", "./..."]
  ci_mode: github
git:
  sync_strategy: rebase
  merge_method: squash
  allow_ordinary_pr: false
roles:
  refiner: {runner: codex, instructions: roles/refiner.md}
  planner: {runner: codex, instructions: roles/planner.md}
  implementer: {runner: codex, instructions: roles/implementer.md}
  reviewer: {runner: claude, instructions: roles/reviewer.md}
  release: {runner: codex, instructions: roles/release.md}
```

Project may use either provider for all roles or explicit mixed assignment; model/effort are per role and validated against runner capabilities. No credential fields, paid fallback or arbitrary role escalation in configuration. Role-specific values override repo defaults only within hard role permissions and safety gates. Validate schema, unknown keys, allowed path roots and command arguments; show effective policy before committing. New config applied at defined run boundaries; existing runs retain immutable snapshot. Material quality/release policy changes require revalidation of affected active cards. UI writes explicit versioned config edits with visible diff and driver-confirmed commit through safe Git workflow; avoid overwriting uncommitted driver files. Commit/config changes must respect repo policy; never push directly to protected target.

TDD evidence is a first-class artefact: recorded failing test before corresponding behaviour, command exit/output, green evidence after change, refactor/checkpoint and code identity. For non-behavioural or infeasible cases require documented exception and alternative evidence for independent reviewer. Do not trust a narrative as proof of TDD. Respect `AGENTS.md`, `CLAUDE.md`, project practices and approved scope. Pin prompts/instruction references to config snapshots.

---

## 13. Observability and operations

Structured records include project/card/role/run/attempt IDs, generation, job wait reason, provider cooldown, command duration/exit, external operation identity, branch HEAD/base, merge result and state transition. Redact known credentials and sensitive payloads before persistence or display; do not collect hidden model traces. Public transcripts and selected evidence may contain project code; keep local and include only explicitly requested diagnostics. No external analytics by default.

Operational indicators: queue depth by role/reason, active runs, oldest eligible wait, card cycle time, review passes/episode, blocked duration, provider wait, branch drift, last sync, failed/reconciled operations and merge outcomes. Use SQLite-derived metrics and local logs rather than a separate monitoring stack.

Proposed non-functional test targets on a representative Mac with 500 issues: cached board render p95 under 500 ms, command acknowledgement p95 under 250 ms for local validation (external operations asynchronous), event delivery typically under one second after durable commit under normal local load. A provider/GitHub delay must not freeze UI. Performance targets require measurement; not claims of demonstrated results.

---

## 14. Architecture decision records

Record these as separate Markdown ADRs under `docs/adr/` when scaffolding the repo; retain IDs and update status after feasibility. **Accepted product constraint** means an approved requirement; engineering implementation is proposed unless tested. Supersede decisions through a new record, not silent edits.

### ADR-001 — Local modular monolith
**Status:** Proposed implementation.  
**Context:** Single driver, local macOS, project-specific process; complex durable coordination but no distributed service requirement.  
**Decision:** Go modular monolith with embedded UI, SQLite and managed subprocesses. One live dispatcher per repository.  
**Alternatives:** Kubernetes/kagent-style deployment; split frontend/API/worker service; generic durable workflow platform.  
**Consequences:** Low installation burden, straightforward recovery and testing. Requires explicit internal module boundaries, worker supervision and local coordination. No horizontal scaling.  
**Validation:** Start two distinct projects; reject duplicate same-repo launch; close browser without interrupting work.

### ADR-002 — GitHub backlog, SQLite execution
**Status:** Accepted product constraint; proposed relational schema.  
**Context:** Backlog survives application replacement; execution requires local durable state and fast reads.  
**Decision:** GitHub Issues authority; local cache, approvals, jobs, evidence and event stream in one project SQLite; shared tiny registry separately. Journal external effects.  
**Alternatives:** SQLite-only backlog, GitHub Projects as workflow state, Git-backed logs, remote PostgreSQL.  
**Consequences:** Clear authority and offline cached reads; eventual consistency and conflict handling are required. No claim of cross-system atomic writes.  
**Validation:** External issue edit, failed write, ambiguous create, restart, closure reconciliation, consistent restore.

### ADR-003 — Native subscription runners behind ACP
**Status:** Conditional on Phase 0.  
**Context:** Subscription usage and no CLI interaction are hard requirements. Provider-native tools already execute coding loops.  
**Decision:** ACP as preferred Go client protocol; official Codex/Claude native adapters if needed for supported subscription authentication or capabilities. Contract normalises lifecycle; block incompatibility.  
**Alternatives:** Strands, custom tool loop using direct API, unofficial token proxies, controlling interactive terminal UI, OpenCode.  
**Consequences:** Preserves supported auth and future runtime flexibility. ACP/SDK behaviours and permission controls must be proven, not assumed; possibly narrow native sidecar. No automatic provider/API fallback.  
**Validation:** AC-19 plus billing/overage, cancellation, questions, resume, structured outputs and isolation on both providers.

### ADR-004 — Fixed workflow with durable jobs, not generic workflow DSL
**Status:** Proposed implementation; human gates and bounded loop accepted.  
**Context:** Five roles, seven visible stages, bounded review loops, dependency DAGs.  
**Decision:** Typed commands, transactional transitions and durable job leases; separate status/assignment; explicit review episodes.  
**Alternatives:** Agents directly routing each other, YAML workflow engine, distributed message bus.  
**Consequences:** Deterministic guards and testability; changes to workflow require code/migrations. Role policy remains configurable.  
**Validation:** Transition-table tests, invalid state property tests, three reviews escalation, stale-generation rejection and no unapproved build/release.

### ADR-005 — Worktree isolation and broker-owned remote Git
**Status:** Conditional on enforcement feasibility.  
**Context:** Concurrency must preserve original checkout and other cards; remote push/merge authority is sensitive.  
**Decision:** Unique managed branch/worktree per unit, leases, role filesystem/process restrictions and credential-isolated broker. Worktrees alone are not a security boundary.  
**Alternatives:** Shared checkout; full independent clones; containers/VMs per runtime.  
**Consequences:** Efficient shared objects; common Git metadata needs restricted access. May require additional supported isolation mechanisms or independent clones if enforcement fails.  
**Validation:** AC-05/12, symlink and common-metadata escape tests, concurrent work, dirty main checkout preservation.

### ADR-006 — Release manifest and serial, verified merges
**Status:** Accepted gate semantics; proposed verification design.  
**Context:** Driver must approve exact reviewed scope; rebase and stack drift can change code.  
**Decision:** Immutable approved manifest; expected-head verification, strict freshness policy where external writers exist, conservative patch equivalence and revalidation, one merge per repo.  
**Alternatives:** Merge by PR number only; merge all stacked PRs automatically; require approval after every mechanical rebase; always use GitHub merge queue.  
**Consequences:** Safe conservative pauses, possible repeated checks and review. GitHub expected head is not target CAS; protection/queue compatibility must be validated.  
**Validation:** AC-11/13–15; external head change, target race, parent squash, descendant conflict, externally merged PR, ambiguous merge.

### ADR-007 — Server-rendered HTML and SSE
**Status:** Proposed implementation.  
**Context:** Desktop local app, small set of rich operations; live agent output, resilient browser reconnect.  
**Decision:** Go templates with HTML/CSS/plain JS, HTTP commands and SSE persisted cursor.  
**Alternatives:** React SPA, WebSocket for all actions, desktop native GUI.  
**Consequences:** Minimal frontend dependencies, straightforward same-origin controls; custom small JS for board/chat/reconnect.  
**Validation:** Browser refresh/replay, inaccessible action prevention, keyboard workflows, large logs, untrusted Markdown/XSS tests.

### ADR-008 — Durable intent, reconciliation and recovery
**Status:** Proposed implementation.  
**Context:** Mac sleep/restart, provider timeouts, ambiguous writes, partial stack merges.  
**Decision:** State + events in same transaction, durable operation intents, lease fences, native resume when safe else checkpoint reconstruction.  
**Alternatives:** In-memory queue, replay every action, full event sourcing, third-party workflow persistence.  
**Consequences:** More explicit failure states and storage tests; no blind mutation retry or duplicate logical review count.  
**Validation:** Kill process at each journal boundary, recover with real/fake GitHub, reboot/cooldown and storage restore.

### ADR-009 — Versioned agent policy and typed tools
**Status:** Accepted repo-level/role-level policy and collaboration; proposed mechanism.  
**Context:** Different repos and roles require TDD, engineering rules, structured handoffs and restricted capabilities.  
**Decision:** Repo YAML/Markdown with immutable run snapshots, typed MCP/equivalent gateway and independent reviewer context.  
**Alternatives:** Prompt-only instructions; DB-only agent definitions; unconstrained agent-to-agent chat.  
**Consequences:** Auditable/portable config, explicit schema governance, bounded tool errors. Actual enforcement required beyond prompts.  
**Validation:** Invalid output, forged role identity, config changes mid-run, no source edits by read-only roles, test evidence/workflow integrity.

---

## 15. Feasibility spike (Phase 0) — mandatory before production integration

Use a driver-owned disposable GitHub repository and authorised subscriptions. No real production merges, no API charges. Demonstrate live results, record tested versions, account mode and observations; a mock runner cannot satisfy this gate.

| Spike | Evidence / pass criterion | If not demonstrated |
| --- | --- | --- |
| P0-01 Codex subscription | First sign-in/reuse, supported subscription mode and no terminal interaction; stream turn, tool, question, cancel, resume/recover | Test official Codex App Server adapter; otherwise block Codex |
| P0-02 Claude subscription | Same criteria using supported Claude subscription/SDK path; verify overage policy | Test official Agent SDK bridge; otherwise block Claude |
| P0-03 Role isolation | Deny cross-worktree/common metadata writes, credential access, UI-driver-gate calls, remote push/merge; prove reviewer read-only and permitted tests | Evaluate stricter supported isolation/independent clone; block unsafe role |
| P0-04 ACP and structured tools | Version handshake, capabilities, typed tool outcomes and bounded cancellation; both runners contract tests | Use official native adapter for unsupported features; no provider switching |
| P0-05 GitHub auth | UI/browser/device flow, secure credential storage, controlled Git push, token absent from child environment/logs | Validate official alternative GitHub OAuth/device integration; no manual terminal requirement |
| P0-06 Issues/dependency API | CRUD/conditional reads/pagination, native dependency add/remove, conflict and closed-state handling | Surface repo capability blocker; no silent alternate backlog |
| P0-07 PR/CI/protection | Draft creation first commit, mark ready, checks tied to head, protected merge with expected SHA, denial and external target race policy | Explicit draft/local-check opt-ins only per PRD; otherwise block release |
| P0-08 Stacks and equivalence | 2–3 units, parent squash, retarget/rebase, exact unchanged patch verification and altered/conflicted patch rejection | Defer unsafe merge implementation until corrected; do not silently treat stack as single change |
| P0-09 Durable restart and quota | Kill/wake at adapter and GitHub operation boundaries, cooldown shared across projects, no duplicate dispatch | Fix state/lease contracts before autonomous build |

Phase 0 output: integration report with tested platform, native runtime and protocol versions, auth/usage evidence (redacted), permissions tests, failed capabilities, chosen adapters, repository-policy prerequisites and updated ADR statuses. Escalate a hard requirement failure to driver; do not replace it with API-key billing or disabling permission safeguards.

---

## 16. Implementation plan and test strategy

Use small independently reviewable implementation tickets and stacked PRs only where warranted. The harness itself should be built using TDD and the same two-stage human gate concept wherever possible. Stabilise module contracts before parallel work. Each phase ends in runnable increment; no big-bang merge.

| Phase | Work packages and dependency | Exit test / PRD mapping |
| --- | --- | --- |
| 0 Feasibility | P0-01 to P0-09; runtime proof, auth/permissions and GitHub/stack spike | AC-19 plus prerequisite integrations; ADR-003/005/006 resolved |
| 1 Foundation and backlog | Go skeleton and embedded UI; SQLite migrations/registry; state/event service; GitHub cache and journal; setup/board CRUD/dependencies | FR-01/02/05–09/11/28; AC-01/02/04 |
| 2 Refinement | Runner contract + scoped tools; session/transcript/stream; draft criteria; approved spec write-through | FR-03/04/06/13/14/18/19/29; AC-03/09/19 |
| 3 Build | Durable claims, workspaces, planner/subtasks, TDD checkpoint, draft PR/checks, review finding lifecycle, limit/cooldown, attention/execution | FR-15–24/28/29; AC-05–08/10/12 |
| 4 Pre-release and release | PR/CI detail, manifest, branch sync/equivalence, sequential stacks, guarded merge and verified issue closure; recovery/cancel | FR-10/12/23–27; AC-11/13–17 |
| 5 Hardening | Restart/fault tests, cross-project quota, UI configuration commit, backup/restore, accessibility, packaging and docs | FR-20/28–30 and NFRs; AC-18/20; all acceptance tests rerun |

### 16.1 Test layers and release criteria

**Unit:** table-driven transition/permission tests, invalid generation/versions, DAG/cycle graph, priority aging, review episode count, release manifest hash and unchanged-vs-changed patch decision, role context, config schema and redaction.

**Store/integration:** real temp SQLite, migrations/restore, concurrent claims and lease expiry, foreign keys, transactions, event ordering/replay. Temporary real Git remote + multiple worktrees for overlap, dirty checkout, branch compare, controlled push with lease, conflict, squash/stack tests. Fake GitHub/runner services inject errors, delayed responses, rate-limit signals, duplicate messages and ambiguous effect outcomes; contract tests compare real Phase 0 observations against fakes.

**Fault injection:** kill subprocess/harness immediately before external effect, after effect but before local commit, after local commit but before SSE, during rebase/push, after stack parent merge before child retarget, before issue closure; verify no duplicate effects and preserved approval/counters. Simulate unavailable GitHub, provider cooldown, stale/dead PID, external issue closure/reopen, and unexpected head.

**Browser:** verify all main screen routes, filters, details, refine chat/approval, role interactions, disabled invalid moves, driver release, live events/replay, config diff, keyboard actions, malicious Markdown/logs as inert text, same-origin/CSRF rejection. Mockup is visual reference; tests target production service and state transitions.

**Real acceptance:** repeat PRD AC-01 through AC-20 on approved disposable repo/subscriptions. Test no paid fallback, repo policy denial and all destructive/security operations using scoped fixtures. Run go fmt, go vet, go test -race ./..., static analysis where configured and integration/browser tests in build CI. Produce installable native binary and operations guide. Block release for unproven critical integrations, data loss/duplicate merge risks or bypassable approvals. No requirement to deploy the harness.

---

## 17. Primary references and version validation

These references guide implementation; they do not prove compatibility with the driver's installed runtimes or account plans. Phase 0 must check current documentation, supported subscription mode, versions, API shapes and actual behaviour.

- Go: [net/http](https://pkg.go.dev/net/http), [html/template](https://pkg.go.dev/html/template), [database/sql](https://pkg.go.dev/database/sql), [modernc SQLite](https://pkg.go.dev/modernc.org/sqlite).
- SQLite: [WAL](https://www.sqlite.org/wal.html), [backup](https://www.sqlite.org/backup.html), [foreign keys](https://www.sqlite.org/foreignkeys.html).
- ACP: [Introduction](https://agentclientprotocol.com/get-started/introduction), [transports](https://agentclientprotocol.com/protocol/v1/transports), [session setup](https://agentclientprotocol.com/protocol/v1/session-setup), [authentication](https://agentclientprotocol.com/protocol/v1/authentication).
- Native runners: [Codex ACP](https://github.com/agentclientprotocol/codex-acp), [Claude ACP](https://github.com/agentclientprotocol/claude-agent-acp), [Codex App Server](https://learn.chatgpt.com/docs/app-server), [Codex authentication](https://learn.chatgpt.com/docs/auth), [Claude Agent SDK](https://code.claude.com/docs/en/agent-sdk/overview), [Claude SDK subscription usage](https://support.claude.com/en/articles/15036540-use-the-claude-agent-sdk-with-your-claude-plan).
- GitHub: [Issues](https://docs.github.com/en/rest/issues/issues), [dependencies](https://docs.github.com/en/rest/issues/issue-dependencies), [PR REST API including merge](https://docs.github.com/en/rest/pulls/pulls), [merging PRs](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/merging-a-pull-request), [REST best practices](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api), [GitHub CLI auth login](https://cli.github.com/manual/gh_auth_login), [auth token](https://cli.github.com/manual/gh_auth_token).
- Git: [worktree](https://git-scm.com/docs/git-worktree), [push](https://git-scm.com/docs/git-push), [diff](https://git-scm.com/docs/git-diff).
- Future runtime reference: [Strands SDK](https://strandsagents.com/docs/user-guide/sdk/), [OpenCode SDK](https://opencode.ai/docs/build/sdk/), [Symphony specification](https://github.com/openai/symphony/blob/main/SPEC.md).

**Engineering handoff:** Begin with Phase 0, not the Kanban CSS. The critical risks are supported subscription integration, enforceable permissions and current-head release/recovery semantics. Once validated, build the fixed workflow against fake adapters and durable invariants concurrently with the UI. Treat the PRD as the product contract, this specification as the proposed technical baseline, and the mockup as the UX reference.
