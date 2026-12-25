//go:build !integration
// +build !integration

package smtp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

// scriptedSMTP answers each command with reply(command, n), where n counts the
// commands with that verb over all connections. An empty reply means silence,
// "close" closes the connection.
func scriptedSMTP(t *testing.T, reply func(verb string, n int) string) (cfg *Config, connections *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	connections = &atomic.Int32{}
	counts := make(chan map[string]int, 1)
	counts <- map[string]int{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = fmt.Fprint(conn, "220 fake.test\r\n")
				in := bufio.NewScanner(conn)
				body := false
				for in.Scan() {
					verb := "."
					if body && in.Text() != "." {
						continue
					}
					if !body {
						verb = strings.ToUpper(strings.Fields(in.Text() + " ?")[0])
					}
					body = false
					c := <-counts
					c[verb]++
					n := c[verb]
					counts <- c
					answer := reply(verb, n)
					if answer == "" {
						answer = map[string]string{
							"EHLO": "250-fake.test\r\n250 AUTH PLAIN", "DATA": "354 go", "AUTH": "235 ok",
						}[verb]
						if answer == "" {
							answer = "250 ok"
						}
					}
					switch answer {
					case "close":
						return
					case "silent":
						continue
					}
					body = verb == "DATA" && strings.HasPrefix(answer, "354")
					_, _ = fmt.Fprint(conn, answer+"\r\n")
				}
			}()
		}
	}()
	cfg = NewConfig()
	cfg.Host = "127.0.0.1"
	cfg.Port = ln.Addr().(*net.TCPAddr).Port
	return cfg, connections
}

func newSession(t *testing.T, cfg *Config) send.Sender {
	t.Helper()
	open, err := NewSessionSenders(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

var testMessage = send.Message{From: "a@test", To: []string{"b@test"}, Raw: []byte("Subject: x\r\n\r\nhello\r\n")}

func TestSessionSender_ReusesConnection(t *testing.T) {
	cfg, connections := scriptedSMTP(t, func(string, int) string { return "" })
	s := newSession(t, cfg)
	for i := range maxSessionMessages + 1 {
		if _, err := s.Send(t.Context(), testMessage); err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
	}
	if n := connections.Load(); n != 2 {
		t.Fatalf("%d connections, want 2 (one per %d messages)", n, maxSessionMessages)
	}
}

func TestSessionSender_ReconnectsAfterServerClosed(t *testing.T) {
	cfg, connections := scriptedSMTP(t, func(verb string, n int) string {
		if verb == "RSET" && n == 1 {
			return "close"
		}
		return ""
	})
	s := newSession(t, cfg)
	for range 3 {
		if _, err := s.Send(t.Context(), testMessage); err != nil {
			t.Fatal(err)
		}
	}
	if n := connections.Load(); n != 2 {
		t.Fatalf("%d connections, want 2", n)
	}
}

func TestSessionSender_Refusals(t *testing.T) {
	tests := []struct {
		name, verb, answer string
		want               send.Disposition
		connections        int32 // after a second, successful message
	}{
		{"recipient refused", "RCPT", "550 no such user", send.Permanent, 1},
		{"greylisted", "RCPT", "451 try later", send.Deferred, 1},
		{"mailbox full", "RCPT", "452 4.2.2 mailbox full", send.Deferred, 1},
		{"server full", "MAIL", "452 4.3.1 insufficient system resources", send.Overloaded, 1},
		{"content refused", ".", "554 spam", send.Permanent, 1},
		{"server closing", "MAIL", "421 bye", send.Overloaded, 2},
		{"connection lost before confirmation", ".", "close", send.Temporary, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, connections := scriptedSMTP(t, func(verb string, n int) string {
				if verb == tt.verb && n == 1 {
					return tt.answer
				}
				return ""
			})
			s := newSession(t, cfg)
			_, err := s.Send(t.Context(), testMessage)
			if err == nil || ClassifySendError(err).Disposition != tt.want {
				t.Fatalf("err = %v, disposition %v, want %v", err, ClassifySendError(err), tt.want)
			}
			if _, err := s.Send(t.Context(), testMessage); err != nil {
				t.Fatalf("next message: %v", err)
			}
			if n := connections.Load(); n != tt.connections {
				t.Fatalf("%d connections, want %d", n, tt.connections)
			}
		})
	}
}

func TestSessionSender_SetupFailures(t *testing.T) {
	t.Run("authentication", func(t *testing.T) {
		cfg, _ := scriptedSMTP(t, func(verb string, _ int) string {
			if verb == "AUTH" {
				return "535 5.7.8 bad credentials"
			}
			return ""
		})
		cfg.Username, cfg.Password, cfg.NoStartTLS = "u", "p", true
		_, err := newSession(t, cfg).Send(t.Context(), testMessage)
		var reply *textproto.Error
		if !errors.As(err, &reply) || reply.Code != 535 || ClassifySendError(err).Disposition != send.Refused {
			t.Fatalf("err = %v, want 535 as a setup failure", err)
		}
	})
	t.Run("connection refused", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		cfg := NewConfig()
		cfg.Host, cfg.Port = "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		if _, err := newSession(t, cfg).Send(t.Context(), testMessage); ClassifySendError(err).Disposition != send.Unreachable {
			t.Fatalf("err = %v, want no connection", err)
		}
	})
}

// Without the watch on the context a silent server would block the caller.
func TestSenders_SilentServer(t *testing.T) {
	for _, verb := range []string{"MAIL", "."} {
		cfg, _ := scriptedSMTP(t, func(v string, _ int) string {
			if v == verb {
				return "silent"
			}
			return ""
		})
		raw, err := OpenSender(cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		for name, s := range map[string]send.Sender{"session": newSession(t, cfg), "raw": raw} {
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			begun := time.Now()
			_, err := s.Send(ctx, testMessage)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) || ClassifySendError(err).Disposition != send.Temporary {
				t.Errorf("%s, silent after %s: err = %v", name, verb, err)
			}
			if d := time.Since(begun); d > 5*time.Second {
				t.Errorf("%s, silent after %s: took %v", name, verb, d)
			}
		}
	}
}

func TestRoute(t *testing.T) {
	tests := []struct {
		cfg  Config
		want string
	}{
		{Config{Host: "Mail.Test", Port: 25}, "mail.test:25"},
		{Config{Host: "mail.test", Port: 587, SMTPS: true}, "mail.test:465"},
		{Config{Host: "mail.test", Port: 587, SMTPS: true, PortExplicit: true}, "mail.test:587"},
		{Config{Host: "mail.test", Port: 25, ConnectAddress: "10.0.0.1"}, "mail.test:25@10.0.0.1"},
		{Config{Host: "example.test", Port: 25, UseMX: true}, "mx:example.test:25"},
		{Config{Host: "mail.test", Port: 587, Username: "Alice@Test"}, "alice@test@mail.test:587"},
	}
	for _, tt := range tests {
		if got := Route(&tt.cfg); got != tt.want {
			t.Errorf("Route() = %q, want %q", got, tt.want)
		}
	}
}
