package issues

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// OpState is how far a write to GitHub got.
type OpState string

// The states of a write.
const (
	Pending   OpState = "pending"   // certainly not applied, so it can be sent
	Sent      OpState = "sent"      // sent, or about to be; the outcome was not read yet
	Done      OpState = "done"      // GitHub was read back and shows the intended content
	Ambiguous OpState = "ambiguous" // GitHub does not show it, but it could still arrive
	Conflict  OpState = "conflict"  // GitHub shows something else; the driver must decide
)

// Op is the durable record of one intended write.
type Op struct {
	Digest     string  `json:"digest"` // of the intent, so a key cannot be reused
	State      OpState `json:"state"`
	Attempts   int     `json:"attempts"`
	IssueID    int64   `json:"issue_id"`
	Number     int     `json:"number"`
	Hash       string  `json:"hash"`                 // of the requirements that were read back
	Candidates []int   `json:"candidates,omitempty"` // issues that share a marker
	Note       string  `json:"note,omitempty"`
	Marker     string  `json:"marker,omitempty"` // finds a created issue
	Draft      *Draft  `json:"draft,omitempty"`
}

// Journal keeps the writes in a file. P0-09 tests the same idea in SQLite.
type Journal struct {
	path string
	ops  map[string]Op
}

// OpenJournal loads the journal at path, or starts an empty one.
func OpenJournal(path string) (*Journal, error) {
	j := &Journal{path: path, ops: map[string]Op{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read journal: %w", err)
	}
	if err := json.Unmarshal(b, &j.ops); err != nil {
		return nil, fmt.Errorf("decode journal: %w", err)
	}
	return j, nil
}

// save stores op under key before returning, in one step.
func (j *Journal) save(key string, op Op) error {
	j.ops[key] = op
	b, err := json.MarshalIndent(j.ops, "", "  ")
	if err != nil {
		return fmt.Errorf("encode journal: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(j.path), "journal-*")
	if err != nil {
		return fmt.Errorf("save journal: %w", err)
	}
	_, err = f.Write(b)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return errors.Join(fmt.Errorf("save journal: %w", err), os.Remove(f.Name()))
	}
	if err := os.Rename(f.Name(), j.path); err != nil {
		return fmt.Errorf("save journal: %w", err)
	}
	return nil
}
