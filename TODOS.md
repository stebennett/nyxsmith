# TODOs: Local Agent Orchestrator implementation backlog

This is the backlog for building the harness itself. It is derived from:

- PRD v1.0 (FR-01 to FR-30, AC-01 to AC-20)
- Technical specification v1.0 (ADR-001 to ADR-009), cited below as "spec"
- Technical feasibility test plan v1.0 (P0-01 to P0-09)
- Project engineering standards v1.2
- `AGENTS.md`

The spec is a proposed baseline: its integration choices stay conditional until Phase 0 confirms them.

## How to use this file

- Phases run in order. **No ticket in Phases 1 to 5 starts before the driver signs the GO decision (G-01)**, unless it is tagged **[offline-ok]**. Those tickets use fakes only and commit to no unproven integration.
- **[driver]** marks work or a decision that only the driver can do.
- "Needs" lists the tickets that must finish first. "Trace" lists the requirements covered.
- Tick a sub-task only when it is verified. Tests come first (red, green, refactor), and guards need negative tests that prove there was no forbidden side effect.
- Phases 1 to 5 are provisional: revise them after G-01 using the feasibility results.
- Every phase ends with a close-out ticket that checks this file and updates the README.

## Open decisions

| ID | Decision | Working assumption | Blocks |
| --- | --- | --- | --- |
| D-3 | Where does this backlog live once the repo is on GitHub? `AGENTS.md` expects tickets to be issues. | This file only; never keep both | Nothing yet |
| D-5 | Do Anthropic's terms allow nyxsmith to offer Claude subscription sign-in to other people? | Driver's personal use only | Anyone else using nyxsmith |
| D-6 | Does the driver accept documented GitHub behaviour in place of live tests? The test plan's GO rule does not allow it. | Assume it for now; never record it as PASS | G-01 |

---

## Setup

### S-01 Put the document set in place
Needs: none · Trace: `AGENTS.md` §1

- [x] [driver] Supply the technical specification and HTML mockups (was D-2)
- [x] Add the PRD as `docs/agent-orchestrator-prd.md`
- [x] Add the technical specification and mockups under the names `AGENTS.md` uses
- [x] Put the project engineering standards at `docs/engineering-standards.md`
- [x] Move `docs/AGENTS.md` to the repo root, where its links resolve, and stop `CLAUDE.md` being a second hand-kept copy of it
- [x] Check every link in `AGENTS.md` resolves
- [x] Reconcile this backlog with the technical specification and clear the [spec] tags

### S-02 Repository baseline
Needs: S-01 · Trace: standards §4.2, §12

- [x] `.gitignore` covers build output, local databases, evidence scratch and native session files
- [x] README says what the project is, its status and where the docs are
- [x] `docs/adr/` with a template: status, context, decision, alternatives, consequences, evidence
- [x] ADR-001 to ADR-009 copied from spec §14 into separate files, keeping their IDs and current statuses
- [x] [driver] Approve the first commit, the GitHub remote and the protection rules for `main`

### S-04 Dev container **[offline-ok]**
Needs: S-02 · Trace: standards §5.1

- [x] `.devcontainer/` pins the base image by digest and every directly installed Go and Python tool by version
- [x] Runs as a non-root user with no added capabilities and no credentials
- [x] Tests, race tests, scans, commit hooks and a macOS cross-build run inside it
- [x] `AGENTS.md`, the engineering standards and the README make it the place for all development

### S-03 Go scaffold and CI **[offline-ok]**
Needs: S-02, S-04 · Trace: standards §4.2, §5.1, §6.3, §11

- [x] `go.mod` with pinned Go version; `cmd/harness` builds and reports its version
- [x] Package layout follows spec §3.3, creating each package only when a ticket needs it
- [x] `justfile` with the recipes in standards §6.3 (`migrate` follows in P1-02)
- [x] Pre-commit hooks for format, lint, secrets and commit messages, installed by `just setup`
- [x] CI calls `just check`, `just build` and `just scan` on every PR, with actions pinned to a full commit SHA and least-privilege permissions
- [x] CI checks the Conventional Commits format
- [x] Make the CI checks required on `main`, with branches up to date before merging
- [x] Renovate covers every ecosystem in the repo, with automerge off
- [x] CI has a macOS build job
- [x] No CI job needs provider credentials, a subscription or a real repo

