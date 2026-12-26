# Feasibility spikes

Disposable code for Phase 0. It is not part of the harness and is not a base for production packages. See the [feasibility test plan](../docs/technical-feasibility-test-plan.md) and the [backlog](../TODOS.md).

| Folder | Purpose |
| --- | --- |
| `cmd/fixture`, `fixtures` | Create a test project: a Go repository with a known bug, a seeded fake GitHub and canary files |
| `cmd/probe`, `probe` | Local web page to run an agent, answer it, cancel, resume and save evidence |
| `adapters` | ACP v1 client that supervises an agent process |
| `isolation`, `cmd/attempt` | Limits for each role, a sandbox for project tests, and a program that tries to get past them |
| `scriptmodel` | Stand-in for a provider's model, to drive the real agent programs |
| `gateway` | Tools that each role may use, over MCP, with checked plans, reviews and evidence |
| `ghcli` | Signs in to GitHub through the GitHub CLI, without holding the token |
| `broker` | The only code that starts branches, commits and pushes for an agent |
| `runtimes` | Pinned Codex and Claude ACP adapters |
| `fakeagent` | Scripted agent that calls no model |
| `fakegithub` | Stand-in for GitHub's REST API, sign-in and Git server, with fault injection |
| `issues` | Sync, edits, dependencies and interrupted writes for the GitHub Issues backlog |
| `childenv` | Allowlisted environment for agent processes |
| `evidence` | Redacted result records |
| `gitcmd` | Runs Git without the driver's configuration or identity |
| `reports` | Results that are safe to commit |

## Use

Build in the dev container for the Mac, then run on the host:

```sh
devcontainer exec --workspace-folder . env GOOS=darwin GOARCH=arm64 go build -o bin/ ./spikes/cmd/...
bin/fixture -dir "$HOME/nyxsmith-fixture"
bin/probe -fixture "$HOME/nyxsmith-fixture"
```

Open the link that the probe prints. Anyone with the link can act as the driver, so do not share it. Press Ctrl-C to stop the probe and its agents.

The probe starts with only the fake agent. To add Codex and Claude, install the pinned adapters and give the probe a folder for their separate sign-in profiles. Real runs use your subscriptions.

```sh
(cd spikes/runtimes/codex && npm ci --ignore-scripts)
(cd spikes/runtimes/claude && npm ci --ignore-scripts)
bin/probe -fixture "$HOME/nyxsmith-fixture" -runtimes "$PWD/spikes/runtimes" -profiles "$HOME/nyxsmith-profiles"
```

To show the GitHub connection, add `-gh` with the path of the GitHub CLI program, for example `/opt/homebrew/bin/gh`. It uses your existing sign-in, and can renew it if it has expired. A wrapper script is refused.

`bin/fixture -dir PATH -verify` reports whether any canary file or Git ref has changed. The fixture folder must be new and outside any Git repository. Delete it when you have finished.

To see a particular behaviour, choose a fake scenario on the page. Evidence is saved in the fixture's `evidence` folder; copy only reviewed results into `reports`.

## Limits

- **Fake results are SIMULATED.** They show that our own logic works, not how a provider or GitHub behaves. The evidence writer refuses a REAL record from a fake run.
- **Each prompt to a real agent needs a passed billing check.** Anything unknown blocks the run. See the [report](reports/p0-01-p0-02-subscription-runners.md).
- **Only runs with a role are limited.** Choose a role and unit on the page. A run without a role is for sign-in tests and is not confined. See the [report](reports/p0-03-isolation.md).
- **Ending an agent ends every process it started.** The process tree is scanned once a second, so a command started just before a crash could survive.
- **Redaction works on one piece of text at a time.** A secret split across two streamed messages is not caught on screen or in the event log.
- **Runs are saved in the fixture's `state` folder.** A restarted probe ends what the last one left running and shows how each run stands. Only one probe can use a fixture. See the [report](reports/p0-04-runner-contract.md).
- **The fake GitHub accepts dependency cycles,** because GitHub's documentation does not say what it does with them.
