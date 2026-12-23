package release

import (
	"io"
	"strings"
	"testing"
)

func TestPrompts_EndOfInputIsNoAnswer(t *testing.T) {
	if yes, err := PromptYesNo(io.Discard, strings.NewReader(""), "Push?", true); err == nil || yes {
		t.Errorf("PromptYesNo() = %v, %v", yes, err)
	}
	if v, err := PromptVersion(io.Discard, strings.NewReader(""), "1.2.3"); err == nil {
		t.Errorf("PromptVersion() = %q", v)
	}
}

func TestPrompts_KeepLaterAnswers(t *testing.T) {
	in := strings.NewReader("3\r\n1.3.0\nfirst\nsecond\n\nn\n\ny")
	if v, err := PromptVersion(io.Discard, in, "1.2.3"); err != nil || v != "1.3.0" {
		t.Fatalf("version %q, %v", v, err)
	}
	if items := PromptLines(io.Discard, in, "Added"); len(items) != 2 || items[1] != "second" {
		t.Fatalf("items %v", items)
	}
	for i, want := range []bool{false, true, true} { // "n", empty, "y" without a line end
		if yes, err := PromptYesNo(io.Discard, in, "?", true); err != nil || yes != want {
			t.Errorf("answer %d: %v, %v", i, yes, err)
		}
	}
}
