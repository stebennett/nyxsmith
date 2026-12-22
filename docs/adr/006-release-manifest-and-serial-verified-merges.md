# ADR-006: Release manifest and serial, verified merges

## Status

Accepted gate semantics; proposed verification design.

## Context

Driver must approve exact reviewed scope; rebase and stack drift can change code.

## Decision

Immutable approved manifest; expected-head verification, strict freshness policy where external writers exist, conservative patch equivalence and revalidation, one merge per repo.

## Alternatives

Merge by PR number only; merge all stacked PRs automatically; require approval after every mechanical rebase; always use GitHub merge queue.

## Consequences

Safe conservative pauses, possible repeated checks and review. GitHub expected head is not target CAS; protection/queue compatibility must be validated.

## Evidence and validation

Required: AC-11/13–15; external head change, target race, parent squash, descendant conflict, externally merged PR, ambiguous merge.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
