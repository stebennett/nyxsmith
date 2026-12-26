# P0-04: Runner and structured tool contract

**Date:** 24 December 2026
**Status:** all six cases pass on Codex and Claude, with the limitations below.
**Trace:** [feasibility test plan](../../docs/technical-feasibility-test-plan.md) §4, technical specification §8, ADR-003, ADR-009

## Decisions

- **Use ACP for both providers.** Neither needs a native adapter or a Claude sidecar.
- **Use one local MCP server for the harness's tools.** Both providers enforce a tool list for each role, so the typed bridge is not needed.
- **Ask the driver through our own `ask_driver` tool.** It works the same way for both providers and every role, and an open question survives a restart. Codex's own questions work only in its plan mode.
- **Let the harness run the project's tests.** An agent's commands cannot open a local port, so tests that start a server fail there. The `run_checks` tool runs them in a separate sandbox that can.

## Method

| Source | What ran |
| --- | --- |
| Live | The real page and the driver's subscriptions: planner, reviewer and implementer for each provider, a refused permission, a cancelled command and a killed probe |
| Scripted model | The real Codex and Claude programs with fixed model replies and provider errors. No account was used. |
| Fake agent | Broken messages, floods, crashes and recovery, with real processes |

Versions are those in the [P0-01 and P0-02 report](p0-01-p0-02-subscription-runners.md). This ticket used 6 Codex and 7 Claude prompts. The Phase 0 totals are now about 31 Codex and 35 Claude, of 40 each.

## Cases

| Case | Codex | Claude | Observed |
| --- | --- | --- | --- |
| 04.1 Capabilities, two sessions | PASS | PASS | Sessions that ran together saw only their own card, rules and prompt. |
| 04.2 Events and results | PASS | PASS | Plans and reviews were checked against a schema, the current commit and real evidence. Both live reviewers found the planted bug, which the project's tests miss. |
| 04.3 Questions and permissions | PASS | PASS | Answer, decline, allow, refuse and cancel each had the right effect. Nothing ran before the decision. |
| 04.4 Bad input | PASS | PASS | Each fault was refused with a reason. A repeated result returned the first one. |
| 04.5 Restart and cancel | PASS | PASS | A question outlived `kill -9`, and its answer reached the resumed session. Live, a cancelled command ended in about 0.2 s. |
| 04.6 Limits and sign-in | PASS | PASS | Scripted provider errors became a limit, a sign-in request or a busy provider. nyxsmith did not retry or switch provider. |

## Capabilities (specification §8.1)

| Capability | Codex | Claude |
| --- | --- | --- |
| Subscription mode, account status, sign-out | Supported | Supported |
| Sign-in | Supported over ACP | Supported, through the adapter's own command |
| Role permission profiles | Supported, as a session mode | Supported, as session settings |
| Streaming and tool calls | Supported | Supported |
| Harness tools over HTTP | Supported | Supported |
| Provider's own questions | Only in plan mode | Supported |
| Permission requests | Supported; a refusal also ends the turn | Supported; the agent goes on after a refusal |
| Cancel, resume in a new process | Supported | Supported |
| Model and effort choice | Offered; changing it was not tested | Offered; changing it was not tested |
| Added instructions | Supported | Supported |
| Usage windows with reset times | Supported | Supported, once a session is open |
| Reset time when a limit is hit | Only in the message text, so shown as unknown | Supported |

ACP cannot say whether an agent asks questions, asks permission or stops when told to. The client reports these three as unknown, and the tests above prove them.

## The contract

- **Events:** `schema_version`, `run_id`, `attempt_id`, `sequence`, `kind`, `timestamp` and `payload`. An attempt is one agent process.
- **Failures:** one reason for each, such as `limit`, `overloaded`, `auth_required`, `billing`, `protocol` or `exited`. Only the first two mean that waiting can help.
- **Identity:** card, role, unit and generation come from the token. A new attempt makes the earlier one's token useless, even while a call is running.
- **Results:** one for each run, saved before the agent is told. A finished run cannot be resumed.
- **Evidence:** made only by `run_checks`, for one clean commit. A review cannot be accepted without a passing check, or with an open blocking finding.
- **Repair:** five rejected calls end an attempt's chance to submit.
- **Recovery:** a restarted harness ends leftover processes, then resumes the session. If the session is lost, it starts a new one from the saved prompts.

## Findings for the design

| Finding | Effect |
| --- | --- |
| Claude wants approval for some shell commands even inside its sandbox, such as `sed -i` in a longer command | Unattended runs refuse them. Live, this cost an extra driver question. Agents are now told to use the edit tool; this wording was not retested live. |
| Both providers offer "don't ask again" with a permission request | The production page should hide it |
| Neither adapter uses ACP's code for a busy provider | The cause is read from the error's data. This must be retested on each adapter update. |
| Codex tried a rejected sign-in 6 times and a busy provider 5 times by itself. With an API-style token, Claude was still trying after 40 s. | A turn needs a time limit of its own |
| A failed push used to look like failed work | The agent is now told which commit is saved |
| An agent can write to its own build cache | Checks use a separate folder, or an agent could plant a passing result |

Proposed changes to the specification: drop `suggested_next` from reviews, because the verdict already decides the next step, and add `run_checks` in place of `record_test_result`, so that no agent reports its own test result.

## Limitations

- **Refiner and Release** were not run live. Their limits passed with the scripted model in P0-03.
- **No real limit was reached.** The errors were scripted from each provider's format. P0-09 tracks this.
- **Broken protocol messages** came only from the fake agent, because the real adapters do not send them on request.
- **Checks can reach other local servers** on the Mac, except the harness's own. They use Apple's `sandbox-exec`, which is deprecated but still works on macOS 27.3.
- **A command started less than a second before a crash** can be missed by the clean-up.
- **Runs are saved in plain files.** P0-09 tests the SQLite design.

## Repeat the tests

Build and run as in the [P0-03 report](p0-03-isolation.md#repeat-the-tests), adding `-test.run 'Contract|Check|LocalServer'`. Do not run several of these suites at once: on a busy Mac, two tests ran out of time and passed when run alone.

Twelve redacted records are in the driver's local fixture folder and are not committed. The live runs did not save the adapter name, so it was added to the records afterwards.