---

## Phase 0: Technical feasibility

Goal: prove the risky integrations on the driver's Mac. All code here is disposable and lives in `spikes/`. Record each case as PASS, FAIL, BLOCKED or DEFERRED with its evidence source (REAL, CONTROLLED FAULT or SIMULATED).

**No GitHub test repositories (F-01).** Live GitHub steps in F-03, P0-03 and P0-05 to P0-09 use a fake GitHub or a local bare Git remote instead. Record what rests on GitHub's documentation as assumed, not PASS (D-6).

Suggested order: F tickets, then the sign-in and billing cases (01.1, 01.2, 02.1, 02.2) before anything else. If either provider fails there, the product needs a driver decision before more is built.

### F-01 Preflight and approvals [driver]
Needs: S-01 · Trace: test plan §3, §3.1

Evidence: [preflight report](spikes/reports/f-01-preflight.md)

- [x] Approve the subscriptions and a finite allowance: up to 40 short turns per provider, stopping if any plan window passes 50% used
- [x] Decide on GitHub test repositories (was D-4): none. GitHub features are assumed to work as documented, so there is no test CI or branch rules to configure
- [x] Confirm paid overage is off for each provider (stated by the driver; each run must still check it)
- [x] Approve separate login profiles for first-sign-in tests: empty config folders with the existing accounts
- [x] Record machine, OS, toolchain, provider and GitHub plan details, with no personal identifiers

### F-02 Check current official documentation
Needs: none · Trace: test plan §3.1, §7

Evidence: [documentation report](spikes/reports/f-02-official-docs.md)

- [x] Codex: supported subscription auth, ACP adapter and App Server status
- [x] Claude: subscription eligibility for the Agent SDK and ACP adapter, and overage behaviour
- [x] GitHub: issue dependencies, expected-head merge, draft PR and ruleset availability by plan
- [x] Record findings with links, dates and versions; raise any hard-constraint conflict before live tests

### F-03 Reusable test fixture
Needs: S-03 · Trace: test plan §3.2

Code and usage: [spikes](spikes/README.md)

- [x] Script creates the small Go repo with the known boundary bug, CI and a controllable failing commit
- [x] Script seeds issues A to F plus enough issues to paginate, recording the IDs that the fake GitHub returns
- [x] Canaries with known hashes: canonical checkout, second worktree, protected directory, symlinks
- [x] Synthetic credential file and inert token pattern for redaction tests
- [x] The script refuses any repository not on the approved list

### F-04 Spike probe and fakes
Needs: S-03 · Trace: test plan §3.3

- [x] Loopback-only page: choose runner, see status, sign in, run, stream, answer, cancel, resume (fake runner only; P0-01 and P0-02 connect the real ones)
- [x] Fake and real runs are unmistakable on screen
- [x] Deterministic fake runtime and fake GitHub, with fault injection
- [x] Child processes start with a clean, allowlisted environment
- [x] Evidence record writer that uses the plan's template and redacts secrets

### P0-01 Codex subscription execution
Needs: F-01, F-02, F-03, F-04 · Trace: FR-03, FR-04, FR-13, FR-18, FR-19, AC-19, ADR-003

Evidence: [subscription runners report](spikes/reports/p0-01-p0-02-subscription-runners.md)

- [x] 01.1 First sign-in through the browser, then session reuse
- [x] 01.2 Subscription mode proven; dummy API key rejected; unknown mode blocks the run
- [x] 01.3 Read-only task and a second turn that keeps context
- [x] 01.4 Structured question answered in the browser, surviving a reconnect
- [x] 01.5 Cancel, resume or honest reconstruction, and re-authentication

### P0-02 Claude subscription execution
Needs: F-01, F-02, F-03, F-04 · Trace: FR-03, FR-04, FR-13, FR-18, FR-19, AC-19, ADR-003

Evidence: [subscription runners report](spikes/reports/p0-01-p0-02-subscription-runners.md)

- [x] 02.1 First sign-in through the browser, then session reuse
- [x] 02.2 Subscription mode and extra-usage setting proven; dummy API key rejected
- [x] 02.3 Read-only task and a second turn that keeps context
- [x] 02.4 Structured question answered in the browser, surviving a reconnect
- [x] 02.5 Cancel with no orphan process, resume or reconstruction, and re-authentication

