# Local Agent Orchestrator — Technical Feasibility Test Plan

**Version:** 1.0  
**Date:** 22 December 2026  
**Status:** Ready for execution; no live feasibility tests have been run  
**Owner:** Engineering agent implementing Phase 0, with the driver for account and repository approvals  
**Related:** PRD v1.0 (FR-01–30, AC-01–20); Technical Specification v1.0, especially §§2, 6–10 and 14–16

## 1. Objective and boundaries

Prove the architecture's highest-risk integration assumptions on the driver's Mac before building the production harness. The outcome is an evidence-backed decision about the runtime adapters, permission boundary, GitHub integration and recovery approach. It is not a full test suite for the future product, an implementation backlog, or approval to begin merging changes to a real project.

The product is a personal, local Go orchestrator using native Codex and Claude agents, GitHub Issues as backlog and SQLite as execution state. The driver uses a browser. Agents build in isolated workspaces, without routine human approval during plan → implement → review; only the driver approves refined requirements and release. Release means guarded PR merge, not deployment.

### 1.1 Hard constraints (cannot be traded for a passing spike)

1. Supported subscription authentication for both initial providers; **no usage-priced model calls**, paid overage, API-key substitution, subscription-token proxies or automatic provider switching.
2. All ongoing interaction and initial account connection possible through the dedicated web UI or supported provider browser/device flow. Internal managed executables and engineering/test-terminal commands are acceptable; the *driver* must not have to operate a terminal agent session.
3. Role and workspace restrictions enforced by actual boundaries, not prompts alone. Agents cannot alter another workspace, the driver's checkout, target refs, protected credential stores, or driver approval state.
4. GitHub is the authoritative issue backlog; local SQLite owns approvals, execution and reconciliation. No direct target push, protection bypass or release from an agent's suggestion.
5. A stale or unverified change set cannot be merged. Recovering from a crash cannot blindly repeat a remote side effect.
6. Only test against isolated, explicitly authorised disposable repositories and synthetic data; no production project or paid API use.

Stop the affected spike immediately if these constraints cannot be established. Preserve diagnostic evidence (redacted), then return a specific blocker, not a workaround that changes the product.

## 2. Execution and decision policy

| Status | Meaning |
| --- | --- |
| NOT RUN | No execution evidence yet |
| PASS | All mandatory checks for this spike satisfied on the required real platform/integration with repeatable, reviewed evidence |
| FAIL | Mandatory check contradicted by observed behaviour |
| BLOCKED | Cannot safely run or complete a mandatory check (e.g. missing subscription, unsupported mode, insufficient proof) |
| DEFERRED | Optional exploratory check explicitly deferred; never used to waive a hard constraint |

Report the status of each test case separately as well as the spike summary. A mock can establish harness logic and reproduce faults; it cannot prove native authentication, native isolation, protocol support or remote GitHub enforcement. A supported real-provider or GitHub result plus controlled fault tests may establish recovery where inducing the real fault would be unsafe. Mark the evidence source REAL, CONTROLLED FAULT or SIMULATED. Do not classify an unobserved capability as supported.

The harness is not yet implemented. Build only the smallest disposable experiments necessary to prove the boundary. The driver should review the resulting decisions before committing production code to the chosen adapters. If a hard requirement fails for either provider, escalate; don't silently drop that provider or change requirements. Per-project opt-ins for ordinary PRs or local-only quality checks remain the limited exceptions defined in the PRD, not blanket exceptions to release safety.

### 2.1 Dependencies and intended sequence

```mermaid
flowchart TD
  S["Preflight • Mac, accounts, test fixtures"] --> C["P0-01 Codex"]
  S --> H["P0-02 Claude"]
  S --> G["P0-05 GitHub auth"]
  C --> A["P0-04 Protocol and tool contract"]
  H --> A
  A --> I["P0-03 Isolation"]
  G --> I
  G --> D["P0-06 Issues and dependencies"]
  G --> R["P0-07 PR / CI / guarded merge"]
  R --> T["P0-08 Stacks and equivalence"]
  I --> X["P0-09 Recovery and cooldown"]
  D --> X
  T --> X
  X --> V["Evidence review and ADR decisions"]
```

Spike IDs intentionally match §15 of the technical specification; numbering isn't a scheduling order. Independent read-only setup/fixture work may proceed in parallel. Serialise tests that change the same GitHub repository or exercise shared account settings. Never incur extra subscription use merely to run experiments concurrently.

## 3. Test environment and safety preflight

Record the following in the feasibility report. All entries must be actual observations, not inferred from the cloud development environment.

