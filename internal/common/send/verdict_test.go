package send

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestVerdictOf(t *testing.T) {
	_, dialErr := net.DialTimeout("tcp", "127.0.0.1:1", time.Second)
	status := func(code int, retryAfter string) error {
		return fmt.Errorf("wrapped: %w", &StatusError{Code: code, Header: http.Header{"Retry-After": {retryAfter}}})
	}
	tests := []struct {
		name string
		err  error
		want Verdict
	}{
		{"attached", WithVerdict(errors.New("x"), Verdict{Permanent, 0}), Verdict{Permanent, 0}},
		{"400", status(400, ""), Verdict{Permanent, 0}},
		{"401", status(401, ""), Verdict{Refused, 0}},
		{"413", status(413, ""), Verdict{Permanent, 0}},
		{"429", status(429, "17"), Verdict{Overloaded, 17 * time.Second}},
		{"500", status(500, ""), Verdict{Temporary, 0}},
		{"503", status(503, "-1"), Verdict{Overloaded, 0}},
		{"connection refused", dialErr, Verdict{Unreachable, 0}},
		{"unknown host", &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", IsNotFound: true}}, Verdict{Setup, 0}},
		{"cancelled", &net.OpError{Op: "dial", Err: context.Canceled}, Verdict{Temporary, 0}},
		{"connection lost", &net.OpError{Op: "read", Err: errors.New("reset")}, Verdict{Temporary, 0}},
		{"unknown", errors.New("x"), Verdict{Temporary, 0}},
	}
	for _, tt := range tests {
		if got := VerdictOf(tt.err); got != tt.want {
			t.Errorf("%s: VerdictOf() = %+v, want %+v", tt.name, got, tt.want)
		}
	}
	if d := ParseRetryAfter(time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)); d < 50*time.Second || d > time.Minute {
		t.Errorf("Retry-After date: %v", d)
	}
}

func TestVerdictOf_UnreachableProxy(t *testing.T) {
	err := &net.OpError{Op: "proxyconnect", Net: "tcp", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route")}}
	if d := VerdictOf(err).Disposition; d != Unreachable {
		t.Errorf("disposition %v, want Unreachable", d)
	}
}