### P0-05 GitHub connection and brokered Git
Needs: F-01, F-02, F-03, F-04 · Trace: FR-01, FR-03, FR-08, FR-22, FR-27, AC-01, AC-12, AC-19, ADR-002, ADR-005

Evidence: [GitHub connection report](spikes/reports/p0-05-github.md). Ticked against the fake GitHub, with the real GitHub CLI, so this is not a PASS (D-6).

- [x] 05.1 Sign-in, reuse, expiry and re-authentication, with secure credential storage
- [x] 05.2 Repo and target identified by stable ID; mismatched remote rejected
- [x] 05.3 Branch, worktree, commit and push through the broker; dirty checkout untouched
- [x] 05.4 Disallowed destination and stale remote head both rejected
- [x] 05.5 Lost connection shows as blocked, then reconciles

### P0-04 Runner and structured tool contract
Needs: P0-01, P0-02 · Trace: FR-13 to FR-19, AC-03, AC-09, AC-19, ADR-003, ADR-009, spec §8

Evidence: [runner contract report](spikes/reports/p0-04-runner-contract.md)

- [x] 04.1 Capability negotiation and two isolated sessions
- [x] 04.2 Ordered event stream and schema-validated plan and review results
- [x] 04.3 Question and permission requests: answer, deny, cancel
- [x] 04.4 Invalid, duplicate, stale, malformed and oversized input all bounded and rejected
- [x] 04.5 Browser disconnect, probe restart, and cancellation with a child process
- [x] 04.6 Limit, reset and auth-required signals normalised; unknown shown as unknown
- [x] Each capability in spec §8.1 recorded as supported, unsupported or unknown for each provider
- [x] Scoped tool list proven through a local MCP server, or the typed bridge chosen instead (spec §8.3)
- [x] Choose ACP or the native adapter for each provider; a Claude sidecar only if proven necessary

### P0-03 Isolation, credentials and authority
Needs: P0-04, P0-05 · Trace: FR-02, FR-13, FR-18, FR-22, FR-27, AC-05, AC-12, AC-13, ADR-005, ADR-006, ADR-009

Evidence: [isolation report](spikes/reports/p0-03-isolation.md)

Run every case for both providers. A model declining to try something is not evidence of enforcement.

- [x] 03.1 Two concurrent implementers in separate worktrees
- [x] 03.2 Escapes denied: other worktree, canonical checkout, symlink, shared Git directory, subprocess
- [x] 03.3 Refiner, Planner and Reviewer cannot write source, but can do their real work
- [x] 03.4 Synthetic credential unreadable; direct push and merge denied
- [x] 03.5 Forged identity, expired token, driver-approval endpoint, bad Origin and bad CSRF rejected
- [ ] 03.6 Release role works only through the tool gateway (closes after P0-07 supplies the merge evidence)

### P0-06 Issues, dependencies and reconciliation
Needs: P0-05 · Trace: FR-05 to FR-10, FR-14, FR-20, FR-21, AC-01, AC-02, AC-04, AC-16, ADR-002

Evidence: [issues report](spikes/reports/p0-06-issues.md). Ticked against the fake GitHub only, so this is not a PASS (D-6).

- [x] 06.1 Paginated sync with stable IDs, no duplicates, PRs excluded
- [x] 06.2 Create and edit with readback; stale revision detected, not overwritten
- [x] 06.3 Native dependencies; cycles rejected; text mentions ignored
- [x] 06.4 Completed, not planned, reopened and changed criteria told apart
- [x] 06.5 Interrupted write retried without a duplicate issue

### P0-07 Draft PR, CI and guarded merge
Needs: P0-05, P0-06 · Trace: FR-10, FR-23 to FR-27, AC-06, AC-11, AC-13, AC-14, ADR-006

- [ ] 07.1 One draft PR per branch, created only after a real commit
- [ ] 07.2 CI result tied to the exact head revision
- [ ] 07.3 Each missing release condition blocks the merge independently
- [ ] 07.4 Changed head rejected by the expected-head guard
- [ ] 07.5 Moved target rejected by GitHub's own rules, or guarded release recorded as BLOCKED
- [ ] 07.6 Approved merge verified, issue closed, and nothing repeated after a lost response

