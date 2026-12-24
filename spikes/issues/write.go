package issues

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ErrKeyReused means that an operation key was used for a different write.
var ErrKeyReused = errors.New("the operation key belongs to a different write")

// marker is an HTML comment, which GitHub does not display.
var marker = regexp.MustCompile(`\n*<!-- nyxsmith:op=[0-9a-f]{32} -->`)

// normal ignores the line endings that GitHub's editor may change.
func normal(body string) string { return strings.ReplaceAll(body, "\r\n", "\n") }

// Requirements returns the body without the harness's marker.
func (i Issue) Requirements() string { return marker.ReplaceAllString(normal(i.Body), "") }

// hash identifies the requirements. Any change to the text counts, because prose
// cannot be told apart from acceptance criteria.
func hash(i Issue) string { return digest(i.Requirements()) }

func digest(v any) string {
	b, _ := json.Marshal(v) // only strings and structs of strings are passed
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Draft is a new issue.
type Draft struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Labels []string `json:"labels"`
}

// Change lists the fields to edit; the others keep their value on GitHub.
type Change struct {
	Title, Body *string
	AddLabels   []string
	DropLabels  []string
}

// FieldConflict is a field that changed on GitHub since the driver saw it.
type FieldConflict struct{ Field, Base, Remote, Proposed string }

// load returns the operation under key, or a new one.
func (b *Backlog) load(key, intent string) (Op, error) {
	op, ok := b.j.ops[key]
	if !ok {
		return Op{Digest: intent, State: Pending}, nil
	}
	if op.Digest != intent {
		return Op{}, ErrKeyReused
	}
	return op, nil
}

// Create makes an issue at most once for each key. If GitHub may have received
// an earlier request, it looks for the issue and does not send again.
func (b *Backlog) Create(ctx context.Context, key string, d Draft) (Op, error) {
	if marker.MatchString(d.Body) {
		return Op{}, errors.New("the text contains a marker that belongs to another issue")
	}
	op, err := b.load(key, digest([]any{"create", d}))
	if err != nil {
		return Op{}, err
	}
	if op.Marker == "" {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return Op{}, fmt.Errorf("create marker: %w", err)
		}
		op.Marker, op.Draft = "<!-- nyxsmith:op="+hex.EncodeToString(raw)+" -->", &d
	}
	switch {
	case op.IssueID != 0:
		return op, nil
	case op.State != Pending:
		return b.findCreated(ctx, key, op)
	}
	return b.sendCreate(ctx, key, op)
}

// ConfirmNotCreated sends an ambiguous creation again, on the driver's word that
// no issue exists. It looks once more first.
func (b *Backlog) ConfirmNotCreated(ctx context.Context, key string) (Op, error) {
	op, ok := b.j.ops[key]
	if !ok || op.Draft == nil || op.State != Ambiguous {
		return op, errors.New("this is not an ambiguous creation")
	}
	op, err := b.findCreated(ctx, key, op)
	if err != nil || op.State != Ambiguous {
		return op, err
	}
	return b.sendCreate(ctx, key, op)
}

func (b *Backlog) sendCreate(ctx context.Context, key string, op Op) (Op, error) {
	op.State, op.Note = Sent, ""
	op.Attempts++
	if err := b.j.save(key, op); err != nil {
		return op, err
	}
	labels := op.Draft.Labels
	if labels == nil {
		labels = []string{}
	}
	var made Issue
	_, err := b.c.do(ctx, http.MethodPost, "/repos/"+b.o.Repo+"/issues",
		map[string]any{"title": op.Draft.Title, "body": withMarker(op.Draft.Body, op.Marker), "labels": labels}, &made)
	switch {
	case uncertain(err):
		return b.findCreated(ctx, key, op)
	case err != nil:
		op.State = Pending
		return op, errors.Join(err, b.j.save(key, op))
	}
	return b.checkCreated(ctx, key, op, made.Number)
}

func withMarker(body, m string) string { return strings.TrimLeft(body+"\n\n"+m, "\n") }

// findCreated looks for the issue that carries the operation's marker.
func (b *Backlog) findCreated(ctx context.Context, key string, op Op) (Op, error) {
	all, err := b.listIssues(ctx, time.Time{})
	if err != nil {
		return op, fmt.Errorf("look for the issue: %w", err)
	}
	op.Candidates = nil
	for _, it := range all {
		if !it.Pull && strings.Contains(it.Body, op.Marker) {
			op.Candidates = append(op.Candidates, it.Number)
		}
	}
	switch len(op.Candidates) {
	case 0:
		op.State, op.Note = Ambiguous, "GitHub does not list the issue, but the request may still take effect"
	case 1:
		return b.checkCreated(ctx, key, op, op.Candidates[0])
	default:
		op.State, op.Note = Conflict, "several issues carry this operation's marker"
	}
	return op, b.j.save(key, op)
}

// checkCreated records the identity and whether GitHub kept what was sent.
func (b *Backlog) checkCreated(ctx context.Context, key string, op Op, number int) (Op, error) {
	it, err := b.Get(ctx, number)
	if err != nil {
		return op, fmt.Errorf("read the new issue: %w", err)
	}
	op.IssueID, op.Number, op.Hash = it.ID, it.Number, hash(it)
	op.State = Done
	if it.Title != op.Draft.Title || it.Requirements() != normal(op.Draft.Body) || missing(it.Labels, op.Draft.Labels) {
		op.State, op.Note = Conflict, "the issue exists but differs from the draft"
	}
	return op, b.j.save(key, op)
}

