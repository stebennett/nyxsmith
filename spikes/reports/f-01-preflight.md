# F-01: Preflight and approvals

**Date:** 22 December 2026
**Status:** complete. No live agent task was sent and no GitHub resource was created.
**Trace:** [feasibility test plan](../../docs/technical-feasibility-test-plan.md) §3, §3.1

"Observed" means read from the machine or service. "Driver" means the driver stated it and it has not been checked independently.

## Driver decisions

| Topic | Decision |
| --- | --- |
| Claude terms | Test for the driver's personal use only, with the unmodified Claude Code binary and Anthropic's own browser sign-in. See [F-02](f-02-official-docs.md#hard-constraint-review). |
| Live-call allowance | Up to 40 short turns per provider for all of Phase 0. Stop if any plan window passes 50% used. |
| Sign-in profiles | Separate, empty config folders using the driver's existing accounts. The normal sign-ins stay untouched. |
| GitHub test repositories | None. Assume GitHub features work as documented. |

## Effect of having no GitHub test repositories

This departs from the test plan, which requires real GitHub evidence for P0-05 to P0-08 and parts of P0-03 and P0-09.

- Results that rest on GitHub's documentation are recorded as **assumed from documentation**, never as PASS.
- Our own logic can still be tested against a fake GitHub built from the documented behaviour, and against a local bare Git remote. That evidence is SIMULATED.
- The plan's GO rule (§6) does not allow this substitution. At G-01 the driver must either accept it as an explicit exception or run the live checks.
- The documentation does not settle some behaviour. F-02 lists those [open points](f-02-official-docs.md#not-settled-by-the-documentation).
- No CI or branch rules were configured, because there is no repository to hold them.

## Billing

| Provider | Overage | Source | Before the first live task |
| --- | --- | --- | --- |
| Claude | Usage credits off | Driver | Confirm sign-in mode and usage-credit state from the provider's own report |
| ChatGPT / Codex | Credit balance zero, no automatic top-up | Driver | Confirm ChatGPT sign-in mode and credit balance from the provider's own report |

These settings can change at any time, so the launch check must read them on each run. If the state is unknown, the run is blocked.

## Machine and toolchain

| Item | Observed |
| --- | --- |
| Machine | Apple M1 Pro, arm64, 8 cores, 32 GB RAM |
| OS | macOS 27.3 (26C62) |
| Free disk | 36 GiB of 460 GiB (92% used) |
| Go | 1.27.5 darwin/arm64, in `/usr/local/go` |
| Git | 2.54.0 (Apple Git-157) |
| GitHub CLI | 2.106.0, started through a wrapper script in `~/.local/bin` |
| Claude Code | 2.1.355, native install |
| Codex | CLI not on the PATH. A `~/.codex` folder exists and was not opened. |
| ACP adapters | Not installed |
| Node | 24.18.1 through nvm |
| Browsers | Chrome 159.0.8154.113, Safari 27.3 |
| Dev container | CLI 0.93.0, Docker 29.8.2 (OrbStack) |

## Accounts

| Provider | Detail | Source |
| --- | --- | --- |
| Claude | Signed in with `claude.ai`, first-party API, Pro plan | Observed |
| ChatGPT | Paid plan, tier not recorded. P0-01 reads it from Codex. | Driver |
| GitHub | Pro plan | Driver |
| GitHub CLI | Token in the macOS keychain, SSH for Git, scopes `gist`, `read:org`, `repo` | Observed |

## Risks for the next tickets

1. **`OPENAI_API_KEY` is set in the driver's shell.** The Codex adapter can use it as a paid sign-in method. Only the variable's name was read. Child processes must start from an allowlisted environment.
2. **Codex must be installed** before P0-01, at a pinned version.
3. **Codex keychain entries may not be separate for each `CODEX_HOME`.** The pages checked don't say. Establish this before any test sign-in, so it cannot replace the normal one. Claude documents a separate keychain entry for each `CLAUDE_CONFIG_DIR`.
4. **Disk space is limited.** Check free space before adding runtimes and worktrees.