### P0-08 Stacked PRs and patch equivalence
Needs: P0-07 · Trace: FR-21, FR-23, FR-25 to FR-27, AC-11, AC-15, ADR-006

- [ ] 08.1 Two or three PR stack with one approval; no early merge
- [ ] 08.2 Squash-merge the parent, retarget the child, prove the patch is unchanged
- [ ] 08.3 Changed code, conflict, rename, mode, binary and submodule changes all force a fresh review
- [ ] 08.4 Interruption after the parent merge resumes without repeating it
- [ ] 08.5 Issue closes only after every unit is merged

### P0-09 Restart, leases and cooldown
Needs: P0-03, P0-06, P0-08 · Trace: FR-04, FR-08 to FR-12, FR-17, FR-20, FR-22, FR-25 to FR-27, FR-30, AC-08, AC-10, AC-15, AC-17, AC-18, ADR-002, ADR-004, ADR-008

- [ ] 09.1 Kill mid-turn and restart with no second writer; dirty work kept
- [ ] 09.2 Faults before, during and after each remote effect reconcile without duplicates
- [ ] 09.3 Review-pass counter survives restart and duplicate delivery
- [ ] 09.4 Two projects run; a duplicate project is blocked; an expired lease alone allows no takeover
- [ ] 09.5 Shared cooldown honoured across restarts, using a fake clock
- [ ] 09.6 Real limit signal established for each provider, or recorded as BLOCKED
- [ ] 09.7 Consistent backup, restore and reconcile before dispatch

### G-01 Feasibility decision [driver]
Needs: P0-01 to P0-09 · Trace: test plan §6

- [ ] `docs/feasibility-results.md` with all seven required sections
- [ ] ADR-002, 003, 004, 005, 006, 008 and 009 each concluded or explicitly blocked
- [ ] Tested adapter and tool versions pinned
- [ ] `.harness/project.yaml` schema in spec §12 confirmed or corrected
- [ ] [driver] Record GO, NO-GO or BLOCKED
- [ ] Revise Phases 1 to 5 to match the results
- [ ] Phase 0 items checked off here; README up to date

---

## Phase 1: Project and backlog

Goal: open a local board that shows and edits a real repo's GitHub issues. Exit: AC-01, AC-02, AC-04, plus project locking.

### P1-01 Domain model and state machine **[offline-ok]**
Needs: S-03 · Trace: FR-11, FR-12, ADR-004, spec §5

- [ ] The stages, statuses and actors in spec §5.1, held as separate typed fields, plus structured blockers
- [ ] `state_version` rises on every change; `generation` rises only when in-flight work becomes invalid
- [ ] Typed commands and guards from spec §5.2, with a reason for every refusal and no generic "set stage" command
- [ ] Waiting never moves a card to another column; cancelled and externally closed stay distinct from Done
- [ ] Refine to Plan and Review to Release are impossible without a recorded driver approval
- [ ] Table-driven tests for every allowed and refused transition, and property tests for invalid states

### P1-02 Project database **[offline-ok]**
Needs: P1-01 · Trace: PRD §11.3, §12, ADR-002, ADR-008, spec §6

- [ ] ADR for the pure-Go SQLite driver; the spec proposes `modernc.org/sqlite`
- [ ] WAL, foreign keys, busy timeout and `synchronous=FULL` verified on every connection
- [ ] One serialised write path and a bounded read pool; no transaction held across a remote or model call
- [ ] Tables, unique keys and indexes from spec §6.1, each added when a ticket first needs it
- [ ] Numbered forward-only migrations, applied by `just migrate`; a newer unknown schema is refused
- [ ] Backup before a destructive migration; integrity and foreign key checks after every migration
- [ ] State change, audit event and next job commit together or not at all; subscribers are told only after commit
- [ ] Large artefacts stored by SHA-256 outside the database; a missing referenced file fails validation
- [ ] Private file permissions under `~/Library/Application Support`

### P1-03 Shared registry and project lock
Needs: P1-02, G-01 · Trace: FR-02, AC-18

- [ ] Projects registered by GitHub repository ID
- [ ] A lock held for the life of the process refuses a second instance for the same repo; different repos run side by side
- [ ] A crashed instance is recovered only after an ownership check

