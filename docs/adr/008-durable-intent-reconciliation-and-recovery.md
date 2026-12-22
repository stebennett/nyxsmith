# ADR-008: Durable intent, reconciliation and recovery

## Status

Proposed implementation.

## Context

Mac sleep/restart, provider timeouts, ambiguous writes, partial stack merges.

## Decision

State + events in same transaction, durable operation intents, lease fences, native resume when safe else checkpoint reconstruction.

## Alternatives

In-memory queue, replay every action, full event sourcing, third-party workflow persistence.

## Consequences

More explicit failure states and storage tests; no blind mutation retry or duplicate logical review count.

## Evidence and validation

Required: Kill process at each journal boundary, recover with real/fake GitHub, reboot/cooldown and storage restore.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
