package send

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/errclass"
)

// Verdict is a Disposition with the wait the server asked for, if any.
type Verdict struct {
	Disposition Disposition
	RetryAfter  time.Duration // 0 = not given
}

type verdictError struct {
	err     error
	verdict Verdict
}

func (e *verdictError) Error() string { return e.err.Error() }
func (e *verdictError) Unwrap() error { return e.err }

// WithVerdict attaches v to err. The message is unchanged.
func WithVerdict(err error, v Verdict) error {
	if err == nil {
		return nil
	}
	return &verdictError{err: err, verdict: v}
}

// VerdictOf returns the verdict attached to err. Without one it judges err as
// a failed HTTP request or a network error.
func VerdictOf(err error) Verdict {
	var (
		judged *verdictError
		status *StatusError
	)
	switch {
	case errors.As(err, &judged):
		return judged.verdict
	case errors.As(err, &status):
		return HTTPVerdict(status.Code, status.Header)
	}
	return networkVerdict(err)
}

// StatusError is an HTTP response with an unexpected status.
type StatusError struct {
	Message string
	Code    int
	Header  http.Header
	Body    []byte
}

func (e *StatusError) Error() string { return e.Message }

// NewStatusError describes resp; format and args make the message.
func NewStatusError(resp *http.Response, body []byte, format string, args ...any) *StatusError {
	return &StatusError{Message: fmt.Sprintf(format, args...), Code: resp.StatusCode, Header: resp.Header, Body: body}
}

// HTTPVerdict judges a failed request to a mail API. Refused credentials, a
// wrong endpoint or mailbox, and throttling concern every message alike, so
// they do not count against the one being sent.
func HTTPVerdict(status int, header http.Header) Verdict {
	v := Verdict{RetryAfter: ParseRetryAfter(header.Get("Retry-After"))}
	switch {
	case status == http.StatusUnauthorized, status == http.StatusForbidden, status == http.StatusNotFound,
		status == http.StatusProxyAuthRequired:
		v.Disposition = Refused
	case status == http.StatusTooManyRequests, status == http.StatusServiceUnavailable:
		v.Disposition = Overloaded
	case status == http.StatusRequestTimeout, status == http.StatusConflict, status < 400, status >= 500:
		v.Disposition = Temporary
	default:
		v.Disposition = Permanent
	}
	return v
}

// ForLogin turns the verdict on a login request into one on the message, which
// was not transferred.
func (v Verdict) ForLogin() Verdict {
	switch v.Disposition {
	case Overloaded, Refused:
	case Permanent:
		v.Disposition = Refused
	default:
		v.Disposition = Setup
	}
	return v
}

// ParseRetryAfter reads a Retry-After header: seconds or a date. It returns 0
// if the value is missing, invalid or in the past.
func ParseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil {
		return max(0, time.Duration(seconds)*time.Second)
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

// BeforeTransfer judges an error that happened before the message was
// transferred, so that a lost connection is not ambiguous.
func BeforeTransfer(err error) Verdict {
	v := VerdictOf(err)
	if v.Disposition == Temporary && !errors.Is(err, context.Canceled) {
		v.Disposition = Unreachable
	}
	return v
}

// networkVerdict judges an error without an HTTP status. If no connection or
// login came about, the message was never offered to the server.
func networkVerdict(err error) Verdict {
	if errors.Is(err, context.Canceled) {
		return Verdict{Disposition: Temporary} // stopped by the caller
	}
	switch kind, _ := errclass.Classify(err); kind {
	case errclass.Auth, errclass.Access:
		return Verdict{Disposition: Refused}
	case errclass.DNS, errclass.TLS:
		return Verdict{Disposition: Setup}
	}
	var op *net.OpError
	if errors.As(err, &op) && (op.Op == "dial" || op.Op == "proxyconnect") {
		return Verdict{Disposition: Unreachable}
	}
	return Verdict{Disposition: Temporary}
}