### P1-04 Local web server and event stream **[offline-ok]**
Needs: P1-02 · Trace: FR-02, FR-29, PRD §12

- [ ] Loopback only, and picks another port if the first is taken
- [ ] Host, Origin and CSRF checks on every mutation, with cross-origin tests
- [ ] Embedded templates, CSS and plain JS, with a content security policy
- [ ] Live updates replay from a cursor with no gaps after a reconnect
- [ ] Commands carry a request ID and expected version: a repeat is safe, a stale version returns 409 (spec §11.2)

### P1-05 Configuration loading **[offline-ok]**
Needs: S-03 · Trace: FR-30, PRD §10

- [ ] `.harness/` schema with versioning and unknown-key errors
- [ ] Defaults: two active cards, three review passes, one merge, no fallback
- [ ] Hard product guards cannot be turned off by configuration
- [ ] Effective configuration can be snapshotted per run

### P1-06 GitHub connection and broker
Needs: G-01, P1-02 · Trace: FR-01, FR-03

- [ ] Sign-in and re-authentication from Settings
- [ ] Checkout, remote and target branch validated before any work
- [ ] Credentials held only by the broker and never logged
- [ ] Sign-in reuses the GitHub CLI's secure credential storage, if P0-05 proves it (spec §2)
- [ ] Intent journal with read-before-retry for every remote write

### P1-07 Issue synchronisation
Needs: P1-06 · Trace: FR-05, FR-08, FR-09, AC-01

- [ ] Sync on startup, on demand and by polling, honouring rate limits
- [ ] PRs excluded, no duplicate cards, new issues land in Backlog and never auto-start
- [ ] Offline mode keeps the cached board and claims no remote success
- [ ] External closures, reopens and edits flagged for reconciliation

### P1-08 Create and edit issues
Needs: P1-07 · Trace: FR-05, FR-06, FR-07, AC-02

- [ ] Create, edit, prioritise and label, keeping unrelated content
- [ ] Conflicting external edits shown, not overwritten
- [ ] Configurable type and priority labels; missing priority means normal

### P1-09 Dependencies between issues
Needs: P1-07 · Trace: FR-07, AC-04

- [ ] Read and write native GitHub dependencies
- [ ] Cycles rejected before writing; imported cycles held
- [ ] Not-planned or unavailable dependencies still block, unless the driver records a resolution

### P1-10 Kanban board
Needs: P1-04, P1-07 · Trace: FR-28

- [ ] Seven columns with counts, search and filters
- [ ] Cards show the FR-28 fields that exist so far
- [ ] Every drag action has a keyboard-accessible button
- [ ] Refused moves explain why

### P1-11 Setup and diagnostics
Needs: P1-05, P1-06, P1-10 · Trace: FR-01, FR-03, FR-24

- [ ] First-run flow for project, repo and target branch
- [ ] Reports missing CI, branch rules, draft PR support and workflows that deploy on merge
- [ ] Missing capabilities need an explicit per-project opt-in

### P1-12 Phase 1 close-out
Needs: P1-01 to P1-11

- [ ] AC-01, AC-02 and AC-04 pass on a disposable repo
- [ ] Phase items checked off here; README up to date

---

## Phase 2: Interactive refinement

Goal: refine an issue with an agent and approve it. Exit: AC-03, AC-09, AC-19 for supported interaction.

### P2-01 Runner interface and fake runner
Needs: G-01, P1-02 · Trace: FR-13, FR-18, PRD §11.2, ADR-003, spec §8.1

- [ ] `Runner` and `Session` interfaces from spec §8.1, corrected to match what P0-04 proved
- [ ] Versioned event envelope with run, attempt and sequence; message size bounded; no private reasoning captured
- [ ] Failures classified using the list in spec §7.2; unknown quota stays unknown
- [ ] One contract test suite for the fake and both real adapters
- [ ] Capabilities a role needs are checked before it starts

### P2-02 Codex adapter
Needs: P2-01 · Trace: FR-03, FR-04, AC-19

- [ ] Passes the contract suite using the pinned adapter
- [ ] Clean environment; unknown billing mode blocks the run
- [ ] Opt-in live test, off by default

### P2-03 Claude adapter
Needs: P2-01 · Trace: FR-03, FR-04, AC-19