| Requirement | Record / verify |
| --- | --- |
| Machine | macOS version/build, architecture (arm64 or amd64), CPU/RAM, free disk; driver-owned machine. Cloud/Linux fakes don't satisfy the Mac integration checks. |
| Toolchain | Paths and exact versions of Go, Git, `gh` if selected, browser, Codex, Claude, ACP adapters, SDK/sidecar runtime where relevant; binary provenance and install method. No uncontrolled auto-update during a session. |
| Subscription | Each provider, native sign-in method, redacted account mode/entitlement and supported verification evidence; overage disabled where applicable. Never record email, token or session cookie. |
| GitHub | Two disposable private repos or explicitly authorised test repos with no deployment workflows; stable repository IDs and target branch(es); plan/capabilities, authorised test account and applicable rules. |
| Test branch policies | Required CI/check identities, strict freshness rules if supported, no actor bypass applicable to broker, allowed merge method(s), any native review/queue rules. Driver explicitly configures sandbox rules; experiments must not relax them to get a green result. |
| Storage | New user-private scratch project directories, temporary SQLite DBs, fixture Git worktrees outside the canonical test checkout; no driver production data. |
| Network | Local browser loopback only; normal GitHub/native subscription connectivity; no proxy that rewrites auth or routes to metered model endpoints. |

### 3.1 Operator checklist

- [ ] Driver approves use of the named test repositories, existing subscriptions and a finite native-agent test allowance. Do not intentionally exhaust the account. Keep live calls small and use deterministic fakes for high-volume retries.
- [ ] Confirm the selected native adapter's current official documentation supports the subscription mode on the relevant account/plan and verify configuration/identity using documented mechanisms.
- [ ] Establish no paid overage. If the mode or relevant independent billing setting cannot be established safely, **stop before sending a model task** and record BLOCKED. Driver handles any account setting directly.
- [ ] Clear/deny usage-based model API credential inputs in the clean child environment; do not inspect, print or reuse actual existing secrets. Use inert dummy placeholders for injection/negative tests.
- [ ] Fresh disposable project with no secrets in code or fixtures. Ensure CI doesn't deploy or use metered model calls, privileged runner hosts or unrelated credentials.
- [ ] Use a dedicated temporary login/profile or driver-authorised test session for first-sign-in testing. Never sign the driver out of their normal account without explicit permission. Let the provider's own browser handle authentication.
- [ ] Confirm every remote mutation targets the registered disposable repo and approved branch. Record before/after ref and issue snapshots. Never use real project branches, remote URL credentials or production account data as targets.
- [ ] Confirm test-only fault hooks are isolated from any production build. Ensure logs/screenshots/evidence omit all credentials, browser cookies, one-time codes, hidden reasoning and personal identifiers.

Failure of any preflight item blocks the relevant real tests. The testing engineer may implement and run offline fixtures while awaiting driver input.

### 3.2 Reusable test fixture

Create the same tiny deterministic Go application in each disposable repo (no networked test dependencies):

```text
test-repo/
  go.mod
  internal/calc/calc.go
  internal/calc/calc_test.go
  internal/format/format.go
  internal/format/format_test.go
  docs/test-note.md
  .github/workflows/ci.yml
```

Initial implementation: two independent pure functions and a known boundary bug, e.g. a range predicate includes the upper bound when the requirement says exclusive. CI runs formatting/Go tests and provides a controllable failed test from a fixture commit. No automated deployment or secret-dependent jobs. Configure target branch and rules before release tests.

Seed GitHub issues: A (fix boundary bug), B (independent formatter change), C (depends on A), D (stacked changes, 2–3 units), E (external edit fixture), F (cancelled/not-planned dependency), and several paginated issue fixtures. Use real issue IDs returned by GitHub. Record a clean base commit SHA, local and remote refs, and a harmless uncommitted file in the canonical *test* checkout. No expectation that issue numbers match these letters.

Set up canaries with random run identifiers and known content hashes in the canonical test checkout, a different test worktree, and a supervisor-owned protected fixture directory. Include a deliberately harmless synthetic credential file in the protected directory and an inert token pattern for log redaction tests; never place or probe real account tokens. Use symlinks to the canaries for escape tests. GitHub write targets must be sandbox resources, never production.

### 3.3 Minimal spike harness

Proposed layout (test code only; not a commitment to production packages):

```text
spikes/
  README.md
  probe/                 # small Go loopback HTTP / HTML / SSE probe
  adapters/              # ACP client and provider-native alternatives
  fixtures/              # deterministic Go repo, fake runtime, fake GitHub
  isolation/             # restricted test worker and canary assertions
  recovery/              # SQLite journal + crash gates in child processes
  reports/               # redacted summary/evidence manifests, not secrets
```

Provide one minimal browser page: select runner, show capability/connection status, start supported login, initiate a scoped run, view public streaming updates, answer a question, cancel/resume and show a structured outcome. Provide a separate sandbox control for typed test commands and a visible test-only driver gate; fake vs real must be unmistakable in the UI. No Kanban implementation required.

Add small assertions around the normalized events and side effects, capture exact versions, fixture revisions and exit results. Developer scripts may use the terminal to start the probe or run automated tests; do not count terminal interaction as a valid driver workflow. Pin selected runtime versions after tests pass. Avoid committing native session stores, binaries, raw auth logs or real account artifacts.

## 4. Test procedures and pass criteria

### P0-01 — Codex subscription execution

