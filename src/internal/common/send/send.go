// Package send defines a small, protocol-neutral API for submitting a
// ready-made RFC 5322 message. It is the sending twin of package fetch:
// protocol packages (smtp, msgraph) implement Sender; tools such as
// testmailflow consume it.
//
// Implementations must be quiet (no fmt.Print to stdout, no CSV rows);
// progress goes to the *slog.Logger passed at creation.
package send

import "context"

// Message is one message to submit.
type Message struct {
	// From is the envelope sender (SMTP MAIL FROM). Graph ignores it and
	// sends as the configured mailbox.
	From string
	// To holds the envelope recipients (SMTP RCPT TO). Graph derives the
	// recipients from the message headers.
	To []string
	// Raw is the complete RFC 5322 message with CRLF line endings.
	Raw []byte
}

// Result describes an accepted submission.
type Result struct {
	// ServerResponse is the server's final reply (SMTP "250 ..." text), if any.
	ServerResponse string
	// RemoteHost is the server that accepted the message (resolved MX for SMTP).
	RemoteHost string
	// TLSVersion is the negotiated TLS version ("" when the session was not encrypted).
	TLSVersion string
}

// Sender submits messages over one configured endpoint. Implementations must
// be safe for sequential reuse; callers serialize access per Sender.
type Sender interface {
	Send(ctx context.Context, m Message) (Result, error)
	Close() error
}

// Disposition tells a queue what to do with a message whose Send failed.
type Disposition int

const (
	// Temporary: the message may succeed later. It is not known whether the
	// server accepted it, for example because the connection was lost.
	Temporary Disposition = iota
	// Permanent: the server refused the message; sending it again is pointless.
	Permanent
	// Deferred: the server refused this message for now, for example by
	// greylisting. Others may go through.
	Deferred
	// Overloaded: the server refuses messages for now, whatever they are.
	Overloaded
	// Unreachable: no connection. The message was not transferred.
	Unreachable
	// Setup: no usable session because of the login, TLS or the configuration.
	// The message was not transferred.
	Setup
	// Refused: the server refused the login or the access. Trying again soon is
	// useless and can lock the account.
	Refused
)

// ConcernsRoute reports whether the failure would hit any other message to the
// same server and account as well.
func (d Disposition) ConcernsRoute() bool {
	return d == Overloaded || d == Unreachable || d == Setup || d == Refused
}

// WorthQueueing reports whether a message that failed to be sent directly
// should be tried again later: it was certainly not accepted, and the cause
// passes by itself.
func (d Disposition) WorthQueueing() bool {
	return d == Deferred || d == Overloaded || d == Unreachable
}