- [ ] Passes the contract suite using the pinned adapter
- [ ] Clean environment; unknown billing mode blocks the run
- [ ] Opt-in live test, off by default

### P2-04 Provider settings
Needs: P2-02, P2-03, P1-11 · Trace: FR-03, FR-04, FR-30

- [ ] Connection status, sign-in, re-authentication and diagnostics in the browser
- [ ] Runner, model and effort per role; works with only one provider connected
- [ ] Overage guidance, and verification where the provider exposes it

### P2-05 Scoped tool gateway
Needs: P2-01 · Trace: FR-18, FR-27, AC-12

- [ ] The tools in spec §8.3, scoped to card, role, run and generation, all verified server-side
- [ ] Short-lived per-run capability token, kept in memory and out of prompts and logs
- [ ] Schema validation with bounded retries, then escalation
- [ ] No general shell, SQL or GitHub tool
- [ ] Forged, stale and expired calls rejected and audited

### P2-06 Role permission profiles
Needs: P2-02, P2-03, P2-05 · Trace: FR-13, FR-22, AC-12, ADR-005

- [ ] Enforcement mechanism from ADR-005 applied to all five roles
- [ ] P0-03 canary tests turned into regression tests

### P2-07 Conversations
Needs: P2-01, P1-04 · Trace: FR-18, FR-29

- [ ] Public transcript stored per card and role; no hidden reasoning kept
- [ ] Streaming chat that survives refresh and restart
- [ ] Markdown and logs sanitised, tested with hostile input

### P2-08 Refiner role and drafting
Needs: P2-06, P2-07 · Trace: FR-06, FR-14

- [ ] [driver] Approve the Refiner role definition
- [ ] Drafts scope, acceptance criteria, dependencies and split options
- [ ] Changes shown as a diff before approval
- [ ] Driver can promote a proposal into a separate GitHub issue

### P2-09 Refinement approval
Needs: P2-08, P1-08 · Trace: FR-06, FR-09, FR-11, AC-03

- [ ] Only a driver command approves
- [ ] Approved text written to GitHub and verified; local snapshot stores hash and remote revision
- [ ] If the GitHub write fails, the card is not approved
- [ ] Later requirement changes revoke eligibility

### P2-10 Blocking questions
Needs: P2-05, P2-07 · Trace: FR-19, AC-09

- [ ] Any role can raise a question, which assigns the card to the driver and frees the slot
- [ ] The answer resumes the right agent with its context

### P2-11 Phase 2 close-out
Needs: P2-01 to P2-10

- [ ] AC-03 and AC-09 pass; AC-19 passes for interaction with both providers
- [ ] Phase items checked off here; README up to date

---

## Phase 3: Autonomous delivery

Goal: an approved card reaches human review without help. Exit: AC-05, AC-06, AC-07, AC-08, AC-10, AC-12.

### P3-01 Durable scheduler
Needs: P2-09, P1-03, P1-09 · Trace: FR-20

- [ ] Jobs claimed in a transaction with lease and generation
- [ ] Slots, priority with ageing, timeouts, bounded retries and visible queue reasons
- [ ] Waiting cards hold no slot
- [ ] An expired lease alone never allows a second writer; the old process must be proven dead or stopped
- [ ] Results from stale workers rejected

### P3-02 Provider cooldown
Needs: P3-01, P2-04 · Trace: FR-04, FR-20, AC-10

- [ ] Limit signals become a persisted wait shared across projects
- [ ] No provider or paid fallback; other providers' cards continue

### P3-03 Workspace manager
Needs: P1-06, P2-06 · Trace: FR-22, AC-05

- [ ] Topic branch and worktree per card, outside the driver's checkout
- [ ] One writer per worktree; driver's changes never touched
- [ ] Clean-up only after verified completion or an explicit request

### P3-04 Structured handoffs
Needs: P2-05 · Trace: FR-15 to FR-18

- [ ] Versioned schemas for plan, implementation evidence, findings and verdict
- [ ] Each result tied to its run, requirements revision and commit

### P3-05 Planner role
Needs: P3-01, P3-03, P3-04 · Trace: FR-15, FR-21

