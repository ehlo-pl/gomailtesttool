package release

import (
	"os"
	"path/filepath"
	"testing"
)

// repoRoot is the repository root, one level above the Go module in src.
var repoRoot = filepath.Join("..", "..", "..", "..")

// New entries must go where the existing ones are.
func TestEntryPathIsTheChangelogDirectory(t *testing.T) {
	path := EntryPath(repoRoot, "4.3.19")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("no changelog entry at %s: %v", path, err)
	}
}

// The default version file must exist, or the release stops at step 3.
func TestDefaultVersionFileExists(t *testing.T) {
	opts := Options{ProjectRoot: repoRoot}
	if _, err := ReadVersion(opts.versionFile()); err != nil {
		t.Error(err)
	}
}