func hasLabel(labels []string, l string) bool {
	return slices.ContainsFunc(labels, func(x string) bool { return strings.EqualFold(x, l) })
}

func missing(labels, want []string) bool {
	return slices.ContainsFunc(want, func(l string) bool { return !hasLabel(labels, l) })
}

// Edit changes an issue that the driver last saw as base. It reads GitHub first,
// sends nothing if a field in ch has changed since, and reads the result back.
// Repeating an interrupted edit is safe: it starts from a fresh read.
func (b *Backlog) Edit(ctx context.Context, key string, base Issue, ch Change) (Op, []FieldConflict, error) {
	if ch.Body != nil && marker.MatchString(*ch.Body) {
		return Op{}, nil, errors.New("the text contains a marker that belongs to another issue")
	}
	op, err := b.load(key, digest([]any{"edit", base.ID, base.Title, hash(base), ch}))
	if err != nil || op.State == Done {
		return op, nil, err
	}
	op.IssueID, op.Number = base.ID, base.Number
	now, err := b.Get(ctx, base.Number)
	if err != nil {
		return op, nil, err
	}
	if now.ID != base.ID {
		return op, nil, errors.New("the number now belongs to another issue")
	}
	conflicts := conflictsIn(base, now, ch)
	if len(conflicts) > 0 {
		op.State, op.Note = Conflict, "the issue changed on GitHub"
		return op, conflicts, b.j.save(key, op)
	}
	fields := patch(now, ch)
	if len(fields) == 0 {
		op.State, op.Hash, op.Note = Done, hash(now), ""
		return op, nil, b.j.save(key, op)
	}
	op.State, op.Note = Sent, ""
	op.Attempts++
	if err := b.j.save(key, op); err != nil {
		return op, nil, err
	}
	_, writeErr := b.c.do(ctx, http.MethodPatch, issuePath(b.o.Repo, base.Number), fields, nil)
	if writeErr != nil && !uncertain(writeErr) {
		op.State = Pending
		return op, nil, errors.Join(writeErr, b.j.save(key, op))
	}
	got, err := b.Get(ctx, base.Number)
	if err != nil {
		return op, nil, fmt.Errorf("read the issue back: %w", err)
	}
	conflicts = conflictsIn(now, got, ch)
	switch {
	case len(patch(got, ch)) == 0:
		op.State, op.Hash = Done, hash(got)
	case len(conflicts) == 0 && writeErr != nil:
		op.State, op.Note = Ambiguous, "GitHub does not show the edit, but the request may still take effect"
	default:
		op.State, op.Note = Conflict, "GitHub shows different content after the edit"
	}
	return op, conflicts, b.j.save(key, op)
}

// patch returns the fields that still have to change, so that everything else
// is left alone.
func patch(now Issue, ch Change) map[string]any {
	out := map[string]any{}
	if ch.Title != nil && now.Title != *ch.Title {
		out["title"] = *ch.Title
	}
	if ch.Body != nil && now.Requirements() != normal(*ch.Body) {
		out["body"] = *ch.Body
		if m := strings.TrimSpace(marker.FindString(normal(now.Body))); m != "" {
			out["body"] = withMarker(*ch.Body, m)
		}
	}
	labels := slices.DeleteFunc(slices.Clone(now.Labels), func(l string) bool { return hasLabel(ch.DropLabels, l) })
	for _, l := range ch.AddLabels {
		if !hasLabel(labels, l) {
			labels = append(labels, l)
		}
	}
	slices.Sort(labels)
	if !slices.Equal(labels, now.Labels) {
		out["labels"] = labels
	}
	return out
}

// conflictsIn returns the fields in ch that no longer have their base value,
// unless they already have the proposed one. Labels are added and removed one by
// one, so they never conflict.
func conflictsIn(base, now Issue, ch Change) []FieldConflict {
	var out []FieldConflict
	check := func(field, was, is string, to *string) {
		if to != nil && is != was && is != normal(*to) {
			out = append(out, FieldConflict{field, was, is, *to})
		}
	}
	check("title", base.Title, now.Title, ch.Title)
	check("body", base.Requirements(), now.Requirements(), ch.Body)
	return out
}

// Approve records the driver's approval of the text that the operation under key
// wrote. GitHub must have confirmed that text and must still show it.
func (b *Backlog) Approve(ctx context.Context, key string) error {
	op := b.j.ops[key]
	if op.State != Done {
		return errors.New("the text is not confirmed on GitHub")
	}
	it, err := b.Get(ctx, op.Number)
	if err != nil {
		return err
	}
	c := b.Cards[op.IssueID]
	switch {
	case c == nil || it.ID != op.IssueID:
		return errors.New("the issue is not in the last sync")
	case it.State != "open":
		return errors.New("the issue is closed")
	case hash(it) != op.Hash:
		return errors.New("the text changed on GitHub")
	}
	c.Issue, c.Approved = it, op.Hash
	return nil
}