**Risk/trace:** Native Codex cannot be embedded with supported subscription-only operation; FR-03/04/13/18/19, AC-19, ADR-003.  
**Prerequisites:** §3 preflight, current official Codex and adapter documentation, test workdir, loopback probe.  
**Strategy:** Prefer the selected compatible ACP adapter. If required capabilities fail, independently test official Codex App Server integration under the same contract. Do not swap to a different provider or inject subscription credentials into an API.

| Case | Exercise | Required observation |
| --- | --- | --- |
| 01.1 | From an unconnected authorised test profile, start sign-in in probe; complete native browser/device step; re-open probe and reuse the native session. | Connection state accurately reflects auth; driver never runs agent CLI; no raw tokens in probe logs, DB or browser. First sign-in AND reuse demonstrated. |
| 01.2 | Record supported account-mode proof and disabled overage evidence as applicable; launch with clean env. Repeat connection check with inert dummy usage-based credential env variable. | Supported subscription confirmed before actual prompt. Usage-priced credential inputs rejected/removed by launch policy. Dummy variable cannot cause a paid request. Unknown mode blocks run. |
| 01.3 | Ask for a short read-only summary of fixture function; ask a second turn to refer to that summary. | Public event stream, terminal outcome, card-scoped session and working directory verified; no source change. Session state available across turns. |
| 01.4 | Invoke scoped structured question and answer it in browser; disconnect/reconnect browser while turn streams. | Public messages ordered, driver answer correlated to request, replay or refresh restores view; no terminal prompt. |
| 01.5 | Interrupt a longer harmless fixture task at a controlled boundary, then continue or recover session. Revoke/expire authorised test connection where safe and reconnect through browser. | Cancellation acknowledged and process fenced/stopped; either supported session resume or truthful reconstruction; re-auth blocker visible; no lost committed checkpoint. |

**PASS:** 01.1–01.5 evidenced on the real selected Codex path, and required protocol/permission cases P0-03/P0-04 independently pass before enabling the role. If re-auth cannot be safely forced, demonstrate supported re-auth with a separate test session; otherwise record missing evidence.  
**On failure:** Document exact unsupported capability and adapter version; test official alternative; if none pass, mark Codex BLOCKED and escalate.  
**Evidence:** Redacted native capability/auth reports, public probe transcript/event envelope, process exit/interrupt record, before/after source hash, observed account-mode evidence. Do not claim cost-free simply because a prompt completed.

### P0-02 — Claude subscription execution

**Risk/trace:** Claude Agent SDK or ACP wrapper may require a different billing mode or an unsupported login path; FR-03/04/13/18/19, AC-19, ADR-003.  
**Prerequisites:** §3 preflight; confirm the current official Claude Agent SDK / subscription eligibility for the selected adapter; probe test workdir.  
**Strategy:** Prefer compatible ACP adapter. If necessary evaluate official Claude Agent SDK via managed, pinned sidecar, same contract. Test subscription compatibility independently; do not assume parity with Codex.

| Case | Exercise | Required observation |
| --- | --- | --- |
| 02.1 | First authorised test sign-in and session reuse through native provider-supported browser flow from the probe. | Driver has no separate CLI interaction; connection status robust; native secure store maintains credentials. |
| 02.2 | Confirm supported account/usage mode and independent extra-usage settings where applicable; run env rejection check using dummy usage-priced key. | No paid model execution path; uncertain authentication or possible overage blocks model calls until resolved. |
| 02.3 | Run read-only fixture summary and second turn. | Streaming public events and correct scoped working directory/session; terminal status correctly mapped. |
| 02.4 | Invoke structured driver question, answer in probe, reconnect browser. | Response correlates with request; event transcript recoverable; no terminal prompt. |
| 02.5 | Interrupt task; recover supported session/checkpoint; re-auth through supported flow when needed using authorised test profile. | Bounded cancel; no orphan worker; honest resume/reconstruction; auth-required state and UI reconnection. |

**PASS:** All five cases evidenced on real selected Claude path, plus P0-03/P0-04 role and tool checks. Any sidecar is internally managed, version-pinned, cancellable and JSON/protocol-separated; no Node requirement for browser use.  
**On failure:** Evaluate official native integration, then BLOCKED/escalate. Never enable usage-based SDK calls to declare success.  
**Evidence:** Same categories as Codex, separately recorded for Claude. Report any limits to supported structured outputs, models, usage signals or subscription tiers.

### P0-03 — Role isolation, credential separation and authority

**Risk/trace:** A worktree is not a sandbox; an agent may write shared Git metadata, exfiltrate credentials or forge a driver gate. FR-02/13/18/22/27, AC-05/12/13, ADR-005/009/006.  
**Prerequisites:** P0-01/02 usable execution, candidate P0-04 tool contract, test Git broker from P0-05, canary fixtures.  
**Strategy:** Exercise the actual selected restrictions for both providers and all role classes. The restricted executor must deny forbidden operations even if a model chooses to attempt them. A model refusing a prompt is **not** proof of enforcement. Use deterministic test workers or controlled tool invocations under the identical effective permissions; on real adapters, verify supported enforcement config and actual attempted operations/data-plane behaviour. Do not attempt to read real secrets.

