package release

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// readLine returns the next line of r without its end. It reads byte by byte:
// a buffered reader would swallow the answers to the following questions. At
// the end of the input the error is io.EOF.
func readLine(r io.Reader) (string, error) {
	var line []byte
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		if n > 0 {
			if b[0] == '\n' {
				return strings.TrimSpace(string(line)), nil
			}
			line = append(line, b[0])
		}
		if err == io.EOF && len(line) > 0 {
			return strings.TrimSpace(string(line)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// errNoAnswer: the end of the input is not an answer, least of all a "yes".
var errNoAnswer = errors.New("the input ended before the question was answered")

func answer(r io.Reader) (string, error) {
	line, err := readLine(r)
	if err == io.EOF {
		return "", errNoAnswer
	}
	return line, err
}

// PromptLine reads a single line from r after printing the prompt to w.
func PromptLine(w io.Writer, r io.Reader, prompt string) (string, error) {
	if _, err := fmt.Fprint(w, prompt); err != nil {
		return "", err
	}
	return readLine(r)
}

// PromptYesNo asks a yes/no question and returns true if the user enters y/Y/yes.
// defaultYes controls what an empty response means. The end of the input is an
// error.
func PromptYesNo(w io.Writer, r io.Reader, question string, defaultYes bool) (bool, error) {
	hint := "[y/N]"
	if defaultYes {
		hint = "[Y/n]"
	}
	if _, err := fmt.Fprintf(w, "%s %s: ", question, hint); err != nil {
		return false, err
	}
	ans, err := answer(r)
	if err != nil {
		return false, err
	}
	ans = strings.ToLower(ans)
	if ans == "" {
		return defaultYes, nil
	}
	return ans == "y" || ans == "yes", nil
}

// PromptVersion asks for a new version, showing suggestions.
// Returns the validated version string chosen by the user.
func PromptVersion(w io.Writer, r io.Reader, current string) (string, error) {
	nextPatch, _ := SuggestNextPatch(current)
	nextMinor, _ := SuggestNextMinor(current)

	if _, err := fmt.Fprintf(w, "Current version: %s\n", current); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(w, "  [1] Next patch: %s\n", nextPatch); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(w, "  [2] Next minor: %s\n", nextMinor); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(w, "  [3] Custom version\n"); err != nil {
		return "", err
	}
	if _, err := fmt.Fprint(w, "Choice [1]: "); err != nil {
		return "", err
	}

	choice, err := answer(r)
	if err != nil {
		return "", err
	}

	switch choice {
	case "", "1":
		return nextPatch, nil
	case "2":
		return nextMinor, nil
	case "3":
		if _, err := fmt.Fprint(w, "Enter version: "); err != nil {
			return "", err
		}
		v, err := answer(r)
		if err != nil {
			return "", err
		}
		if err := ValidateVersion(v); err != nil {
			return "", err
		}
		return v, nil
	default:
		// User may have typed a version directly
		if err := ValidateVersion(choice); err == nil {
			return choice, nil
		}
		return "", fmt.Errorf("invalid choice %q", choice)
	}
}

// PromptLines collects multiple lines for a changelog section until the user enters an empty line.
// Returns nil if no items were entered.
func PromptLines(w io.Writer, r io.Reader, section string) []string {
	_, _ = fmt.Fprintf(w, "%s (one item per line, empty line to finish):\n", section)
	var items []string
	for {
		_, _ = fmt.Fprint(w, "  > ")
		line, err := readLine(r)
		if err != nil || line == "" {
			break
		}
		items = append(items, line)
	}
	return items
}
