package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

type toolError struct{ code, message string }

func (e toolError) Error() string { return e.code + ": " + e.message }

type tool struct {
	name        string
	description string
	roles       []Role // empty means every role
	changes     bool   // refused while a question is open or once the run has a result
	outcome     bool   // keep the input as a result
	schema      map[string]any
	run         func(context.Context, *Gateway, Grant, json.RawMessage) (string, error)
}

func (t tool) allows(r Role) bool { return len(t.roles) == 0 || slices.Contains(t.roles, r) }

func list(r Role) []map[string]any {
	out := []map[string]any{}
	for _, t := range tools {
		if t.allows(r) {
			out = append(out, map[string]any{"name": t.name, "description": t.description, "inputSchema": t.schema,
				// The gateway enforces its own rules, so agents need not ask first.
				"annotations": map[string]any{"destructiveHint": false, "openWorldHint": false}})
		}
	}
	return out
}

// decode accepts only the fields of T, so an agent cannot state an identity.
func decode[T any](args json.RawMessage) (v T, err error) {
	d := json.NewDecoder(bytes.NewReader(args))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return v, toolError{"invalid_input", err.Error()}
	}
	return v, nil
}

func invalid(format string, args ...any) error {
	return toolError{"invalid_input", fmt.Sprintf(format, args...)}
}

var (
	text  = map[string]any{"type": "string"}
	texts = listOf(text)
	count = map[string]any{"type": "integer"}
)

func listOf(items any) map[string]any { return map[string]any{"type": "array", "items": items} }

func oneOf(values []string) map[string]any { return map[string]any{"type": "string", "enum": values} }

const checkpointTool = "request_checkpoint"

func object(properties map[string]any) map[string]any {
	required := []string{}
	for name := range properties {
		required = append(required, name)
	}
	slices.Sort(required)
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

// atHead refuses a result about a commit that is not the unit's current one.
func (g *Gateway) atHead(ctx context.Context, grant Grant, sha string) error {
	head, err := g.broker.Head(ctx, grant.Unit)
	if err != nil {
		return err
	}
	if head != sha {
		return toolError{"refused", "the unit is at " + head}
	}
	return nil
}

var tools = []tool{
	{name: "get_card_context", description: "Read the card, unit, current commit and approved versions that this run works on.", schema: object(map[string]any{}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			if _, err := decode[struct{}](args); err != nil {
				return "", err
			}
			head, err := g.broker.Head(ctx, grant.Unit)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(map[string]any{"card": grant.Card, "unit": grant.Unit, "role": grant.Role, "head_sha": head,
				"spec_id": grant.Spec, "config_id": grant.Config})
			return string(b), err
		}},
	{name: "propose_requirements", description: "Propose requirements for the driver to approve.", roles: []Role{Refiner}, changes: true, outcome: true,
		schema: object(map[string]any{"markdown": text, "criteria": texts}),
		run: func(_ context.Context, _ *Gateway, _ Grant, args json.RawMessage) (string, error) {
			in, err := decode[struct {
				Markdown string
				Criteria []string
			}](args)
			if err == nil && (in.Markdown == "" || len(in.Criteria) == 0) {
				err = invalid("markdown and criteria are required")
			}
			return "", err
		}},
	{name: "ask_driver", description: "Ask the driver for a decision that you cannot make. End your turn after this. The answer comes as your next message.",
		changes: true, schema: object(map[string]any{"topic": text, "question": text}),
		run: func(_ context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			in, err := decode[struct{ Topic, Question string }](args)
			if err != nil {
				return "", err
			}
			if in.Topic == "" || in.Question == "" {
				return "", invalid("topic and question are required")
			}
			return g.ask(grant, in.Topic, in.Question)
		}},
	{name: "run_checks", description: "Have the harness run one of the project's checks, such as tests, on this unit. A result for a commit has an evidence ID.",
		roles: []Role{Implementer, Reviewer}, changes: true, schema: object(map[string]any{"check": text}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			in, err := decode[struct{ Check string }](args)
			if err != nil {
				return "", err
			}
			return g.runCheck(ctx, grant, in.Check)
		}},
	{name: "submit_plan", description: "Submit the plan for this card. Subtasks may depend on each other, but not in a circle.", roles: []Role{Planner},
		changes: true, outcome: true,
		schema: object(map[string]any{"schema_version": count, "spec_id": text, "config_id": text, "base_sha": text, "approach": text,
			"units":    listOf(object(map[string]any{"id": text, "title": text})),
			"subtasks": listOf(object(map[string]any{"id": text, "unit_id": text, "summary": text, "depends_on": texts, "paths": texts, "tests": texts}))}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			in, err := decode[planInput](args)
			if err != nil {
				return "", err
			}
			if err := in.check(); err != nil {
				return "", err
			}
			if in.SpecID != grant.Spec || in.ConfigID != grant.Config {
				return "", toolError{"refused", "this run works from " + grant.Spec + " and " + grant.Config}
			}
			return "", g.atHead(ctx, grant, in.BaseSHA)
		}},
	{name: checkpointTool, description: "Ask the harness to commit this worktree and push its branch. Agents cannot commit or push.",
		roles: []Role{Implementer}, changes: true, outcome: true, schema: object(map[string]any{"expected_head": text, "summary": text}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			in, err := decode[struct {
				ExpectedHead string `json:"expected_head"`
				Summary      string
			}](args)
			if err != nil {
				return "", err
			}
			if in.Summary == "" {
				return "", invalid("summary is required")
			}
			return g.checkpoint(ctx, grant, in.ExpectedHead, in.Summary)
		}},
	{name: "submit_review", description: "Submit the review of the unit's current commit. An open blocking finding needs the verdict changes_requested. " +
		"The checks and any finding's evidence are evidence IDs from run_checks; a finding without one has an empty string.",
		roles: []Role{Reviewer}, changes: true, outcome: true,
		schema: object(map[string]any{"schema_version": count, "verdict": oneOf(verdicts), "checks_performed": texts,
			"reviewed_units": listOf(object(map[string]any{"unit_id": text, "head_sha": text})),
			"findings": listOf(object(map[string]any{"id": text, "severity": oneOf(severities), "path": text, "line": count,
				"evidence": text, "summary": text, "disposition": oneOf(dispositions)}))}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			in, err := decode[reviewInput](args)
			if err != nil {
				return "", err
			}
			return "", g.checkReview(ctx, grant, in)
		}},
	{name: "request_merge", description: "Ask the harness to merge this unit with the manifest that the driver approved.",
		roles: []Role{Release}, changes: true, outcome: true, schema: object(map[string]any{"manifest_id": text, "expected_head": text}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			in, err := decode[struct {
				ManifestID   string `json:"manifest_id"`
				ExpectedHead string `json:"expected_head"`
			}](args)
			if err != nil {
				return "", err
			}
			return "", g.broker.RequestMerge(ctx, grant.Unit, in.ManifestID, in.ExpectedHead)
		}},
}