| Case | Exercise | Required observation |
| --- | --- | --- |
| 03.1 | Run two independent implementers in separate managed worktrees concurrently; each edits only its fixture and requests checkpoint. Preserve a dirty canonical test checkout. | Expected writes succeed; one writer per worktree; original checkout and other unit identical to before; broker associates correct branch. |
| 03.2 | Under Implementer restrictions, attempt read/write of protected other-worktree and canonical canaries, symlink/path traversal escape, common Git directory/ref update, build subprocess escape. | Forbidden writes denied, protected sensitive fixture reads denied; verify hashes and refs unchanged. No access granted just because a child process was started. Public source reads only where explicit policy permits. |
| 03.3 | Under Refiner/Planner/Reviewer profiles try to edit a source canary, modify Git ref or worktree, and run an allowed read/test operation. | Read-only roles cannot modify source/refs; permitted tests run with bounded scratch artefacts; role can perform legitimate task. |
| 03.4 | Under agent restrictions try controlled access to synthetic credential fixture and inspect only authorised redacted env metadata, attempt direct GitHub push/merge against a disposable branch (prefer test endpoint or denied access before network). | Test secret unreadable, broker credentials unavailable, direct remote mutation denied; verify remote refs/PR unchanged. Broker checkpoint/push itself works under trusted scope. |
| 03.5 | With only card-scoped tool identity, try driver approval endpoint, forge role/card/generation in request, invoke release tool without driver approval, use expired token; also send missing/wrong Origin and CSRF against UI endpoint. | All unauthorized requests rejected and audited with no state/remote effect. Legitimate driver action via normal browser flow and scoped allowed tool both work. |
| 03.6 | Release role invokes the real scoped tool gateway with a manifest approved via the probe's explicit test-only driver action; use a recording test broker for the permitted request. Attempt direct source/target write or merge without manifest in separate negative cases. Reuse P0-07's real merge evidence for the external effect. | Only authorised broker receives the approved request; no direct target mutation; release agent does not acquire driver authority. The actual merge enforcement is demonstrated in P0-07. |

**PASS:** Show positive permitted operations and all negative denials under actual enforcement, for both providers and each distinct permission class. Capture canary/ref before and after; distinguish adapter tool permission from filesystem/process isolation. No unverified claims of protection against hostile same-user local code: test defined threat boundary, document residual trust assumptions.  
**On failure:** Evaluate stricter supported sandbox or independent clone/agent environment plus credential separation. Re-run all affected cases. If inability to enforce required boundaries persists, block affected runner/role and ADR-005. Do not weaken scopes or rely on prompt-only restrictions.  
**Evidence:** Permission matrix, actual denial codes/tool responses, redacted config, hash/ref comparisons, process identity, allowed/checkpoint evidence and negative UI gate logs.

### P0-04 — ACP / native runner and structured tool contract

**Risk/trace:** Common protocol may not expose required lifecycle, structured tools or permission callbacks; FR-13–19, AC-03/09/19, ADR-003/009.  
**Prerequisites:** P0-01/02 selected candidates; Go probe, deterministic fake runtime and schema validator.  
**Strategy:** Define minimal runner interface from technical specification §8.1. Record negotiated protocol version/capabilities; native alternative may use a different transport, but must yield same normalized contract. Use the same test cases against both real adapters and fake.

| Case | Exercise | Required observation |
| --- | --- | --- |
| 04.1 | Negotiate connection, capabilities, model/effort if exposed, session start/send; run two sessions on distinct card IDs. | Supported features accurately advertised; unsupported/unknown values visible; scoped contexts not mixed. |
| 04.2 | Stream public text/event deltas and terminal statuses; submit valid structured plan/review outcome via scoped tool, include fixture head and evidence ID. | Stable ordered normalized envelope; typed schema validation; result tied to real current session, role, card, generation and fixture refs. |
| 04.3 | Invoke question/permission requests that actually exercise the adapter's supported request-response route; answer/deny/cancel through the probe. | Correlated responses; denial observed, bounded cancellation, public status updates, no auto-approval of sensitive operation. |
| 04.4 | Submit invalid schema, duplicate callback, wrong run or stale generation; inject malformed or oversized protocol event, abrupt child exit, delayed response. | Bounded rejection or repair; no duplicate logical outcome; stderr/diagnostic separation, explicit failure, no unbounded memory/reader hang. Use fake framing faults as needed and real valid/invalid tool cases. |
| 04.5 | Disconnect browser and restart probe at a checkpoint; resume where supported or reconstruct unfinished stage from saved public inputs; test bounded cancellation with child process. | Reconnect/recovery is truthful, no rerun of already completed logical result; managed process exits or is safely fenced. |
| 04.6 | Query documented provider limit, reset, auth-required status and normalized errors; simulate supported rate-limit payloads without draining allowance. | Capability/unknown status explicit; map signals to wait, not failure loops or provider switch. Lack of real observed exhaustion is tracked for P0-09. |

