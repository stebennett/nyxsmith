# nyxsmith

A local agent orchestrator for software development on macOS, built for a single driver.

It takes GitHub issues through refinement, planning, implementation, review and release, using Codex and Claude through your own subscriptions. You approve the requirements before work starts and the reviewed changes before anything merges.

**Status:** planning. There is no working software yet. A technical feasibility phase comes before any production code.

## Development

All development happens in the dev container, which holds the pinned Go toolchain and project tools. You need Docker and either VS Code with the Dev Containers extension or the [`devcontainer` CLI](https://github.com/devcontainers/cli).

In VS Code, run **Dev Containers: Reopen in Container**. From a terminal:

```sh
devcontainer up --workspace-folder .
devcontainer exec --workspace-folder . bash
```

After changing anything in `.devcontainer/`, add `--remove-existing-container` to the `up` command to rebuild.

Commit inside the container, so the Git hooks find their tools. If Git there has no identity, set one for this repository with `git config --local user.name` and `git config --local user.email`. Push and open pull requests from the host, because the container holds no credentials.

The container is Linux and the product targets macOS, so native macOS checks and live provider tests run on the host. See [engineering standards §5.1](docs/engineering-standards.md#51-toolchain-and-dependencies).

## Documents

- [Product requirements](docs/agent-orchestrator-prd.md)
- [Technical specification](docs/agent-orchestrator-technical-spec.md)
- [Technical feasibility test plan](docs/technical-feasibility-test-plan.md)
- [Engineering standards](docs/engineering-standards.md)
- [UI mockups](docs/harness-mockups.html): download and open in a browser
- [Architecture decisions](docs/adr/README.md)
- [Backlog](TODOS.md)

Contributors, including coding agents, should start with [AGENTS.md](AGENTS.md).
