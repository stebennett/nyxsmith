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
	outcome     bool   // keep the input as the run's result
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
	texts = map[string]any{"type": "array", "items": text}
)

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
	{name: "get_card_context", description: "Read the card, unit and current commit that this run works on.", schema: object(map[string]any{}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			if _, err := decode[struct{}](args); err != nil {
				return "", err
			}
			head, err := g.broker.Head(ctx, grant.Unit)
			if err != nil {
				return "", err
			}
			b, err := json.Marshal(map[string]any{"card": grant.Card, "unit": grant.Unit, "role": grant.Role, "head_sha": head})
			return string(b), err
		}},
	{name: "propose_requirements", description: "Propose requirements for the driver to approve.", roles: []Role{Refiner}, outcome: true,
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
	{name: "submit_plan", description: "Submit the plan for this card.", roles: []Role{Planner}, outcome: true,
		schema: object(map[string]any{"base_sha": text, "approach": text, "steps": texts}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			in, err := decode[struct {
				BaseSHA  string `json:"base_sha"`
				Approach string
				Steps    []string
			}](args)
			if err != nil {
				return "", err
			}
			if in.Approach == "" || len(in.Steps) == 0 {
				return "", invalid("approach and steps are required")
			}
			return "", g.atHead(ctx, grant, in.BaseSHA)
		}},
	{name: "request_checkpoint", description: "Ask the harness to commit this worktree and push its branch. Agents cannot commit or push.",
		roles: []Role{Implementer}, outcome: true, schema: object(map[string]any{"expected_head": text, "summary": text}),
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
			sha, err := g.broker.Checkpoint(ctx, grant.Unit, in.ExpectedHead, in.Summary)
			return "committed " + sha, err
		}},
	{name: "submit_review", description: "Submit the review of the unit's current commit. The verdict is accepted or changes_requested.",
		roles: []Role{Reviewer}, outcome: true,
		schema: object(map[string]any{"head_sha": text, "verdict": map[string]any{"type": "string", "enum": []string{"accepted", "changes_requested"}},
			"findings": map[string]any{"type": "array", "items": object(map[string]any{
				"severity": map[string]any{"type": "string", "enum": []string{"blocking", "nit"}}, "path": text, "summary": text})}}),
		run: func(ctx context.Context, g *Gateway, grant Grant, args json.RawMessage) (string, error) {
			in, err := decode[struct {
				HeadSHA  string `json:"head_sha"`
				Verdict  string
				Findings []struct{ Severity, Path, Summary string }
			}](args)
			if err != nil {
				return "", err
			}
			if in.Verdict != "accepted" && in.Verdict != "changes_requested" {
				return "", invalid("unknown verdict %q", in.Verdict)
			}
			for _, f := range in.Findings {
				if f.Severity == "blocking" && in.Verdict == "accepted" || f.Severity != "blocking" && f.Severity != "nit" {
					return "", invalid("the findings do not fit the verdict")
				}
			}
			return "", g.atHead(ctx, grant, in.HeadSHA)
		}},
	{name: "request_merge", description: "Ask the harness to merge this unit with the manifest that the driver approved.",
		roles: []Role{Release}, outcome: true, schema: object(map[string]any{"manifest_id": text, "expected_head": text}),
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