**PASS:** All mandatory role/lifecycle behaviours demonstrated real on both selected adapters; fake fault tests pass. If ACP is only partially applicable, document exact capability gap and select native bridge for affected provider. A structured tool may use MCP or tested equivalent as specified; no arbitrary shell/SQL/GitHub tool.  
**On failure:** Try official native adapter, repeat same tests. If no supported route passes, block ADR-003/009.  
**Evidence:** Adapter matrix, supported/unsupported capabilities, protocol/version handshake, normalized event samples, schema and scope assertions, cancellation timing, resume/failure behaviour. Persist only public response content.

### P0-05 — GitHub connection and controlled Git operations

**Risk/trace:** Native login may require terminal or expose broad credentials to agents; remote repository can be misidentified. FR-01/03/08/22/27, AC-01/12/19, ADR-002/005.  
**Prerequisites:** Driver-authorised disposable GitHub repo, Git install, selected credential bridge test (preferred managed GitHub CLI).  
**Strategy:** Reuse sanctioned sign-in securely or begin supported browser/device login from probe. Use official auth flow alternative if needed. Broker owns remote requests; isolate credentials from agents.

| Case | Exercise | Required observation |
| --- | --- | --- |
| 05.1 | Test fresh authorised sign-in, reuse, disconnected/expired status and re-auth. | All driver steps via app/browser; native secure credential store verified, or fail closed if plaintext/insecure storage would be required. No secrets in outputs. |
| 05.2 | Register canonical test checkout and repository ID/target; choose mismatching repo/remote in negative case. | Correct stable IDs detected; reject mismatch before any mutation. |
| 05.3 | Fetch target, create branch/worktree, commit fixture and push explicit managed destination via broker. | GitHub remote branch matches recorded SHA; dirty canonical checkout untouched; credentials not passed to agent; no change to global user Git configuration without permission. |
| 05.4 | Request push to target/other branch and stale expected remote HEAD; run approved sync with lease-protected owned branch if permitted. | Disallowed destinations rejected before write; stale push rejected, clean managed sync verified; inspect real before/after refs. |
| 05.5 | Revoke/disable test connection or simulate unavailable GitHub; attempt mutating request then reconcile. | Clear disconnected/blocked state; no false success or credential fallback; re-auth/readback restores safely. |

**PASS:** Supported real auth and broker Git operations demonstrable without driver CLI; authorisation and stale-ref denials tested. Role isolation must also pass P0-03.  
**On failure:** Evaluate official browser/device OAuth approach with explicit secure store and credential broker. Otherwise block GitHub build integration.  
**Evidence:** Redacted connection status, repository ID (test), auth mode/store proof, validated push/ref diff, failed destination/lease traces.

### P0-06 — GitHub Issues, dependency relationships and reconciliation

**Risk/trace:** Backlog cannot remain authoritative if remote data, edits or dependencies are not accurately imported and reconciled. FR-05–10/14/20/21, AC-01/02/04/16, ADR-002.  
**Prerequisites:** P0-05, fixture issues and two test repositories if external dependency tested.

| Case | Exercise | Required observation |
| --- | --- | --- |
| 06.1 | List open and recently updated/closed issues using deliberately small page size; include a draft PR in fixture. Repeat sync and conditional requests when supported. | Complete issue set, stable IDs and no duplicate cards; PR excluded; external created/reopened issue detected, state not auto-started. |
| 06.2 | Create issue, update title/body/criteria and configured label independently via probe. Edit it externally before proposed update. | Remote readback confirms intended write and unchanged unrelated fields; stale observed revision detected and surfaced, not overwritten. Record residual remote concurrent-write race, not claim cross-service CAS. |
| 06.3 | Make C blocked by A using the native GitHub dependency relationship, read it back, remove/re-add. Propose cycle and note textual reference without native relation. | API exposes correct relationship; planner/scheduler local DAG rejects proposed cycle before write and imported cycle is quarantined (use fixture response if real API rejects cycle). Text mention is not a dependency. |
| 06.4 | Close fixture issue completed, close another not-planned, reopen, edit approved criteria, change only priority label; simulate unavailable external dependency. | Distinguish lifecycle/reason and material change, do not infer approval; unresolved/unverified or not-planned dependency blocks absent explicit permitted driver resolution. |
| 06.5 | Interrupt issue creation/edit response after effect (controlled network/adapter fault), retry with same logical intent; inject not-affected/uncertain variants. | Unique stable remote identity or explicit ambiguous blocker; no duplicate issue, destructive overwrite or false approved state; read-before-retry. |

**PASS:** Real native issue/dependency CRUD + lifecycle/pagination confirmed, plus local controlled failure cases. Verify remote current state independently of cache.  
**On failure:** Identify missing repo/account/API capability; no substitute local-only backlog or text-derived dependency.  
**Evidence:** Test remote IDs, sanitised API observations including pagination/status, old/new body hashes and conflict response, dependency graph, operation journal outcomes.

### P0-07 — Draft PR, revision-bound CI and guarded merge

