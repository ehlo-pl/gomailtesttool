package export

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteUnique(t *testing.T) {
	path := filepath.Join(t.TempDir(), "msg_1.eml")
	for _, step := range []struct{ content, want string }{
		{"first", "msg_1.eml"}, {"second", "msg_1_2.eml"}, {"first", "msg_1.eml"}, {"third", "msg_1_3.eml"},
	} {
		got, err := WriteUnique(path, []byte(step.content))
		if err != nil || filepath.Base(got) != step.want {
			t.Fatalf("%s: %s, %v, want %s", step.content, got, err, step.want)
		}
		if data, _ := os.ReadFile(got); string(data) != step.content {
			t.Fatalf("%s contains %q", got, data)
		}
	}
	if _, err := WriteUnique(filepath.Join(t.TempDir(), "missing", "x.eml"), nil); err == nil {
		t.Error("missing directory: no error")
	}
}

func TestIncomplete(t *testing.T) {
	if err := Incomplete("deleted", 3, nil); err != nil {
		t.Error(err)
	}
	cause := errors.New("denied")
	if err := Incomplete("deleted", 3, []error{cause}); !errors.Is(err, cause) {
		t.Error(err)
	}
}
