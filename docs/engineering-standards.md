# Local Agent Orchestrator — Engineering Standards

**Version:** 1.2  
**Date:** 22 December 2026  
**Status:** Adopted contributor standard for this repository  
**Audience:** Human and AI agents implementing the harness

## 1. Purpose and authority

These standards apply to the engineers building the local agent orchestrator, not to the five initial runtime role definitions. They operationalise the PRD, technical specification and Phase 0 feasibility plan; they do not replace product acceptance criteria. `AGENTS.md` is the short, repository-root contributor guide. This document defines more detailed practices, test expectations and review criteria. It is the authoritative engineering standard for this repository and applies in place of the general home-projects standards.

**MUST** denotes a requirement. **SHOULD** denotes a normal practice for which a documented, proportionate reason may justify deviation. **MAY** denotes an optional approach. Variations in proposed operational defaults may be recorded in a ticket/ADR; deviations from approved product requirements need the driver's explicit decision. Do not resolve a conflict by silently loosening a permission, billing, data integrity or release guard.

Canonical handoff layout (proposed; retain filenames when copying the supplied artifacts):

- Root `AGENTS.md`.
- `docs/agent-orchestrator-prd.md`, `docs/agent-orchestrator-technical-spec.md`, `docs/harness-mockups.html`.
- `docs/technical-feasibility-test-plan.md`, `docs/engineering-standards.md`, `docs/feasibility-results.md` (created by executing the plan).
- `docs/adr/` for versioned decisions and `docs/contracts/` for formal interfaces when established.

The separately commissioned backlog, detailed acceptance tests and product role definitions are not included in this standard. When delivered, add them to the normal repository instructions.

## 2. Engineering principles

1. **Deliver in small slices.** Each change provides observable behaviour, a risk reduction or a concrete enabling contract. Avoid large parallel changes in tightly coupled parts of the system.
2. **TDD and continuous integration.** Fail a meaningful test first, make it pass with the least code, refactor while preserving behaviour, integrate frequently.
3. **Simplicity and reversible decisions.** Prefer understandable modular code and a small verified dependency set. Build for current requirements, not future distributed deployment.
4. **Own quality at the boundary.** Runtime permission, scheduling and release checks are domain-controlled, transactional and testable. Agent responses are untrusted input.
5. **Evidence over assertion.** Record real test output and reviewed revision. Make unknown, not tested, blocked and failed states explicit. Never invent successful operations or review evidence.
6. **Fail safely.** Recovery, subscription-only usage, data integrity, driver control and workspace isolation outrank throughput. Do not automate around a missing capability.
7. **Improve continuously.** Address meaningful design debt encountered in scope; defer out-of-scope changes into new candidate issues. Capture lessons in ADRs or tests instead of silently expanding a feature.

## 3. Product and architectural constraints

Preserve the approved authority boundaries:

| Concern | Required invariant |
| --- | --- |
| Backlog | GitHub Issues authoritative; SQLite cache must be rematerialisable without losing remote issue semantics |
| Execution | Project SQLite authoritative for approvals, workflow, leases, counters, events and run state |
| Code and PRs | Git/GitHub authoritative for actual refs, reviewed revision, CI and merge outcome |
| Authentication | Supported subscription-native auth; GitHub credentials in trusted broker/native store; no raw credential or paid fallback in agent environment |
| Human gate | Refinement approval verified before eligible build; release approval tied to reviewed spec and PR manifest; never inferred from free text |
| Review | Independent assessment, stable findings, default maximum three complete unsuccessful passes, escalation rather than infinite loops |
| Concurrency | Separate managed workspaces, one writer each, durable generation/lease fencing and one merge per repository |
| Release | Guarded merge only, no direct target push or explicit deployment; verify all required units before issue closure |
| Recovery | Preserve user changes; reconcile actual state before retry; no duplicate logical effects or fabricated success |

Use Go's modular monolith and embedded browser UI as the proposed baseline. SQLite, native managed processes, ACP/native runner interface, GitHub APIs, scoped tools and SSE are integration points. Apply ADR decisions only at their validated status. Do not introduce a generic agent framework, task queue service, external database, cloud service, runtime container system or JS SPA because it seems convenient. A change to a foundational decision MUST be justified, tested and proposed in an ADR before implementation. Additional isolation may be required if the original candidate fails Phase 0; do not assume a worktree is adequate.