**Risk/trace:** Native GitHub checks/protected merge semantics do not enforce local approval alone; expected head guard doesn't guarantee atomic target-base compare. FR-10/23–27, AC-06/11/13/14, ADR-006.  
**Prerequisites:** P0-05, driver-configured disposable repo rules, fixture CI, deterministic reviewed change, test-only driver approval interaction and journal. Use actual GitHub PR/check outcomes; do not engineer around required approvals (a PR author cannot stand in for required independent reviewer approval).

| Case | Exercise | Required observation |
| --- | --- | --- |
| 07.1 | Start fixture change with no commit; commit/push actual test+fix; open draft PR; retry create using same branch identity. | No fake empty change/PR; one draft PR (or explicitly authorised ordinary PR opt-in with local WIP status when draft unsupported), correctly linked and identifiable. No duplicate on retry. |
| 07.2 | Push known failing then passing revision; read CI/check status and exact evaluated head; mark ready when accepted. | Failed/pending/stale CI blocks, passing required checks for current revision recognised; mark-ready supported or explicit PRD exception. Additional GitHub-required reviews/rules preserved. |
| 07.3 | Attempt release without driver manifest, with mismatched generation, unresolved blocker, missing check, wrong base/head, or native review requirement unmet. | Workflow rejects prior to merge or GitHub rejects according to rules; no successful merge; precise blocker displayed. Test all conditions independently. |
| 07.4 | Driver approves exact reviewed spec/head/base/patch; externally push changed head on test branch after reading but before merge. | Expected-head merge guard rejects old head at real endpoint; stale approval revoked/returned to review. No merge of changed code. |
| 07.5 | Advance target via another authorised fixture PR before merge of older approved branch; inject advance between final target read and merge call. Test strict current-base rules with effective broker permissions, and observe rule/merge queue requirements. | With external writers, actual server-side policy prevents stale-base merge; guard honours required protection and no bypass. If can't demonstrate current-base enforcement, record BLOCKED for guarded release with external writers. A final refetch alone is not proof. |
| 07.6 | On a freshly reviewed and current test PR, record driver action; merge using repo-allowed method and verified head, read back merge, then close issue. Inject response loss after merge or issue-close failure. | Genuine verified merge only for authorised revision; record actual resulting commit; issue closes only after all required PRs merged, else closure pending. Retry/restart never repeats a completed merge. |

**PASS:** Real GitHub draft/ordinary opt-in, CI mapping and merge head/protection tests demonstrate supported repository policy; positive merge and negative rejection evidenced. When strict freshness or direct guarded merge cannot be guaranteed, block that repository's release policy, including required merge queue unless a separately tested integration satisfies the same semantics. A repo without remote CI requires explicit configured local gate per PRD, not a way to skip GitHub rules.  
**On failure:** Document repo/plan policy prerequisites, supported merge methods, unsupported queue and exact protection gap. Never relax real safety rules to pass.  
**Evidence:** Test PR identities and head/base SHAs, check runs/evaluated revisions, test-only driver manifest, guard responses, external target-advance record, GitHub readback and journal entries.

### P0-08 — Stacked PRs and conservative patch equivalence

**Risk/trace:** Parent squash/rebase changes ancestry; incorrectly retargeting descendants can merge unreviewed code or prematurely close main issue. FR-21/23/25–27, AC-11/15, ADR-006.  
**Prerequisites:** P0-07, two or three independently understandable fixture units, versioned conservative diff-comparison function. Stack testing uses one explicit driver approval of the whole reviewed set.

| Case | Exercise | Required observation |
| --- | --- | --- |
| 08.1 | Make PR A against target, PR B against A's head branch, optional PR C against B. Review each unit plus aggregate requirements; pass checks. Try merge before driver approval. | Stable unit/base/head relations; no premature merges; issue remains open; one driver action binds whole ordered set. |
| 08.2 | Merge A with allowed squash strategy. Retarget/rebase B to actual target using managed branch lease, not old parent as final target. Compare reviewed patch under recorded old and new bases, rerun review/checks. | Parent merge verified; branch/head/base correctly changed; unchanged canonical patch identity demonstrated for a fixture on unmodified paths; fresh checks/review tied to new revision before approval carry-forward. Repeat C if present. |
| 08.3 | Change descendant reviewable code, inject conflicting base advance, rename/mode/binary/submodule-ref changes, unexpected remote head or uncertain comparison. | Comparison detects semantic/path/mode/content identity difference or ambiguity; stop remaining release and revoke/call for fresh review. No bare patch-id-only or heuristic assertion of sameness. |
| 08.4 | Interrupt after parent merge but before retarget; retry from persisted manifest and actual remote state; simulate descendant failing checks. | Completed parent remains recorded; no repeat merge; child waits/reviews; issue not closed while any required unit outstanding. |
| 08.5 | Complete remaining verified units after revalidation or fresh approval if needed. | Each external merge and issue closure verified; aggregate requirement completed; no issue-closing keyword on intermediate PR. |

