# ADR-002: GitHub backlog, SQLite execution

## Status

Accepted product constraint; proposed relational schema.

## Context

Backlog survives application replacement; execution requires local durable state and fast reads.

## Decision

GitHub Issues authority; local cache, approvals, jobs, evidence and event stream in one project SQLite; shared tiny registry separately. Journal external effects.

## Alternatives

SQLite-only backlog, GitHub Projects as workflow state, Git-backed logs, remote PostgreSQL.

## Consequences

Clear authority and offline cached reads; eventual consistency and conflict handling are required. No claim of cross-system atomic writes.

## Evidence and validation

Required: External issue edit, failed write, ambiguous create, restart, closure reconciliation, consistent restore.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