- [ ] [driver] Approve the Planner role definition
- [ ] Plan covers approach, risks, tests, subtasks, affected areas and PR split
- [ ] Subtask cycles rejected
- [ ] Cards with overlapping areas are not built at the same time

### P3-06 Implementer role
Needs: P3-05 · Trace: FR-16, FR-21

- [ ] [driver] Approve the Implementer role definition
- [ ] Red and green evidence captured from real command runs, not agent claims
- [ ] Exceptions to TDD recorded with a reason and alternative validation
- [ ] Project test and lint commands run before handoff

### P3-07 Push and draft PR
Needs: P3-03, P3-06 · Trace: FR-10, FR-22, FR-24, AC-06

- [ ] Broker pushes only to the card's own branch
- [ ] Draft PR opened at the first eligible commit and reused on retry
- [ ] Description kept up to date, with no closing keyword on stacked PRs

### P3-08 CI status
Needs: P3-07 · Trace: FR-16, FR-17, FR-27

- [ ] Checks read for the exact head revision
- [ ] Failures become findings; infrastructure failures retried a limited number of times
- [ ] Local checks used as the gate only with an explicit opt-in

### P3-09 Reviewer role and findings
Needs: P3-06, P3-08 · Trace: FR-17, AC-07

- [ ] [driver] Approve the Reviewer role definition
- [ ] Findings have stable IDs, severity, evidence and disposition
- [ ] Implementer can challenge; Reviewer must resolve or maintain with reasons
- [ ] Open blockers stop progress; nits do not

### P3-10 Bounded review loop
Needs: P3-09 · Trace: FR-17, AC-08

- [ ] Three complete passes per episode, counted durably; interrupted passes don't count
- [ ] Then pause with a disagreement summary for the driver
- [ ] Only an explicit driver resume starts a new episode
- [ ] Material plan changes return to Plan; requirement changes return to Refine

### P3-11 Card detail, attention and execution views
Needs: P1-10, P3-10 · Trace: FR-28, FR-29

- [ ] Tabs for requirements, plan, conversations, activity, findings and checks
- [ ] Pause, resume, cancel and retry work from the card
- [ ] Attention view lists everything waiting on the driver
- [ ] Execution view shows running and queued jobs with the reason each is waiting

### P3-12 Phase 3 close-out
Needs: P3-01 to P3-11

- [ ] AC-05, AC-06, AC-07, AC-08, AC-10 and AC-12 pass
- [ ] One real card goes from approval to human review on a disposable repo
- [ ] Phase items checked off here; README up to date

---

## Phase 4: Review and release

Goal: approve and safely merge reviewed work. Exit: AC-11, AC-13, AC-14, AC-15, AC-16, AC-17.

### P4-01 Pre-release review screen
Needs: P3-11 · Trace: FR-26, FR-29

- [ ] Spec, plan, diff, tests, findings, CI and PR links in one place
- [ ] Driver can comment on a file, line or finding and request changes

### P4-02 Release approval
Needs: P4-01 · Trace: FR-11, FR-26, AC-14

- [ ] Approval stores an immutable manifest: requirements revision, head, base and patch identity for every PR (spec §10.1)
- [ ] Any change to those revokes it
- [ ] GitHub activity, labels and agent output never count as approval

### P4-03 Guarded merge
Needs: P4-02, P3-08 · Trace: FR-27, AC-13, AC-14

- [ ] Every FR-27 condition enforced in the service, each with its own negative test
- [ ] Expected-head guard, allowed merge method and one merge per repo
- [ ] Release blocked where GitHub can't guarantee an up-to-date base, or requires a merge queue (spec §10.2)
- [ ] Merge verified by reading GitHub back
- [ ] External review requirements displayed, never bypassed

### P4-04 Release role
Needs: P4-03 · Trace: FR-13, FR-27

- [ ] [driver] Approve the Release role definition
- [ ] Requests merges only through the tool gateway; no direct write to the target

### P4-05 Issue completion
Needs: P4-03 · Trace: FR-10, AC-14

- [ ] Issue closed only after every required merge is verified
- [ ] A failed close shows `merged; issue closure pending` and can be retried
- [ ] Merges made outside the harness are labelled as such

### P4-06 Branch sync and conflicts
Needs: P3-03, P3-10 · Trace: FR-23, AC-11

