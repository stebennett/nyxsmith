package isolation

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScratchMustBePrivate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open, link := filepath.Join(dir, "open"), filepath.Join(dir, "link")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{open, link} {
		if privateDir(path) == nil {
			t.Errorf("%s was accepted", path)
		}
	}
	for range 2 { // a new folder, then the same one again
		if err := privateDir(filepath.Join(dir, "new")); err != nil {
			t.Error(err)
		}
	}
}
