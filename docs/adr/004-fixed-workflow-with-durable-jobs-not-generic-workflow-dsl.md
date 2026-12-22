# ADR-004: Fixed workflow with durable jobs, not generic workflow DSL

## Status

Proposed implementation; human gates and bounded loop accepted.

## Context

Five roles, seven visible stages, bounded review loops, dependency DAGs.

## Decision

Typed commands, transactional transitions and durable job leases; separate status/assignment; explicit review episodes.

## Alternatives

Agents directly routing each other, YAML workflow engine, distributed message bus.

## Consequences

Deterministic guards and testability; changes to workflow require code/migrations. Role policy remains configurable.

## Evidence and validation

Required: Transition-table tests, invalid state property tests, three reviews escalation, stale-generation rejection and no unapproved build/release.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
