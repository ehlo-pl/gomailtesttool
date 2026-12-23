package pop3

import (
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ehlo-pl/gomailtesttool/internal/common/logger"
)

// scriptedPOP3 answers each command line with reply(line); "" closes the
// connection.
func scriptedPOP3(t *testing.T, reply func(line string) string) *Config {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = io.WriteString(conn, "+OK ready\r\n")
				in := bufio.NewScanner(conn)
				for in.Scan() {
					answer := reply(in.Text())
					if answer == "" {
						return
					}
					_, _ = io.WriteString(conn, answer)
					if strings.HasSuffix(answer, "truncated") {
						return
					}
				}
			}()
		}
	}()
	cfg := NewConfig()
	cfg.Host, cfg.Port = "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
	cfg.Username, cfg.Password, cfg.NoStartTLS = "u", "p", true
	cfg.Subject, cfg.Count, cfg.ExportDir = "hello", 10, t.TempDir()
	return cfg
}

// mailbox answers for two messages with the same Message-ID.
func mailbox(override map[string]string) func(string) string {
	return func(line string) string {
		verb := strings.ToUpper(strings.Fields(line + " ?")[0])
		if answer, ok := override[verb]; ok {
			return answer
		}
		n := strings.Fields(line + " ? ?")[1]
		head := "Subject: Hello\r\nMessage-ID: <same@example.com>\r\n\r\n"
		switch verb {
		case "CAPA":
			return "+OK\r\nUSER\r\nSASL XOAUTH2\r\n.\r\n"
		case "LIST":
			return "+OK\r\n1 10\r\n2 10\r\n.\r\n"
		case "TOP":
			return "+OK\r\n" + head + ".\r\n"
		case "RETR":
			return "+OK\r\n" + head + "copy " + n + "\r\n.\r\n"
		}
		return "+OK\r\n"
	}
}

func runExport(t *testing.T, cfg *Config) (files []string, err error) {
	t.Helper()
	err = exportMessages(t.Context(), cfg, logger.Discard(), nil)
	files, _ = filepath.Glob(filepath.Join(cfg.ExportDir, "export", "*", "*.eml"))
	return files, err
}

func TestExportMessages_SameMessageID(t *testing.T) {
	cfg := scriptedPOP3(t, mailbox(nil))
	cfg.Action, cfg.Delete = ActionExportMessages, true
	files, err := runExport(t, cfg)
	if err != nil || len(files) != 2 {
		t.Fatalf("files %v, %v, want both messages", files, err)
	}
	for i, f := range files {
		if data, _ := os.ReadFile(f); !strings.Contains(string(data), "copy ") {
			t.Errorf("file %d: %q", i, data)
		}
	}
}

func TestExportAndDelete_FailuresAreErrors(t *testing.T) {
	for name, tt := range map[string]struct{ action, verb, answer string }{
		"delete refused":  {ActionDeleteMessages, "DELE", "-ERR no\r\n"},
		"export refused":  {ActionExportMessages, "RETR", "-ERR no\r\n"},
		"truncated":       {ActionExportMessages, "RETR", "+OK\r\nSubject: Hello\r\n\r\ntruncated"},
		"headers refused": {ActionDeleteMessages, "TOP", "-ERR no\r\n"},
	} {
		cfg := scriptedPOP3(t, mailbox(map[string]string{tt.verb: tt.answer}))
		cfg.Action = tt.action
		if files, err := runExport(t, cfg); err == nil || len(files) != 0 {
			t.Errorf("%s: err = %v, files %v", name, err, files)
		} else if name == "truncated" && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAuth_RefusedTokenIsAnError(t *testing.T) {
	reason := base64.StdEncoding.EncodeToString([]byte(`{"status":"401"}`))
	for final, wantErr := range map[string]bool{"-ERR bad token\r\n": true, "": true, "+OK\r\n": false} {
		cfg := scriptedPOP3(t, func(line string) string {
			if strings.HasPrefix(line, "AUTH") {
				return fmt.Sprintf("+ %s\r\n", reason)
			}
			return final
		})
		cfg.AuthMethod = "XOAUTH2"
		c := NewPOP3Client(cfg)
		if err := c.Connect(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := c.Auth(t.Context(), "u", "", "bad"); (err != nil) != wantErr {
			t.Errorf("final reply %q: err = %v", final, err)
		}
		_ = c.Close()
	}
}