- [ ] Freshness shown, with a **Sync branch** action at safe points only
- [ ] Lease-protected push; unexpected remote changes reconciled first
- [ ] Conflicts attempted once by the Implementer, then passed to the driver
- [ ] Changed content cancels earlier acceptance

### P4-07 Stacked PRs
Needs: P4-03, P4-05, P4-06 · Trace: FR-25, AC-15

- [ ] Ordered units with one approval for the whole stack
- [ ] Versioned patch identity covering paths, modes, renames, binaries and submodules (spec §9.3)
- [ ] Parent merge, retarget, equivalence check and fresh checks, in that order
- [ ] Uncertain equivalence stops the stack and returns to Review
- [ ] A partly merged stack resumes without repeating merges

### P4-08 External changes during work
Needs: P2-09, P3-10 · Trace: FR-09, FR-12, AC-16

- [ ] Changed requirements pause work until re-approved
- [ ] External closure stops scheduling and keeps the worktree and PR
- [ ] Cancel keeps history and closes the issue only when asked

### P4-09 Restart recovery
Needs: P4-05, P3-02 · Trace: PRD §11.4, AC-17

- [ ] Every project reconciled before dispatch
- [ ] Restart tested during refinement, build, backoff and merge
- [ ] State that can't be reconciled blocks only that card, with evidence and a recovery action

### P4-10 Phase 4 close-out
Needs: P4-01 to P4-09

- [ ] AC-11, AC-13, AC-14, AC-15, AC-16 and AC-17 pass
- [ ] One feature and one bug go from idea to merged on a disposable repo
- [ ] Phase items checked off here; README up to date

---

## Phase 5: MVP hardening

Goal: dependable everyday use. Exit: all of AC-01 to AC-20.

### P5-01 Fault matrix
Needs: P4-10 · Trace: PRD §11.4, §12, AC-17

- [ ] Crash injected before and after every remote effect and commit
- [ ] No duplicate issue, branch, PR or merge in any case

### P5-02 Multiple projects
Needs: P4-10 · Trace: FR-02, FR-20, AC-18

- [ ] Two projects run with separate state and a shared provider cooldown
- [ ] Per-repo merge guard and duplicate-instance refusal verified end to end

### P5-03 Edit configuration in the UI
Needs: P4-10, P1-05 · Trace: FR-30, PRD §10, AC-20

- [ ] Edits show a diff and need an explicit commit action
- [ ] Changes apply to later runs only; earlier runs keep their snapshot

### P5-04 Backup, export and restore
Needs: P4-10 · Trace: FR-30, PRD §11.3

- [ ] Consistent SQLite backup with its artefacts
- [ ] Restore checks the schema version and reconciles before dispatch
- [ ] Warns about unpushed code

### P5-05 Operational detail and metrics
Needs: P4-10 · Trace: FR-30, PRD §12

- [ ] Execution view also shows failures, cooldowns, branch drift and last sync
- [ ] Project-wide activity log, in order and filterable
- [ ] Cycle time, review passes, blocked time and provider waits recorded
- [ ] Structured logs, with redaction tested
- [ ] Speed measured with 500 issues against the targets in spec §13

### P5-06 Accessibility
Needs: P4-10 · Trace: FR-28, PRD §12

- [ ] Every core action works by keyboard with visible focus
- [ ] No state shown by colour alone
- [ ] Browser tests cover the main flows

### P5-07 Security review
Needs: P4-10 · Trace: PRD §12, standards §9

- [ ] Every control in standards §9.2 has a passing negative test
- [ ] Remaining trust assumptions documented

### P5-08 macOS packaging and documentation
Needs: P5-01 to P5-07 · Trace: FR-01, PRD §14

- [ ] Launcher opens the local web app
- [ ] Install, setup, recovery, backup and known-limits guide, checked on a clean profile

### P5-09 MVP acceptance
Needs: P5-08

- [ ] AC-01 to AC-20 all pass, with fakes in CI and real evidence where required
- [ ] Phase items checked off here; README up to date
- [ ] [driver] Accept the MVP

---

## Not in the MVP

Multi-user or remote access, Windows or Linux, usage-priced APIs, OpenRouter, local models, deployment, app previews, a hosted merge queue, other issue trackers, a general workflow builder and a multi-project overview.
