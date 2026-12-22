# ADR-009: Versioned agent policy and typed tools

## Status

Accepted repo-level/role-level policy and collaboration; proposed mechanism.

## Context

Different repos and roles require TDD, engineering rules, structured handoffs and restricted capabilities.

## Decision

Repo YAML/Markdown with immutable run snapshots, typed MCP/equivalent gateway and independent reviewer context.

## Alternatives

Prompt-only instructions; DB-only agent definitions; unconstrained agent-to-agent chat.

## Consequences

Auditable/portable config, explicit schema governance, bounded tool errors. Actual enforcement required beyond prompts.

## Evidence and validation

Required: Invalid output, forged role identity, config changes mid-run, no source edits by read-only roles, test evidence/workflow integrity.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
