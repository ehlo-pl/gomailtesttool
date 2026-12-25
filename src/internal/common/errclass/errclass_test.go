package errclass

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func refusedDial(t *testing.T) error {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err == nil {
		_ = conn.Close()
		t.Fatal("dial to a closed port succeeded")
	}
	return err
}

func untrustedCert(t *testing.T) error {
	t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), &tls.Config{ServerName: "example.com"})
	if err == nil {
		_ = conn.Close()
		t.Fatal("untrusted certificate accepted")
	}
	return err
}

func readTimeout(t *testing.T) error {
	t.Helper()
	a, b := net.Pipe()
	defer func() { _ = a.Close(); _ = b.Close() }()
	_ = a.SetReadDeadline(time.Now().Add(-time.Second))
	_, err := a.Read(make([]byte, 1))
	return err
}

func TestClassify(t *testing.T) {
	refused := refusedDial(t)
	cases := []struct {
		name   string
		err    error
		kind   Kind
		reason string
	}{
		{"nil", nil, Unknown, ""},
		{"refused dial", fmt.Errorf("connection failed: %w", refused), Network, reasonRefused},
		{"untrusted certificate", fmt.Errorf("connection failed: %w", untrustedCert(t)), TLS, reasonTLS},
		{"read timeout", readTimeout(t), Network, reasonTimeout},
		{"deadline", fmt.Errorf("op: %w", context.DeadlineExceeded), Network, reasonTimeout},
		{"dns", fmt.Errorf("dial: %w", &net.DNSError{Err: "no such host", Name: "x.invalid"}), DNS, reasonDNS},
		{"tls alert in OpError", &net.OpError{Op: "remote error", Err: errors.New("tls: handshake failure")}, TLS, reasonTLS},
		{"other network", &net.OpError{Op: "read", Err: errors.New("reset")}, Network, reasonNetwork},
		{"login that lost the connection", fmt.Errorf("authentication failed: %w", refused), Network, reasonRefused},

		{"smtp auth", errors.New("authentication failed: 535 5.7.8 rejected"), Auth, reasonAuth},
		{"smtp raw auth", errors.New("smtp authentication (PLAIN) failed for u***: 535"), Auth, reasonAuth},
		{"imap login", errors.New("LOGIN failed: NO"), Auth, reasonAuth},
		{"ews 401", errors.New("HTTP 401 Unauthorized"), Auth, reasonAuth},
		{"jmap 403", errors.New("discovery failed with status 403: no"), Access, reasonAccess},
		{"entra", errors.New("AADSTS7000215: Invalid client secret"), Auth, reasonAuth},
		{"marked", fmt.Errorf("x: %w", Mark(Auth, errors.New("ErrorAccessDenied"))), Auth, reasonAuth},

		{"validation", errors.New("validation failed: tls: bad version, authentication failed"), Unknown, ""},
		{"smtp 550", errors.New("550 5.7.1 access denied, rejected by policy"), Unknown, ""},
		{"number", errors.New("message 401 not found"), Unknown, ""},
		{"http 404", errors.New("HTTP 404 Not Found"), Unknown, ""},
		{"auth setup", errors.New("authentication setup failed: cannot read key.pfx"), Unknown, ""},
		{"other", errors.New("something odd happened"), Unknown, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			kind, reason := Classify(c.err)
			if kind != c.kind || reason != c.reason {
				t.Fatalf("Classify(%v) = %q, %q; want %q, %q", c.err, kind, reason, c.kind, c.reason)
			}
		})
	}
}

func TestMark(t *testing.T) {
	if Mark(Auth, nil) != nil {
		t.Fatal("Mark(nil) must be nil")
	}
	base := errors.New("base")
	err := Mark(Auth, base)
	if !errors.Is(err, base) || err.Error() != "base" {
		t.Fatalf("Mark changed the error: %v", err)
	}
}

func TestDescribe(t *testing.T) {
	cases := map[string]error{
		"":                                     nil,
		"odd":                                  errors.New("odd"),
		"authentication failed: HTTP 401 x":    errors.New("HTTP 401 x"),
		"Authentication failed: 535":           errors.New("Authentication failed: 535"),
		"timed out: context deadline exceeded": context.DeadlineExceeded,
	}
	for want, err := range cases {
		if got := Describe(err); got != want {
			t.Errorf("Describe(%v) = %q, want %q", err, got, want)
		}
	}
}
