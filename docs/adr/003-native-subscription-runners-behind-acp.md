# ADR-003: Native subscription runners behind ACP

## Status

Conditional on Phase 0.

## Context

Subscription usage and no CLI interaction are hard requirements. Provider-native tools already execute coding loops.

## Decision

ACP as preferred Go client protocol; official Codex/Claude native adapters if needed for supported subscription authentication or capabilities. Contract normalises lifecycle; block incompatibility.

## Alternatives

Strands, custom tool loop using direct API, unofficial token proxies, controlling interactive terminal UI, OpenCode.

## Consequences

Preserves supported auth and future runtime flexibility. ACP/SDK behaviours and permission controls must be proven, not assumed; possibly narrow native sidecar. No automatic provider/API fallback.

## Evidence and validation

Required: AC-19 plus billing/overage, cancellation, questions, resume, structured outputs and isolation on both providers.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
