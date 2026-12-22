# ADR-001: Local modular monolith

## Status

Proposed implementation.

## Context

Single driver, local macOS, project-specific process; complex durable coordination but no distributed service requirement.

## Decision

Go modular monolith with embedded UI, SQLite and managed subprocesses. One live dispatcher per repository.

## Alternatives

Kubernetes/kagent-style deployment; split frontend/API/worker service; generic durable workflow platform.

## Consequences

Low installation burden, straightforward recovery and testing. Requires explicit internal module boundaries, worker supervision and local coordination. No horizontal scaling.

## Evidence and validation

Required: Start two distinct projects; reject duplicate same-repo launch; close browser without interrupting work.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
