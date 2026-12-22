# ADR-005: Worktree isolation and broker-owned remote Git

## Status

Conditional on enforcement feasibility.

## Context

Concurrency must preserve original checkout and other cards; remote push/merge authority is sensitive.

## Decision

Unique managed branch/worktree per unit, leases, role filesystem/process restrictions and credential-isolated broker. Worktrees alone are not a security boundary.

## Alternatives

Shared checkout; full independent clones; containers/VMs per runtime.

## Consequences

Efficient shared objects; common Git metadata needs restricted access. May require additional supported isolation mechanisms or independent clones if enforcement fails.

## Evidence and validation

Required: AC-05/12, symlink and common-metadata escape tests, concurrent work, dirty main checkout preservation.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
