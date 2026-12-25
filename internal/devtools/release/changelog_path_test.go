package release

import (
	"os"
	"path/filepath"
	"testing"
)

// New entries must go where the existing ones are.
func TestEntryPathIsTheChangelogDirectory(t *testing.T) {
	path := EntryPath(filepath.Join("..", "..", ".."), "4.3.19")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("no changelog entry at %s: %v", path, err)
	}
}
