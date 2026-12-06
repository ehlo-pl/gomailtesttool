//go:build !integration

package mime

import (
	"bytes"
	"io"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"
)

// A body line over 998 bytes (e.g. a Wikipedia paragraph) must be transfer-
// encoded so servers such as KumoMTA do not reject it with "line too long".
func TestBuildEncodesLongLines(t *testing.T) {
	long := strings.Repeat("word ", 400) + "é" // 2000+ bytes, one line
	for name, m := range map[string]Message{
		"plain":       {From: "a@example.com", To: []string{"b@example.com"}, TextBody: "intro\n" + long},
		"html":        {From: "a@example.com", To: []string{"b@example.com"}, HTMLBody: long},
		"alternative": {From: "a@example.com", To: []string{"b@example.com"}, TextBody: long, HTMLBody: "<p>" + long + "</p>"},
	} {
		t.Run(name, func(t *testing.T) {
			data, err := Build(m)
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range strings.Split(string(data), "\r\n") {
				if len(line) > maxLineLength {
					t.Fatalf("line %d is %d bytes", i, len(line))
				}
			}
			if name == "alternative" {
				return
			}
			msg, err := mail.ReadMessage(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if got := msg.Header.Get("Content-Transfer-Encoding"); got != "quoted-printable" {
				t.Fatalf("Content-Transfer-Encoding = %q", got)
			}
			decoded, _ := io.ReadAll(quotedprintable.NewReader(msg.Body))
			if !strings.Contains(string(decoded), long) {
				t.Fatal("decoded body does not round-trip")
			}
		})
	}
}

func TestBuildLeavesShortLinesUnencoded(t *testing.T) {
	data, err := Build(Message{From: "a@example.com", To: []string{"b@example.com"}, TextBody: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Content-Transfer-Encoding") {
		t.Fatal("unexpected Content-Transfer-Encoding for a short body")
	}
}
