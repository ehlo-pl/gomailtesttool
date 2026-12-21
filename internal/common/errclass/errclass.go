// Package errclass recognises errors whose cause is already obvious from the
// error itself: failed authentication, denied access, DNS or network trouble,
// or a TLS/certificate problem.
//
// For such errors the reason is enough, so callers leave out the parameters
// and the flag list. Unrecognised errors keep the full context.
package errclass

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"regexp"
	"strings"
	"syscall"
)

// Kind is the category of an error with a clear cause.
type Kind string

const (
	Unknown Kind = ""
	Auth    Kind = "authentication"
	Access  Kind = "access" // identity accepted, permission missing (HTTP 403)
	Network Kind = "network"
	DNS     Kind = "dns"
	TLS     Kind = "tls"
)

const (
	reasonAuth    = "authentication failed"
	reasonAccess  = "access denied"
	reasonDNS     = "host name could not be resolved"
	reasonRefused = "connection refused"
	reasonTimeout = "timed out"
	reasonNetwork = "network error"
	reasonTLS     = "TLS/certificate problem"
)

// wsaeconnrefused is the Winsock "connection refused" code. On Windows
// syscall.ECONNREFUSED is a Go-invented value that dial errors never match.
const wsaeconnrefused = syscall.Errno(10061)

// inputPrefixes start errors about the command's own input. Their text may
// mention TLS or authentication, but the user needs the parameters to fix them.
var inputPrefixes = []string{"validation failed:", "template failed:"}

// authText matches rejected logins reported only as text: the wording used by
// the protocol clients, OAuth/Entra ID error codes, and HTTP 401.
var authText = regexp.MustCompile(`(?i)\b(?:` +
	`auth(?:entication)?(?: \([^)]*\))? failed` +
	`|login failed` +
	`|authenticationfailed` +
	`|invalid credentials` +
	`|invalid_client|invalid_grant|unauthorized_client` +
	`|aadsts\d+` +
	`|(?:http|status|status code) 401` +
	`)\b`)

var accessText = regexp.MustCompile(`(?i)\b(?:http|status|status code) 403\b`)

type markedError struct {
	kind Kind
	err  error
}

func (e *markedError) Error() string { return e.err.Error() }
func (e *markedError) Unwrap() error { return e.err }

// Mark tags err with a kind the caller knows, for example from a status code.
// The message is unchanged and errors.Is / errors.As still see err.
func Mark(kind Kind, err error) error {
	if err == nil {
		return nil
	}
	return &markedError{kind: kind, err: err}
}

// Classify returns the kind of err and a short reason, or Unknown and "" if
// the cause is not obvious. Typed errors take precedence over message text, so
// a login that failed because the connection timed out is a network error.
func Classify(err error) (Kind, string) {
	if err == nil {
		return Unknown, ""
	}
	text := err.Error()
	for _, p := range inputPrefixes {
		if strings.HasPrefix(text, p) {
			return Unknown, ""
		}
	}

	var marked *markedError
	if errors.As(err, &marked) {
		return marked.kind, reasonFor(marked.kind)
	}

	var (
		dnsErr *net.DNSError
		netErr net.Error
		opErr  *net.OpError
	)
	switch {
	case isTLS(err, text):
		return TLS, reasonTLS
	case errors.As(err, &dnsErr):
		return DNS, reasonDNS
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, wsaeconnrefused):
		return Network, reasonRefused
	case errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, os.ErrDeadlineExceeded),
		errors.As(err, &netErr) && netErr.Timeout():
		return Network, reasonTimeout
	case errors.As(err, &opErr):
		return Network, reasonNetwork
	case accessText.MatchString(text):
		return Access, reasonAccess
	case authText.MatchString(text):
		return Auth, reasonAuth
	}
	return Unknown, ""
}

// Describe returns the text to show for err: its message, preceded by the
// reason when the cause is clear and the message does not already state it.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	_, reason := Classify(err)
	if reason == "" || strings.Contains(strings.ToLower(text), strings.ToLower(reason)) {
		return text
	}
	return reason + ": " + text
}

func reasonFor(kind Kind) string {
	switch kind {
	case Auth:
		return reasonAuth
	case Access:
		return reasonAccess
	case Network:
		return reasonNetwork
	case DNS:
		return reasonDNS
	case TLS:
		return reasonTLS
	}
	return ""
}

// isTLS also looks at the text: a TLS alert from the peer arrives as a
// *net.OpError and would otherwise be reported as a plain network error.
func isTLS(err error, text string) bool {
	var (
		verify    *tls.CertificateVerificationError
		record    tls.RecordHeaderError
		invalid   x509.CertificateInvalidError
		authority x509.UnknownAuthorityError
		hostname  x509.HostnameError
	)
	return errors.As(err, &verify) || errors.As(err, &record) ||
		errors.As(err, &invalid) || errors.As(err, &authority) ||
		errors.As(err, &hostname) ||
		strings.Contains(text, "x509: ") || strings.Contains(text, "tls: ")
}