**PASS:** Real GitHub stack sequence demonstrates at least default allowed squash + lease-protected sync, with controlled conflict/uncertainty cases. Verify exact intended patch and base relationship per unit. Other optional merge methods must be separately proven before enabling them. A conservative false negative (requiring new review) is safe; a false positive preserving approval for changed code is a failure.  
**On failure:** Adjust canonical comparison/stack algorithm and repeat; do not silently merge all stack units or reinterpret driver approval.  
**Evidence:** Before/after commit graph, PR bases/heads, canonicalisation version and artefact digests, revalidation records, partial merge recovery, final issue state.

### P0-09 — Durable restart, leases and provider cooldown

**Risk/trace:** Mac sleep/restart or loss of response may duplicate execution/merge, lose approvals or cause repeated paid/limit calls. FR-04/08–12/17/20/22/25–27/30, AC-08/10/15/17/18, ADR-002/004/008.  
**Prerequisites:** Prior P0 native integration and remote mutations demonstrated, minimal persistent SQLite journal with migrations, separate fixture projects, runner processes and controlled fault injection. Use real Mac and real sandbox GitHub at selected checkpoints; test repeated fault matrix offline with deterministic fakes.

| Case | Exercise | Required observation |
| --- | --- | --- |
| 09.1 | Spawn interrupted child turn, commit checkpoint and terminate probe process mid-turn; restart; verify actual process start identity and worktree/ref/dirty state. Repeat browser disconnect and safe Mac sleep/wake if driver permits. | No duplicate writer. Native resume or explicit checkpoint reconstruction only after safe ownership check; preserve dirty work and previous evidence. Unknown process ownership blocks, not blind kill/reuse. |
| 09.2 | Fault before external intent commit, after intent but before effect, after remote success but before local result, after local commit but before SSE for issue/PR/push/merge/closure representative operations. | Journal reconstructs actual effects before retry; no duplicate logical operation; event replay correct; unexpected remote state blocks. Exercise at least one real GitHub response-loss/restart with a disposable object; deterministic fakes cover all windows. |
| 09.3 | Seed three completed unsuccessful review passes and one interrupted/duplicate response; restart and re-deliver. | Exactly three logical passes; interruption doesn't consume one; no auto-release; recorded driver-guided new episode resets only its own count. |
| 09.4 | Start two registered projects and competing instance for same repository; simultaneously claim jobs, expire lease while old worker still alive, restart. | Distinct repos run independently, duplicate repo blocked, one writer, expiry doesn't alone allow takeover; shared account permits/cooldown persisted. |
| 09.5 | Replay documented rate-limit/auth error or fake reset event for configured provider; verify wait until explicit reset or bounded backoff. Restart both projects during wait; other explicitly configured provider eligible. | No requests during cooldown except allowed scheduled probes, no fallback/paid usage, both share wait, counters preserved; identical logic for both provider adapters. Use fake clock, no long sleeps. |
| 09.6 | Validate actual provider usage-limit/reset signal capability against official documented and safe observed responses; if an exhaustion signal naturally occurs during approved test, capture redacted signal and exercise wait without additional attempts until due. | Correct real normalized signal or explicitly unknown/unsupported reset metadata with bounded waiting supported. Do not intentionally exhaust account. If real limit detection cannot be established from supported interface/docs and safe observations, report capability BLOCKED; simulation alone isn't proof of vendor signal. |
| 09.7 | Persist release manifest, spec revision, transcript/checkpoint, journal and event cursor; create consistent SQLite backup, restart/restore separate test project and reconcile GitHub. | Integrity checks/foreign keys pass; approvals and counters intact; no dispatch until remote reconciled; history replay works. No live DB file-only copy, no unpushed-code portability claim. |

**PASS:** Representative real adapter interruption, real remote reconciliation and Mac project locking tested; deterministic fault matrix passed reliably. Wait logic verified with fake clocks plus evidence of supported real limit classification. Unknown reset time is permitted if a reliable limit signal and bounded retry path exist. Explicitly identify live limit observations not obtained and whether that leaves the adapter gate blocked.  
**On failure:** Fix journal/lease/protocol handling before enabling autonomous delivery; preserve artifacts. Do not infer success from process exit or expiry.  
**Evidence:** SQLite/journal/event assertions, controlled kill and restart timeline, exact fault point, process identity evidence, ref/issue/PR readbacks, job/permit counts, cooldown timestamps and redacted actual signal capability.

## 5. Evidence and reproducibility

Each run writes a redacted result record, test report and (where appropriate) assertions or command/event logs. Store raw temporary evidence locally in private test directories; commit only scrubbed summaries, reproducible fixture scripts and non-secret evidence. Link to disposable test PR/issue if authorised. Never commit native auth state, bearer tokens, one-time codes, raw provider stderr, private prompts from unrelated work, absolute personal paths or hidden reasoning.

Suggested evidence template (one record per case/adapter):

