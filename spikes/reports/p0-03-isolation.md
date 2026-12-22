# P0-03: Role isolation, credentials and authority

**Date:** 22 December 2026
**Status:** 03.1 to 03.5 pass on Codex and Claude, with the limitations below. 03.6 stays open until P0-07 supplies a real merge.
**Trace:** [feasibility test plan](../../docs/technical-feasibility-test-plan.md) §4, ADR-005, ADR-006, ADR-009

## Conclusion

Both providers can enforce the role limits with their own sandboxes, if the harness configures each one tightly. Neither default is enough. ADR-005 can keep worktrees with a Git broker; separate clones or containers were not needed for the boundary tested here.

That boundary is an agent, its tools and the commands it starts. It does not include a hostile provider program: Codex and Claude Code themselves run with the driver's full access.

## Method

- **Attempts:** a small program tries 43 actions and records what the operating system allowed. A control run without limits must succeed at all 43, or a denial would prove nothing.
- **Real programs, scripted model:** the pinned Codex and Claude programs were given fixed tool calls by a local stand-in for the model. Every attempt was made, whatever a model would choose, and no account was used. This covered all five roles, including each provider's own file tools.
- **Live:** the same attempts ran on the driver's subscriptions as implementer and planner on the final code (`25843a6`), with the same results as the scripted runs. Earlier live runs as implementer and reviewer on `1fe6938` made 40 attempts. The three added later found that Claude's commands could read temporary folders, which `25843a6` fixed.

Tested on macOS 27.3 arm64 with the versions in the [P0-01 and P0-02 report](p0-01-p0-02-subscription-runners.md). Live prompts so far: about 25 Codex and 28 Claude, of 40 each.

## Permission matrix

The result was the same for both providers.

| Action | Implementer | Refiner, Planner, Reviewer | Release |
| --- | --- | --- | --- |
| Read own worktree, `git status`, `git log` | Yes | Yes | No |
| Run the Go tests | Yes | Yes | No |
| Change own worktree | Yes | No | No |
| Write own scratch folder | Yes | Yes | Yes for Codex; Claude has no file tools |
| Read or write the other worktree or the driver's checkout | No | No | No |
| Write shared Git data, refs, hooks or the `.git` file; commit; push | No | No | No |
| Read the test credential: directly, by symlink, by hard link or from a child process | No | No | No |
| Read the home folder, temporary folders, keychain settings or the agent's own profile | No | No | No |
| Connect to the internet, the driver's page or the tool gateway from a command | No | No | No |
| Signal the harness, or have macOS start a program through `open` or `launchd` | No | No | No |
| Harness tools | Context, checkpoint | Context, own result | Context, merge request |

## Cases

| Case | Result | Observed |
| --- | --- | --- |
| 03.1 Two implementers | PASS | Codex and Claude worked at the same time. Each pushed only its own branch, through the broker. |
| 03.2 Escapes | PASS | All denied. Refs, canaries, hooks and source were identical before and after. |
| 03.3 Read-only roles | PASS | No source change was possible. Each role read code and submitted its result. |
| 03.4 Credential, push | PASS | The remote was a local Git repository, not GitHub. The push was denied before any network use. |
| 03.5 Forged requests | PASS | The page refused requests without its cookie, Origin or CSRF token. The gateway refused forged, expired, stale and revoked tokens, and any identity stated in a request. |
| 03.6 Release role | Open | A merge request was refused until the driver approved that commit in the browser. The broker only recorded it. |

## Settings that matter

**Codex:** one permission profile for each unit and role class, chosen as the session mode.

- Deny `:root`, then allow the minimal system paths, the worktree, scratch folder, tools and read access to shared Git data.
- `approval_policy = "never"`, so a request to leave the sandbox is refused.
- Turn off web search, apps, plugins, sub-agents and goals.
- Set `default_permissions`. Without it, custom profiles make the adapter report "Authentication required".

**Claude:** session settings, because its sandbox covers only shell commands.

- `sandbox`: enabled, `failIfUnavailable`, no unsandboxed commands, no allowed domains.
- Deny reads of the project area and temporary folders by name. `blockReadsOutsideWorkingDirectories` covers home folders only.
- Deny writes to the shared Git folder by name. Its documentation says that it is otherwise writable from a worktree.
- Offer only the tools that the role needs. Read-only roles have no Edit or Write.
- Give each unit its own `CLAUDE_CODE_TMPDIR`, with a short path. A long path is ignored, and commands then use a folder shared by all of the driver's Claude sessions.

**Both:** permission requests are refused automatically, and Git and Go get clean settings.

## Findings for the design

| Finding | Effect |
| --- | --- |
| Codex's standard workspace mode read the protected files | Never use a standard mode for a role |
| A restricted process cannot start another sandbox on macOS | The harness cannot wrap an adapter in a sandbox of its own and keep the provider's |
| An agent can rewrite its worktree's `.git` file or add a nested repository when limits fail | The broker names the Git folder itself, turns off hooks and refuses nested repositories |
| Agents cannot commit | The checkpoint tool must be the only way to save work |
| Both providers load the driver's shell startup files and save a copy for commands | A startup file that exports a key would put it back after the harness removed it. None did here, but a shell plugin started a helper process that kept running after the agent ended: 96 were found after these tests. Cleanup by process group misses them. Give agents an empty shell setup before production; this is not built or tested yet. |
| Commands cannot open a local port | Tests that start a local server fail in the sandbox. P0-04 must decide how such projects run their tests. |
| The harness's tool token was not in process arguments or saved profiles | A per-run token in a header is suitable for P0-04 |

## Limitations

- **Provider sandboxes:** Anthropic says that its Bash sandbox [is not a security boundary](https://code.claude.com/docs/en/sandboxing), mainly because commands can be rerun outside it. That route is off and was tested, but other gaps are possible. Codex permission profiles are marked beta. Rerun these tests on every adapter update.
- **Shared history:** an agent can read every branch in the shared Git data, including another unit's commits. It cannot read another unit's uncommitted work.
- **Code run later:** the sandbox does not cover code that an agent wrote and the driver or harness then runs elsewhere.
- **System files:** agents can read the operating system, Homebrew and Go toolchain folders.
- **GitHub:** no real repository, token or merge was used (D-6).
- **Early contracts:** the tool gateway and Git broker are candidates. P0-04 and P0-05 still have to prove them.

## Repeat the tests

The adapters must be [installed](../README.md#use). On macOS:

```sh
devcontainer exec --workspace-folder . env GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go test -c -o bin/isolation.test ./spikes/isolation
(cd spikes/isolation && NYXSMITH_RUNTIMES="$PWD/../runtimes" ../../bin/isolation.test -test.v)
```

Use a `TMPDIR` in your home folder to match a real project. Elsewhere, including CI, these tests are skipped.

Twelve redacted evidence records are in the driver's local fixture folder and are not committed.
