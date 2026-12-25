//go:build !integration

package smtp

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

// startTLSServer serves one connection and advertises AUTH only after STARTTLS,
// and only advertises STARTTLS when offer is true.
func startTLSServer(t *testing.T, offer bool) int {
	t.Helper()
	hs := httptest.NewTLSServer(nil) // only used for its test certificate
	cert := hs.TLS.Certificates[0]
	hs.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		r := bufio.NewReader(conn)
		encrypted, data := false, false
		reply := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
		reply("220 test")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			verb := strings.ToUpper(strings.TrimRight(line, "\r\n"))
			switch {
			case data:
				if verb == "." {
					data = false
					reply("250 queued")
				}
			case strings.HasPrefix(verb, "EHLO"):
				reply("250-test")
				switch {
				case encrypted:
					reply("250 AUTH PLAIN")
				case offer:
					reply("250 STARTTLS")
				default:
					reply("250 8BITMIME")
				}
			case verb == "STARTTLS":
				reply("220 go ahead")
				conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
				r = bufio.NewReader(conn)
				encrypted = true
			case strings.HasPrefix(verb, "AUTH"):
				if encrypted {
					reply("235 ok")
				} else {
					reply("538 encryption required")
				}
			case verb == "DATA":
				data = true
				reply("354 go")
			case verb == "QUIT":
				reply("221 bye")
				return
			default:
				reply("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestActionsForcedSTARTTLS(t *testing.T) {
	actions := map[string]func(*Config) error{
		ActionTestAuth: func(c *Config) error {
			return testAuth(context.Background(), c, &noopCSV{}, slog.New(slog.DiscardHandler))
		},
		ActionSendMail: func(c *Config) error {
			return SendMail(context.Background(), c, nil, slog.New(slog.DiscardHandler))
		},
	}
	for action, run := range actions {
		for name, offer := range map[string]bool{"offered": true, "not offered": false} {
			t.Run(action+"/"+name, func(t *testing.T) {
				cfg := NewConfig()
				cfg.Action = action
				// A random port is outside the opportunistic list, so only
				// --starttls can trigger the upgrade.
				cfg.Host, cfg.Port, cfg.Timeout = "127.0.0.1", startTLSServer(t, offer), 5*time.Second
				cfg.StartTLS, cfg.SkipVerify = true, true
				cfg.Username, cfg.Password, cfg.AuthMethod = "u", "p", "PLAIN"
				cfg.From, cfg.To = "a@example.com", []string{"b@example.com"}

				err := run(cfg)
				if offer && err != nil {
					t.Fatalf("error = %v, want success", err)
				}
				if !offer && (err == nil || !strings.Contains(err.Error(), "STARTTLS required")) {
					t.Fatalf("error = %v, want STARTTLS required", err)
				}
			})
		}
	}
}

// Without --starttls, a nonstandard port is still upgraded when AUTH is only
// available on the encrypted connection.
func TestActionsUpgradeToObtainAUTH(t *testing.T) {
	actions := map[string]func(*Config) error{
		ActionTestAuth: func(c *Config) error {
			return testAuth(context.Background(), c, &noopCSV{}, slog.New(slog.DiscardHandler))
		},
		ActionSendMail: func(c *Config) error {
			return SendMail(context.Background(), c, nil, slog.New(slog.DiscardHandler))
		},
		"sendraw": func(c *Config) error {
			s, err := OpenSender(c, nil)
			if err != nil {
				return err
			}
			_, err = s.Send(context.Background(), send.Message{From: c.From, To: c.To, Raw: []byte("Subject: t\r\n\r\nb\r\n")})
			return err
		},
	}
	for action, run := range actions {
		t.Run(action, func(t *testing.T) {
			cfg := NewConfig()
			cfg.Action = action
			cfg.Host, cfg.Port, cfg.Timeout = "127.0.0.1", startTLSServer(t, true), 5*time.Second
			cfg.SkipVerify = true
			cfg.Username, cfg.Password, cfg.AuthMethod = "u", "p", "PLAIN"
			cfg.From, cfg.To = "a@example.com", []string{"b@example.com"}

			if err := run(cfg); err != nil {
				t.Fatalf("error = %v, want success", err)
			}
		})
	}
}

type noopCSV struct{}

func (noopCSV) WriteHeader([]string) error       { return nil }
func (noopCSV) WriteRow([]string) error          { return nil }
func (noopCSV) Close() error                     { return nil }
func (noopCSV) ShouldWriteHeader() (bool, error) { return false, nil }
