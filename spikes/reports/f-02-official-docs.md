# F-02: Official documentation check

**Checked:** 22 December 2026
**Status:** complete
**Trace:** [feasibility test plan](../../docs/technical-feasibility-test-plan.md) §3.1, §7

This records what the documentation says. It is not evidence that anything works on the driver's machine or accounts.

## Summary

| Area | Finding | Effect |
| --- | --- | --- |
| Codex sign-in | Browser and device-code ChatGPT sign-in are documented for App Server clients | P0-01 can proceed |
| Claude sign-in | Agent SDK use draws on plan limits, but third-party apps may not offer claude.ai login | Personal use only; open risk |
| Overage | Both providers can spend credits once plan limits are reached | Check before every run |
| GitHub | Every required feature is documented, but on Pro, draft PRs work in public repos only | Assumed from documentation |

## Hard-constraint review

**Claude subscription terms: possible conflict, raised with the driver.**

- Anthropic [does not permit third-party developers](https://code.claude.com/docs/en/legal-and-compliance) to offer claude.ai login in their applications, or to route requests through Free, Pro, Max or Ultra credentials on behalf of their users. The [Agent SDK overview](https://code.claude.com/docs/en/agent-sdk/overview) repeats the login rule, "unless previously approved".
- The same legal page says this does not stop an end user signing in to the unmodified Claude Code binary with their own subscription. It also says plan limits assume ordinary, individual use of Claude Code and the Agent SDK.
- The [help centre](https://support.claude.com/en/articles/15036540-use-the-claude-agent-sdk-with-your-claude-plan) (30 October 2026) says Agent SDK, `claude -p` and third-party app usage still draw from subscription limits. It describes a billing change as paused, so this may change.

The documentation does not say which side a personal, open-source orchestrator falls on. The driver chose to test for personal use only. Resolve this with Anthropic before anyone else uses nyxsmith. FR-03's Claude sign-in button is the part most exposed.

**No other conflict found.** No page checked forbids using Codex this way. OpenAI's binding terms of use were not reviewed.

## Codex

Versions: `@openai/codex` 0.179.0. `@agentclientprotocol/codex-acp` is 2.16.1 on npm, while GitHub's latest release is v2.16.2. The adapter depends on Codex `^0.178.0`, which excludes 0.179.0.

- [Sign-in](https://learn.chatgpt.com/docs/auth): ChatGPT sign-in gives subscription access; an API key gives usage-based access.
- [App Server](https://learn.chatgpt.com/docs/app-server): `account/login/start` supports `chatgpt` and `chatgptDeviceCode`. `account/read` reports the account type and plan. Codex keeps and refreshes the tokens itself.
- **Transport:** use stdio. WebSocket is experimental and unsupported.
- **Experimental parts:** `tool/requestUserInput` and dynamic tools. This affects structured questions (01.4) and the tool contract (P0-04).
- **Limits:** `account/rateLimits/read` gives percentage used and reset time, plus credit details when the server returns them.
- **Overage:** on Plus and Pro, Codex can [automatically use credits you already have](https://learn.chatgpt.com/docs/pricing) after the included limit.
- **Settings to use:** `forced_login_method = "chatgpt"` and `cli_auth_credentials_store = "keyring"`. The keyring setting fails if the keychain is unavailable; the `auto` setting falls back to a plaintext file.
- **[ACP adapter](https://github.com/agentclientprotocol/codex-acp):** starts App Server and offers ChatGPT browser and device-code sign-in. It always advertises an `api-key` method too, which reads `CODEX_API_KEY` and then `OPENAI_API_KEY`. Never select it, and strip both variables.
- **Not used:** OpenAI also has a preview route where an app [holds the user's token itself](https://developers.openai.com/siwc/token-sharing-open-source/codex-app-server). Codex-managed sign-in avoids handling tokens.

## Claude

Versions: Claude Code 2.1.355, `@anthropic-ai/claude-agent-sdk` 0.3.355, `@agentclientprotocol/claude-agent-acp` 0.119.2 (released on the day of this check).

- **[Credential order](https://code.claude.com/docs/en/authentication):** cloud provider settings, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY`, `apiKeyHelper`, `CLAUDE_CODE_OAUTH_TOKEN` and some Anthropic profiles all outrank the subscription sign-in. With `-p`, an API key is always used when present.
- **Repository settings can change billing.** `apiKeyHelper` can come from a settings file, and the [ACP adapter](https://github.com/agentclientprotocol/claude-agent-acp) applies a project's `.claude/settings.json` without a trust prompt. A clean environment is not enough. Test this in 02.2.
- **Subscription guard:** `forceLoginMethod: "claudeai"` blocks sessions that use `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` or `apiKeyHelper`. The page recommends managed settings for enforcement, so check that it holds from user settings.
- **Sign-in through ACP needs a terminal command.** The adapter offers the subscription only as a `terminal` method that runs `claude auth login --claudeai`. FR-03 forbids driver terminal use, so 02.1 must show that the probe can run it in the background and complete it in the browser.
- **Account check:** `claude auth status` reports the sign-in method, provider and plan. The SDK has `accountInfo()`.
- **[Usage credits](https://support.claude.com/en/articles/12429409-manage-usage-credits-for-paid-claude-plans):** when on, requests continue at API rates after the plan limit. They can be turned off in Settings > Usage.
- **[Overage signals](https://code.claude.com/docs/en/agent-sdk/typescript):** the usage report has `extra_usage.is_enabled`, but its type is marked experimental. Rate-limit events carry status and may carry a reset time.
- **Questions and cancel:** the SDK documents `AskUserQuestion`, `canUseTool` and `interrupt()`.

## ACP

Both adapters serve [protocol v1](https://agentclientprotocol.com/protocol/v1/authentication). The Claude adapter calls v2 a preview that is not frozen, so start with v1.

## GitHub

REST API versions offered: `2026-03-10` and `2022-11-28`.

| Feature | Documented behaviour | Availability |
| --- | --- | --- |
| [Issue dependencies](https://docs.github.com/en/rest/issues/issue-dependencies) | List, add and remove "blocked by"; list "blocking". [Up to 50 issues per relationship type](https://github.blog/changelog/2025-08-21-dependencies-on-issues/). | Generally available |
| [Expected-head merge](https://docs.github.com/en/rest/pulls/pulls) | `sha` must match the PR head, otherwise 409. 405 if the merge cannot be performed. | No plan limit stated |
| [Draft PRs](https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/proposing-changes-to-your-work-with-pull-requests/about-pull-requests) | Cannot be merged until marked ready | [Free and Pro: public repos. Team and Enterprise Cloud: public and private.](https://docs.github.com/en/rest/pulls/pulls) |
| [Rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/about-rulesets) | Named actors can be allowed to bypass | Free: public repos. Pro: public and private. |
| [Strict status checks](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets) | Branch must be up to date with its base before merging | As rulesets |

**Private projects on Pro cannot use draft PRs.** They need the PRD's per-project opt-in to ordinary PRs.

**Classic branch protection exempts administrators by default.** The driver is the administrator, so the setup check must require "Do not allow bypassing" or a ruleset with no bypass for that account.

**GitHub now has [native stacked PRs](https://docs.github.com/en/pull-requests/reference/stacked-pull-requests).** This matters for ADR-006 and P0-08:

- PRs join a native stack only when someone links them, for example through `POST /repos/{owner}/{repo}/stacks`.
- `merge-async` is the required API for a stack, and it also merges every open PR below the one requested. The technical specification (§9.3) requires one verified merge at a time.
- Recommendation: keep ordinary chained PRs, and refuse to release a PR that belongs to a native stack until that path is designed.

### Not settled by the documentation

The driver chose to assume documented behaviour. The pages checked leave these points open:

1. Whether the dependency API rejects cycles. Our own cycle check must not rely on it.
2. Whether the strict up-to-date rule holds if the base moves during a merge request (07.5). The specification blocks guarded release where this can't be guaranteed.
3. What a caller sees when a response is lost after a merge or issue creation. Always read the state back before retrying.

## Limits of this check

- Pages were read as published on the date above, and versions move daily. Pin exact versions when a live test passes.
- Adapter behaviour comes from its README, documentation and source on the main branch, not from running a release.
- The 50-dependency limit comes from a search summary of GitHub's 2025 announcement, not from the current API page.