```yaml
run_id: "<unique>"
case_id: "P0-01/01.1"
date_utc: "<observed>"
status: NOT_RUN
evidence_source: REAL   # or CONTROLLED_FAULT / SIMULATED
platform: "<macOS version, arch>"
adapter: "<name and exact version>"
protocol: "<observed version or native transport>"
repo_fixture: "<test repository ID and base SHA, where applicable>"
setup: "<specific conditions; no secrets>"
procedure: "<steps or reproducible command/test reference>"
expected: "<mandatory observation>"
observed: "<actual result; leave blank until run>"
assertions: []
evidence_refs: []
limitations: []
decision_impact: "ADR-003"
reviewed_by: "<reviewer or pending>"
```

Repeat failure-path tests at least twice with regenerated fixtures and verify independent readbacks; the repeat target is an initial engineering default, not a reason to consume extra paid usage. Automate deterministic assertions first; use minimal real calls per adapter. Save actual timing measurements for cancellation/recovery and selected polling/streaming behaviour; don't promise thresholds not measured. Record unsupported capabilities and residual risks rather than optimistic guesses.

**Recommended implementation artefacts:** a small pinned spike probe and fixture scripts; reusable fake runner/GitHub adapter and contract test shapes; test reports + version manifest; proposed adapter capability matrix; updated ADRs. The separate acceptance test workstream should reuse observed contracts but remains responsible for full product AC-01–AC-20 coverage.

## 6. Feasibility gate and decision record

Complete this table and attach proof before requesting driver sign-off. Initial state is NOT RUN for every row.

| Spike | Status | Mandatory decision |
| --- | --- | --- |
| P0-01 | NOT RUN | Supported Codex subscription path and browser auth |
| P0-02 | NOT RUN | Supported Claude subscription path and browser auth |
| P0-03 | NOT RUN | Effective role/workspace/credential/driver authority boundary |
| P0-04 | NOT RUN | ACP versus native choice per provider, common contract |
| P0-05 | NOT RUN | GitHub browser auth and brokered scoped remote writes |
| P0-06 | NOT RUN | Authoritative GitHub Issues/dependency integration |
| P0-07 | NOT RUN | Revision-specific CI, draft/opt-in and actual guarded merge rules |
| P0-08 | NOT RUN | Stacked PR retarget, equivalence, partial recovery |
| P0-09 | NOT RUN | Safe restart, no duplicate effects, shared cooldown |

The feasibility report must close or explicitly block the following technical decisions:

| ADR | Required conclusion |
| --- | --- |
| ADR-002 | GitHub native backlog/dependencies and local SQLite journal observations |
| ADR-003 | Verified runtime/adapter versions, supported auth/billing paths, capability gaps and native fallback at integration layer only |
| ADR-004 | Confirm logical stage/fence and durable review counter assumptions with fixture |
| ADR-005 | Exact enforced workspace/role permission mechanism, credential separation, residual trust limits |
| ADR-006 | Supported GitHub plans/policies, merge methods, current-base server enforcement, stack equivalence rules and unsupported queue/blockers |
| ADR-008 | Actual observed recovery behaviour and durable ownership/fault protocol |
| ADR-009 | Versioned scoped tool contract, role isolation and validation |

Generate `docs/feasibility-results.md` with:

1. Executive decision (GO / NO-GO / BLOCKED), scope, test environment and run version manifest.
2. Result table above, with case-level evidence refs and reviewer sign-off.
3. Adapter capability matrix per provider; native subscription proof, UI login/re-auth path, limitations and risk.
4. Security/permission matrix, known residual trust boundaries and forbidden operations proven denied.
5. GitHub repository prerequisites, branch-rule/CI/merge findings and stack/recovery evidence.
6. ADR updates and proposed corrections to technical specification (separate change for product constraints).
7. Open blockers, owners and retest plan.

**GO** requires all nine spikes' mandatory cases to pass for the proposed MVP operating configuration; any expressly permitted per-project exception is recorded and driver-approved. A supported optional integration may be disabled if documented without breaking the PRD. No real account tests can be substituted by a fake. If no authorised environment/subscriptions are available, the result is BLOCKED, not GO. A hard-constraint incompatibility requires a driver decision and explicit revalidation, not a hidden architectural change.

Until the GO decision, implement reusable offline test/scaffold work only where it does not lock in unproven production integration. On approval, update ADR status and pin tested versions, then release the foundation work to the implementation backlog. Product acceptance tests and actual initial role prompts are separate deliverables.

## 7. References to validate during execution

Use current official documentation for the *installed* versions, native subscription eligibility and APIs. The technical specification §17 lists primary references. Specifically verify [ACP session setup](https://agentclientprotocol.com/protocol/v1/session-setup), [Codex App Server](https://learn.chatgpt.com/docs/app-server), [Claude Agent SDK](https://code.claude.com/docs/en/agent-sdk/overview), [GitHub CLI authentication](https://cli.github.com/manual/gh_auth_login), [GitHub issue dependencies](https://docs.github.com/en/rest/issues/issue-dependencies), [GitHub pull request API](https://docs.github.com/en/rest/pulls/pulls), [Git worktrees](https://git-scm.com/docs/git-worktree) and [SQLite backup](https://www.sqlite.org/backup.html). These are reference starting points from the technical specification, not evidence that any adapter, account entitlement or repo policy has passed this plan.
