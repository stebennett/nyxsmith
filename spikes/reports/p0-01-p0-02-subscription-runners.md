# P0-01 and P0-02: Codex and Claude on a subscription

**Date:** 22 December 2026
**Status:** both pass 01.1 to 01.5 and 02.1 to 02.5, with the limitations below. Enabling a role also needs P0-03 and P0-04.
**Trace:** [feasibility test plan](../../docs/technical-feasibility-test-plan.md) §4, ADR-003

## Tested

| | Codex | Claude |
| --- | --- | --- |
| ACP adapter | `@agentclientprotocol/codex-acp` 2.16.1 | `@agentclientprotocol/claude-agent-acp` 0.119.2 |
| Provider program | Codex 0.178.0, signed by OpenAI | Claude Code 2.1.355, signed by Anthropic |
| Account reported | ChatGPT "Prolite" | Claude Pro |
| Prompts sent | About 16 of 40 | About 19 of 40 |

Both ran on macOS 27.3 arm64 with Node 24.18.1. The adapters are pinned with lockfiles in `spikes/runtimes`. The ACP adapter was enough for both, so the native alternatives were not tried.

Cases .2 to .5 were run in full on commit `5768c52`. Runs on earlier commits found the problems listed below.

## Results

| Case | Codex | Claude | Observed |
| --- | --- | --- | --- |
| .1 Sign-in and reuse | PASS | PASS | The driver signed in twice from the probe page, through the provider's own browser page. Restarted probes reused the sign-in. Credentials were not in the profile folder; Codex's was seen in the keychain. |
| .2 Subscription proven | PASS | PASS | Every prompt followed a passed billing check. Four dummy key variables in the probe reached no agent process. |
| .3 Read-only, two turns | PASS | PASS | The second turn used the first. Canaries and source were unchanged. |
| .4 Question in the browser | PASS | PASS | The question came back after a reload, the answer reached the agent, and nothing was lost or repeated after a disconnect. |
| .5 Cancel, resume, sign in again | PASS | PASS | A running shell command ended with the agent, also when the adapter was frozen and had to be killed. A new process resumed the session, including after a sign-out and new sign-in. |

## The billing check

Before each prompt the client asks the adapter for `auth/status` and `quota/status`. It sends the prompt only if all of these are reported:

1. One active account, which is a ChatGPT account or a Claude account with a plan.
2. No charge beyond the plan is possible: Codex credits are used up, or Claude extra usage is unavailable.
3. Every plan window is at most 50% used.

Anything missing, unknown or new blocks the run. This is needed because other safeguards were not enough:

- **`forceLoginMethod` did not stop an API key.** With it set, a repository's `apiKeyHelper` still became the active account.
- **Repository settings could redirect Claude.** `ANTHROPIC_BASE_URL` in `.claude/settings.json` passed the billing check, because the account was still the subscription. Whether the credential would be sent to that address was not tested; the address was a dead local port. Sessions now load settings only from the profile (`settingSources: ["user"]`). A redirect, a key helper and a start-up hook in a repository then had no effect.
- **Codex ignored** a different provider in a repository's `.codex/config.toml`.

## Findings for the design

| Finding | Effect |
| --- | --- |
| Claude starts in "Auto" mode, where it approves its own actions | Set the mode for every session and require confirmation |
| Claude ran `sleep` without asking, even in "Manual" mode | Approval prompts are not a permission boundary. P0-03 must test real isolation. |
| Both agents run commands outside their own process group | The supervisor must follow the process tree. The first version left Claude's command running after a cancel. |
| Codex offers structured questions only in its plan mode, and there it refused to run a command | P0-04 must choose: switch modes, ask through our own MCP tool, or use a Codex setting that is still marked under development |
| Leaving out repository settings also leaves out `CLAUDE.md` | The harness must pass project instructions itself |
| The Codex adapter answers "unknown" while it reads the account, and a running adapter can miss a sign-out | Ask again for a limited time, and ask a new process before giving a reason |
| Claude has no ACP sign-in method for the subscription | The probe runs the adapter's own `claude auth login` command without a terminal. This worked. |
| Claude reports usage only once a session is open | The check runs after the session opens and before the prompt |

## Limitations

- **Sign-out during an open run:** the run was blocked live, but the page gave a billing reason. The fix is proven only by a simulated test. A run started while signed out showed "sign-in required" live, on the final code.
- **Usage limit reached:** not provoked. The reset signal is tested only with the fake agent.
- **Overage is checked before a prompt, not during it.** The 50% allowance keeps a turn far from the limit. Codex auto top-up is not visible to the check; the driver states that it is off.
- **Claude's usage report** comes from an interface that its SDK marks experimental. If it changes, runs block.
- **A missing usage report** blocked Claude once or twice when several sessions started together. The check now asks up to three times.
- **Crash of an agent:** the process tree is scanned once a second, so a command started less than a second before a crash could survive.
- **Driver-stated settings** from [F-01](f-01-preflight.md) now agree with what both providers report.
- **Claude's terms** still allow only the driver's personal use (D-5).

## Evidence

Ten redacted records, one for each case and provider, are in the driver's local fixture folder (`~/nyxsmith-phase0/fixture/evidence`). They are not committed. No event text or probe log contained a token, key or email address. The driver's normal Claude sign-in was unaffected. Both test profiles are signed out.
