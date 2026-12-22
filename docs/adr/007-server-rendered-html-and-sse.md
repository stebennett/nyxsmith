# ADR-007: Server-rendered HTML and SSE

## Status

Proposed implementation.

## Context

Desktop local app, small set of rich operations; live agent output, resilient browser reconnect.

## Decision

Go templates with HTML/CSS/plain JS, HTTP commands and SSE persisted cursor.

## Alternatives

React SPA, WebSocket for all actions, desktop native GUI.

## Consequences

Minimal frontend dependencies, straightforward same-origin controls; custom small JS for board/chat/reconnect.

## Evidence and validation

Required: Browser refresh/replay, inaccessible action prevention, keyboard workflows, large logs, untrusted Markdown/XSS tests.

Evidence: none recorded yet.

## References

- [Technical specification](../agent-orchestrator-technical-spec.md), section 14