## 4. Delivery workflow and ticket hygiene

### 4.1 Start and scope

Read the active issue, approved acceptance criteria and dependency status. Validate branch, base, current uncommitted files and contract versions. Only the assigned issue's requirements are in scope. Define a focused slice with a test plan and expected interfaces before coding. Prefer behavior-oriented naming and acceptance criteria.

If work is larger than a comfortably reviewable increment, propose independently useful slices or an ordered PR stack. The driver controls changes to primary ticket scope and backlog; internal implementation subtasks do not need independent driver approval. Dependencies MUST be explicit rather than inferred from an issue number in prose. Finish a dependency or stabilise its contract before starting a dependent implementation; do not spawn artificial parallel work.

Suggested initial size heuristic: target a change a reviewer can understand in one focused sitting; keep source edits small (roughly 100–400 substantive lines where natural). Do not game a line-count target, split a single invariant across broken commits or reject a legitimate cohesive larger change solely by size. Reviewability and independently passing checks matter more than the heuristic.

### 4.2 Git and PR practices

- Work on authorised topic branches, e.g. `harness/issue-<number>/<unit>` for managed delivery; contributor branches use repo convention. Never edit/reset the driver's canonical checkout or another card's worktree.
- Check status, refs and ownership before checkout/sync. Preserve unrelated uncommitted/untracked files. Never run destructive reset/clean, force-push a shared branch or rewrite target history to simplify development. For broker-owned branch sync, technical spec's explicit expected-head lease is mandatory.
- Commit messages MUST follow [Conventional Commits](https://www.conventionalcommits.org/) (`type(scope): subject`), with a descriptive imperative subject. A `commit-msg` hook and a CI check enforce the format. Commit coherent steps; use existing project convention for issue IDs. Test and behaviour change can be in one reviewable commit; evidence of observed red MUST still precede green. Do not leave broken intermediate commits exposed as a releaseable unit.
- Draft PR as soon as an eligible real commit is pushed during managed workflow; do not create an artificial change merely to open PR. Tie PR to parent issue, never auto-close issue in intermediate stacked PR. Preserve approved stack ordering. Reconcile remote changes before retries.
- Keep PR current with small checkpoint syncs, not continuous rebase while an agent edits. Re-run relevant tests/checks after ref changes. If reviewed content changes, invalidate stale approval; only documented equivalence plus fresh independent review/CI permits carry-forward.
- Respect repository approvals/checks and branch rules. The local driver action is not a substitute for external required review. Never push target directly or bypass protections. Merge only under actual authorised release path; issue closes only when all required merges are confirmed.

### 4.3 PR and handoff format

Include the issue reference (non-closing for managed/intermediate PRs), intent, scope and implementation summary; list tests actually run, results and revision; describe data/API/config changes, risks and known limitations; explain exclusions and unresolved findings. Link or attach redacted evidence rather than massive raw logs. Keep the description aligned with current diff.

Suggested compact Markdown:

```markdown
## Why
Issue #<number>; approved requirement / slice.

## What changed
- <behaviour and affected boundary>

## Validation
- Head/base: <verified SHA/ref>
- Red: <test, observed expected failure>
- Green/refactor: <actual commands/results>
- Other checks: <pass/fail/not run with reason>

## Review focus and rollout implications
- <invariant, migration/compatibility, operational risk>
- <known non-blocking limitation or none>
```

## 5. Go standards

### 5.1 Toolchain and dependencies

- All development MUST happen in the dev container defined in `.devcontainer/`, for human and AI contributors alike. It pins the Go toolchain and project tools; change them there, not on the host. Two kinds of work run on the Mac host instead: checks that need real macOS (native builds and tests, process and filesystem isolation, browser checks) and authorised live tests with provider subscriptions. The container is Linux, so a pass inside it is not evidence of macOS behaviour. Never copy or mount provider or GitHub credentials into it; push and open PRs from the host.
- Pin the supported Go version and modules in `go.mod`/`go.sum`; verify clean dependency resolution/build. The production target is macOS. Validate architecture compatibility on actual supported Macs in Phase 0, not just compile targets.
- Prefer standard library `net/http`, `html/template`, `embed`, `encoding/json`, `database/sql`, `os/exec`, `context`, `log/slog` and `testing`. Follow approved SQLite/YAML/runner choices from validated specification.
- Add dependencies only after checking licence, maintenance, trust, footprint, necessity and version pin. Explain why existing packages/stdlib cannot meet the requirement. Avoid a new framework, ORM or code generator merely to reduce a few lines. Do not fetch/execute unpinned installer scripts or runtime packages.
- Renovate MUST manage dependency updates for every ecosystem in the repo: Go modules, GitHub Actions, pre-commit hooks and pinned tool versions. Renovate MUST NOT automerge; every update PR needs passing CI, review and driver-authorised merge. Provider adapter and runtime updates also need the runner contract tests, plus opt-in live tests where behaviour could change.
- Any necessary native provider SDK/sidecar must be isolated behind runner contract; pin its runtime and dependencies, supervise it, and test protocol compatibility. Browser remains plain HTML/CSS/JS. No provider API credentials in go test, CI or environment fixtures.
- Production pure-Go build choice and race testing are different concerns: validate race toolchain support where used; do not imply production requires a C toolchain solely because a test environment does.

### 5.2 Design and source conventions

- Use cohesive packages within technical specification §3.3: `domain`, `workflow`, `scheduler`, `store`, `events`, `agent`, `tools`, `github`, `workspace`, `release`, `config`, `web` and diagnostics as justified. No cyclic imports. Keep domain free of concrete HTTP/SQL/provider SDK dependencies.
- Define interfaces at effect boundaries or caller needs; inject clocks, generators, runner, GitHub and Git command executor for deterministic tests. Avoid interface-per-class and global service locators. Use constructors to make dependencies explicit.
- Use typed enums/IDs and validated structs for stage, status, actor, generations and outcomes. Store stage and assignment separately. Centralise transition guards; no arbitrary field setter or raw SQL bypass.
- Idiomatic names, narrow responsibilities, small functions that express one concern. Use gofmt. Comments explain contracts, safety assumptions and non-obvious choices (not restating code). Export only what is necessary; document exported API. Avoid misleading magic constants and duplicated policy rules.
- Return errors with context (wrap using `%w` when preserving cause); classify failures at domain boundary. Check all materially relevant errors, including close/flush/transaction/child exit. No broad catch-and-ignore, fatal in libraries or panic on routine validation.
- Explicit context, timeout, cancellation and shutdown on I/O, subprocess and long worker operations. Use bounded buffers/queues. Choose appropriate ownership of channels and goroutines; ensure no leaks or double close. Avoid unbounded polling and unbounded retries.
- Unit tests beside code (`*_test.go`), fixtures under `testdata/`. Reserve repository-level integration/e2e directories for multi-module and runtime tests.

### 5.3 Configuration

- Repo-owned `.harness/` YAML/Markdown is the product's proposed config source; no secret fields. Version schema, validate unknown keys and invalid paths/commands, include exact input versions in immutable run snapshots. Default to required TDD and approved role limits.
- Never apply a new model/role/policy silently to an active run. Effective policy changes take effect at explicit boundaries; material requirement/release policy changes trigger revalidation.
- UI edits show diff and require explicit commit flow; preserve unrelated checkout edits and existing repository rules. Contributor instruction files and runtime role prompts are separate.
- Small schema changes documented in the ticket, validated by tests. Reject malformed values and unsafe default permission expansion. No config-only disabling of hard product guards.

## 6. Test-driven development and quality

### 6.1 Red–green–refactor (mandatory for new behaviour and fixes)

1. Derive a meaningful observable assertion from an approved acceptance criterion. Write the smallest test that fails for the intended reason. For a bug, reproduce actual failure before changing behavioural code.
2. Run focused test and capture actual command, expected/observed failure and relevant fixture/code identity. A missing package or syntax error alone does not prove a behaviour regression.
3. Make the minimal implementation pass; run focused test again and record result.
4. Refactor to remove incidental duplication/complexity, preserve behavior and run broader tests. Commit coherent implementation and regression coverage.
5. Review tests independently: would they fail if behaviour were wrong, are negative/boundary cases covered, are assumptions realistic? Avoid testing only mocks or implementation internals.

For a pure documentation, formatting, dependency or refactor-only change, or a genuinely infeasible red test, record why and what alternative validation was performed (existing regression suite, static checks, schema validation, reproducible manual test, characterization tests). Reviewer assesses proportionality. Never delete, weaken or skip an existing regression check just to get green; update only when approved behaviour changed, with explicit evidence. Do not fabricate test logs.

### 6.2 Test layer selection

| Layer | Required behaviours | Technique |
| --- | --- | --- |
| Unit | Domain transitions and guards, DAG, priority, findings, manifest decision, redaction, config validation | Deterministic table-driven `testing`, fake clock, no network |
| Repository/store | Migrations, constraints, atomic state + event + next job, claims/fences, cursor replay, backup/restore | Real temporary SQLite; concurrent clients; separate temp dirs |
| Git | Dirty checkout protection, ownership/path checks, stale push, stack retarget/equivalence, conflicts | Real temporary repos and worktrees; local bare remote by default |
| Adapter contract | Normalized events, errors, capability negotiation, questions, role/result scoping, cancel and restart | Same cases for deterministic fakes and validated native adapters; httptest for remote |
| Failure/recovery | Crash before/after effect and commit, ambiguous remote response, partial merge, lease expiry, cooldown and auth loss | Fault injection at exact boundary, real subprocess representative tests, no sleeps in fake time |
| Web | Commands/replay, actionable blocker/error, keyboard/drag alternatives, diff/tab/chat, CSRF and escaping | httptest + browser tests (Playwright development-only); no browser JS framework |
| Real integration | Supported subscription-only operation, actual role permission, GitHub dependency/CI/merge rules, actual filesystem/process isolation | Explicitly authorised Mac, disposable repo, test account/subscription; bounded test workload |

Tests SHOULD be isolated, deterministic and fast. Use `t.TempDir`, `t.Cleanup`, controlled fixture data, `httptest`/fake runner, injected clock or synchronization points rather than brittle sleeps. Concurrent tests MUST assert ownership, liveness and ordering rather than merely rerun many times. Make every negative scenario prove *no forbidden side effect* as well as error. When testing restart, inspect durable database and actual remote/filesystem effects afterward, not only return value.

Default unit/CI suites MUST NOT require GitHub tokens, active subscriptions, paid model calls or real repo mutation. Separate live tests with explicit opt-in, disposable repository validation and driver-approved execution. If live account/rules not available, report not run or blocked. Never simulate a live success.

### 6.3 Coverage and common verification

Prioritise coverage of **risk and branches in guards**, not a superficial global percentage. Every changed domain guard, approval, merge condition, auth decision, migration, quota/error handler and recovery branch needs positive and negative tests as applicable. An initial coverage report helps identify gaps; no arbitrary percentage target substitutes for evidence. If an area cannot be tested automatically, document remaining risk and a repeatable manual check.

[`just`](https://github.com/casey/just) is the task runner. Once the Go repo is scaffolded, a `justfile` at the repo root MUST provide these recipes; contributors, hooks and CI use them rather than duplicating their commands:

| Recipe | Behaviour |
| --- | --- |
| `default` | Runs `just --list` |
| `setup` | Installs pinned tools, project dependencies and the pre-commit hooks |
| `fmt` | Formats code in place |
| `lint` | Checks without modifying files: `gofmt -l .` (fails if any file is listed), `go vet ./...`, `git diff --check HEAD`, `shellcheck` on `scripts/`, `actionlint` |
| `test` | `go test ./...` |
| `race` | `go test -race ./...` |
| `check` | Runs `lint`, `test`, then `race` |
| `scan` | Runs the secret scan and the dependency vulnerability scan |
| `build` | `go build -o bin/harness ./cmd/harness` |
| `run` | Runs the harness locally |
| `migrate` | Applies pending database migrations, once the project database exists |
| `clean` | Removes build output and caches |

The baseline before review is `just check` and `just build`.

Pre-commit hooks MUST be configured in `.pre-commit-config.yaml` at pinned versions. They run the formatter and linter, scan staged changes for secrets and check the commit message format. Hooks give early feedback only; CI repeats the checks and remains authoritative. Do not skip hooks to get a commit through.

Formatting check requires no unintended listed files; run gofmt on changed Go files. Run focused package tests during development; run full suite and relevant integration/browser/migration tests for review. `go test -race` on supported tooling; record not run if unavailable locally and require approved CI result for the reviewed revision. A failure is actionable evidence, not something to hide by retrying until success. Diagnose flaky tests; quarantine only via explicit tracked exception with owner/retest plan, never critical release/security guards.

## 7. Browser and API standards

- Server-render initial pages using idiomatic Go templates; semantic HTML/forms/links, responsive CSS, plain JS ES modules. Embed assets; no CDN dependency, analytics or external scripts. Reuse layout/components as needed without overengineering. Use mockups as visual and interaction reference, not actual fixture code.
- UI reflects authoritative projections. Mutations use typed commands with idempotency and expected version where applicable; return pending vs verified success accurately. Never expose arbitrary stage updates; guard every consequential action server-side even if UI button disabled.
- Show distinct stage, responsible actor, queued/running/blocked status, exact driver decision, CI/head freshness and last successful sync. Explain disabled actions. Error/cooldown/recovery views actionable. A browser refresh/close does not stop agents.
- Use versioned JSON envelopes and stable machine-readable error codes; bounded request bodies, pagination, explicit unsupported/unknown values. Keep API models distinct from SQL internals, avoid leaking sensitive fields.
- SSE includes durable monotonic event cursor, replay without gaps, bounded subscriber buffering, heartbeat and resync when out of retention. Do not hold read transaction or goroutines indefinitely for idle clients. Reconcile final state after reconnect; no optimistic merge completion.
- Accessibility: semantic labels, meaningful keyboard focus and tab order, buttons for any drag/drop operation, text/icon plus color for state, explicit accessible dialog/control names. Test actual browser workflow and responsive desktop layout on supported macOS. No visual fidelity claim based only on JavaScript syntax.
- Use `html/template` escaping; do not interpolate untrusted Markdown, HTML, paths, logs or agent instructions into script/HTML. Sanitise rich content via validated approach, render diffs/logs as inert text, allowlist links and CSP. Test XSS and broken layouts with hostile fixtures.

## 8. State, concurrency and external effects

### 8.1 Durable state

- One project SQLite store plus minimal shared registry, with verified repo lock and stable IDs. Enable foreign keys for every connection, WAL and validated durability/busy settings per spec. Test actual driver behaviour. No separate local editable backlog; reconcile remote GitHub.
- Persist domain changes, audit event and next queued job atomically; publish events only after commit. Use short write transactions and safe concurrent reads. **Never** perform provider, GitHub or Git long-running work inside SQLite transaction.
- Immutable spec/plan/config/approval revisions reference exact current head/base/manifest. Invalidate on scope or material patch change; preserve history. Use foreign keys/unique constraints and transactional checks for terminal outcomes, idempotency keys and review pass uniqueness.
- Numbered, forward migrations with ledger/version, clean install + upgrade/restore tests. Explicitly refuse unknown future schema; backup before destructive changes. Do not copy a live database file alone. Consistent backup references large artefacts by digest; warn about unpushed code.
- Large logs/diffs/checkpoint files in user-private artefact store; atomic write and hash, verify ref exists, reclaim orphan artefacts safely. Secrets do not enter DB/files by design.

### 8.2 Scheduling and safety

- Claim eligible jobs transactionally with generation/lease token. Check current spec, deps, remote freshness and roles; require valid owner and correct revision before accepting any outcome. Release slot while waiting on human, CI, dependency or provider.
- One active writer per worktree and one merge per repo; do not rebase against concurrent editor. Shared provider permit/cooldown with bounded expiry and ownership check; expiry alone does not establish previous worker stopped. Avoid deadlocks by deterministic resource order, short claims and no waiting with indefinite merge lease.
- Preserve review episode counter across restarts; interrupted retry not completed review. New bounded episode only explicit resume/guidance. Block open/challenged critical finding, not deferred nit.
- Enforce backoff/jitter/cancellation with persisted clock deadlines; honor supported provider signal and server retry instructions. No automatic paid or alternative provider flow. Unknown limits exposed honestly.

### 8.3 Remote effects and reconciliation

Treat any remote effect as asynchronous and potentially ambiguous. Persist intention with unique logical operation key before external write; upon success or uncertain response read actual external object by stable identity, compare expected revision and outcomes, then commit verified result with event. There is no universal distributed atomic transaction; don't promise exactly-once effects purely from an HTTP success or client idempotency key.

For issue creation/update, PR creation, push, merge and closure, implement deterministic reconciliation and stop on unknown/conflicting result. Use scoped markers/branch identity and compare before/after remote state; never blindly retry mutation. Refresh before guarded transitions. GitHub issue revision check does not remove all external concurrent-edit races. Surface conflicts. External closure/merge is not implicit driver approval.

## 9. Security and operational integrity

### 9.1 Threat boundary

Assume the driver authorises local operation and specific repositories/accounts; do not assume every issue, source file, Markdown, tool result, test script or coding agent response is trustworthy. Treat subprocess actions and remote content as untrusted. Protect the defined boundary (workspace/role, trusted broker, driver gates and secrets); do not overstate containment of a malicious same-user host without proven enforcement.

### 9.2 Mandatory controls

| Boundary | Control and essential negative verification |
| --- | --- |
| Local UI | Bind loopback, validate Host/Origin/CSRF, strict same-origin, no permissive CORS, no unauthenticated remote access. Cross-origin/state mutation should fail without effects. |
| Driver authority | Approval only via valid driver command; tool scope cannot impersonate driver. Forged ID/role, stale epoch/token and agent direct approval requests rejected. |
| Model billing | Supported account mode, native credential store, sanitized env, no API credential injection/paid overage/provider fallback. Unknown mode blocks execution. |
| Agent gateway | Schema, scoped tool list, server-verified card/role/run/fence and bounded input/output. No generic shell/SQL/raw GitHub mutation authority. |
| Workspace | Canonicalised paths, filesystem/proc boundary, permission profiles, symlink/shared Git metadata isolation, one writer. Test denied canary modifications and allowed legitimate tasks. |
| Git and secrets | Trusted broker, scoped explicit destination and expected refs, credentials inaccessible to untrusted child; no shell interpolation, unsafe global config changes or token logging. Repo hooks/build scripts treated as untrusted. |
| PR release | Manifest/spec/expected-head match, fresh review + required checks, actual protected rules and current-base policy, serialized guarded request/readback. Stale/missing guard blocks. |
| Display / diagnostics | Escape logs and diffs; redact credentials before storage/display/export; private file perms. No hidden model reasoning collection. |

Use test-only synthetic canary credential files for isolation tests, never probe real tokens. Avoid broad privilege, unsafe subprocess flags, direct writes to target, mutating production repositories in tests or disabling protections just to pass. Ask driver for approved safe alternative, and record blocked result if permission cannot be enforced. If credentials mistakenly appear in logs or commits, stop further exposure, notify driver with redacted description, follow their approved remediation (rotation/purge where needed); never paste the credential.

## 10. Reviews and finding management

An independent reviewer assesses actual current code, tests, requirements/plan, integration effects and previously raised findings. Reviewer must not approve based only on implementer summary. Prefer concrete file/line/evidence and one actionable issue per finding. Classify findings according to PRD:

- **Blocking:** correctness, acceptance, security, data loss, authority bypass, unsafe merge/recovery, required failed check or significant architectural violation. Must resolve or be withdrawn based on evidence.
- **Recommendation:** purposeful maintainability/performance/documentation improvement, proportionate; non-blocking.
- **Nit:** cosmetic preference/minor style; optional.
- **Out of scope:** potential separate issue; record without expanding current ticket.

Keep stable finding IDs and dispositions; implementer can challenge with evidence; reviewer explicitly resolves or maintains concern. Focus on delivering enough safe value, not perfect code. Avoid gratuitous rewrites, cosmetic churn and changing criteria mid-review. Three completed unsuccessful autonomous passes by default, then driver escalation in harness; do not conflate retrying a transient failure with a complete review.

Review checklist:
- Approved acceptance and scope met; independent failing-test/green evidence or justified alternate.
- Simple maintainable implementation, errors/cancellation/inputs handled, no unnecessary dependency.
- Authority/permissions, revision, transactional and concurrency invariants checked.
- Tests prove actual behavior and negative effects; relevant CI/check head matches reviewed revision.
- User checkout unaffected, secret handling/redaction, migrations/backup and compatibility implications.
- Appropriate documentation, public UX and operational failure states; no required failures or unresolved blockers.
- Recommendations deferred with rationale where proportionate. Do not lower safety severity to avoid escalation.

## 11. Continuous integration and build readiness

Initial Go CI SHOULD run on every PR and include formatting, vet, unit tests, race-capable test environment, build, real temp SQLite/Git integration, schema validation and selected browser tests as functionality exists. Prefer repo's approved existing CI and minimal workflow. Pin every third-party action to a full commit SHA and every other dependency to an exact approved version, set explicit least-privilege `permissions:` on each workflow, protect secrets and do not run privileged untrusted PR code. Validate macOS target and real runtime integration via separate authorised tests on actual platform; Linux CI/fake tests are not proof of macOS integration.

Workflows call `just` recipes rather than repeating their commands. Proposed check structure:
1. `fmt-vet` — fail if Go files not formatted; run vet and optional justified static analysis.
2. `test` — deterministic normal test suite and coverage report.
3. `race` — supported Go race tooling, ownership/claim tests.
4. `integration` — temporary local Git, actual SQLite, fake HTTP and runner, restart faults.
5. `browser` — relevant automated screen/command tests once implemented.
6. `build-macos` — native build/test artefact compatibility without automatic distribution/deployment.
7. `security` — `just scan`: secret scanning (for example `gitleaks`) and dependency vulnerability scanning (`govulncheck`). A detected secret or a reachable known vulnerability fails the build. An exception needs a recorded reason, owner and expiry (§13.1).
8. `commits` — Conventional Commits format check.

Names are proposals; implementation may combine jobs. Configure required checks only when functioning and appropriate to repo policy. Do not claim pass from stale SHA. CI MUST be reproducible without live provider credentials, paid model requests or automated deployments; real tests are separate explicit opt-in. On genuine CI infrastructure failure, classify and re-run boundedly; behavioral failures are implementation findings, not waived. Any missing remote CI gate follows explicit PRD local-check opt-in, not branch protection bypass.

## 12. Operations, documentation and decisions

- Structured logging with project/card/run/attempt/operation correlation, observed duration, state and redacted failure reason. Public transcripts only, no private model reasoning or raw secrets. Bound retention; avoid printing environment, full auth responses or unfiltered subprocess logs. Expose queue reasons, cooldown, last sync, actionable recovery and verified merge state to driver.
- Document startup, configuration, live-test opt-in, backup/restore, interruption recovery and known limitations as they become implemented. Verify procedure against actual supported environment. README should be sufficient for a new engineer to start the repo once scaffolded.
- Keep API schemas, migrations, config, role policy and tests in sync. When an interface changes, update affected contract and fixture version; prefer backwards-compatible changes. Avoid duplicating product rules across code and documentation; cite canonical requirement/ADR.
- ADR format: status (proposed/accepted/superseded), context, decision, alternatives, consequences, evidence/validation and references. Record foundational change before dependent implementation; supersede instead of quietly editing a prior approved result. Feasibility results explicitly distinguish real, controlled fault and simulated cases.
- Record debt or out-of-scope observations as candidate issues for driver approval; do not auto-create/close work outside scope. Keep release notes/implementation summary proportionate and verified.

## 13. Definition of done

A contributor may hand off an implementation change only with explicit completion status and evidence:

| Gate | Required |
| --- | --- |
| Scope | Approved issue/requirements and dependency satisfied; relevant ADR/contract current |
| TDD | Actual red/green/refactor evidence or justified alternative; regression and important negative tests |
| Engineering | `just check`, `just build` and `just scan` pass, plus appropriate integration and browser checks; known limitations recorded |
| Security/data | No new leak, unsafe permission, skipped guard, unverified remote success or destructive user-data effect |
| Maintainability | Focused diff, small cohesive commits, controlled dependencies and documented migrations/config/interface changes |
| Review | Actual independent review of current revision where in delivery workflow; blockers resolved, optional findings rationally deferred |
| Release | Only driver-approved reviewed manifest may merge; verified GitHub merge(s) and issue closure for completed product ticket |

Distinguish **implementation ready for review** from **released** and **Done**. If an applicable check could not run, report why, evidence still needed, and the resulting blocked status. Documentation-only changes may use proportionate link/format/consistency verification rather than building nonexistent code. Do not invent check results or a capability that cannot be tested.

### 13.1 Exceptions and escalation

If a normal engineering practice cannot be met, state the reason, impact, alternate validation, owner and expiry/revisit condition in ticket/PR. Reviewer may accept proportionate non-blocking exception within product requirements. Changes affecting any hard invariant (subscription, scope/driver gate, isolation, data durability, protected merge) require driver decision and proven safe alternative; do not bypass. When a test or contract is impossible to satisfy because feasibility was not established, stop the affected integration and record the blocker.

**Next agent instruction:** Read `AGENTS.md`, PRD, technical specification and the feasibility test plan. Establish Phase 0 evidence before accepting production integration ADRs. Use these engineering standards throughout; let separate workstreams create the implementation backlog, full acceptance test specification and five runtime role definitions.
