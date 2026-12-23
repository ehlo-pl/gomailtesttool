package smtp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/errclass"
	"github.com/ehlo-pl/gomailtesttool/internal/common/ratelimit"
	"github.com/ehlo-pl/gomailtesttool/internal/common/send"
)

const (
	// sessionSetupTimeout limits connecting, TLS and authentication.
	sessionSetupTimeout = time.Minute
	// maxSessionMessages is the number of messages sent over one connection.
	// Many servers limit it; reconnecting early avoids running into the limit.
	maxSessionMessages = 100
	// maxLimiterWait is the part of the time for one message that may be spent
	// waiting for the rate limit.
	maxLimiterWait = 2 * time.Minute
)

// sessionSender implements send.Sender and keeps its connection open between
// messages. Use one per goroutine.
type sessionSender struct {
	config  *Config
	limiter *ratelimit.Limiter
	log     *slog.Logger

	client *SMTPClient
	sent   int // messages offered over client
}

// NewSessionSenders checks config and returns a function that creates senders
// which reuse their connection. All of them share the configured rate limit,
// which counts messages and not the commands that open a session.
// config.Host is required; with UseMX it is the domain.
func NewSessionSenders(config *Config, log *slog.Logger) (func() (send.Sender, error), error) {
	if config != nil && config.Host == "" {
		return nil, errors.New("smtp: host is required")
	}
	checked, err := OpenSender(config, log)
	if err != nil {
		return nil, err
	}
	raw := checked.(*rawSender)
	limiter := ratelimit.New(raw.config.RateLimit)
	raw.config.RateLimit = 0 // the clients do not wait themselves; raw has its own copy
	return func() (send.Sender, error) {
		return &sessionSender{config: raw.config, limiter: limiter, log: raw.log}, nil
	}, nil
}

// connect makes sure there is a session ready for MAIL FROM.
func (s *sessionSender) connect(ctx context.Context) error {
	if s.client != nil && s.sent < maxSessionMessages {
		stop := s.client.abortOnDone(ctx)
		err := s.client.smtpClient.Reset()
		stop()
		if err == nil {
			return nil
		}
		s.log.Debug("smtp session is gone, reconnecting", "error", err)
	}
	_ = s.Close()

	setupCtx, cancel := context.WithTimeout(ctx, sessionSetupTimeout)
	defer cancel()
	client, err := dial(setupCtx, s.config, s.config.Host, nil, s.log)
	if err != nil {
		return err
	}
	s.client, s.sent = client, 0
	return nil
}

// Send submits m.Raw over the open session, or opens one.
func (s *sessionSender) Send(ctx context.Context, m send.Message) (send.Result, error) {
	if m.From == "" || len(m.To) == 0 {
		return send.Result{}, errEnvelope
	}
	// Before the session is opened, so that waiting neither uses up the time for
	// the login nor lets an open session time out.
	limiterCtx, cancel := context.WithTimeout(ctx, maxLimiterWait)
	err := s.limiter.Wait(limiterCtx)
	cancel()
	if err != nil {
		return send.Result{}, fmt.Errorf("rate limit wait failed: %w", err)
	}
	if err := s.connect(ctx); err != nil {
		return send.Result{}, err
	}
	s.client.ctx = ctx
	stop := s.client.abortOnDone(ctx)
	defer stop()

	res := sessionResult(s.client)
	s.sent++
	resp, err := s.client.SendMail(m.From, m.To, m.Raw)
	if err != nil {
		err = contextError(ctx, err)
		// After a refusal the session is still usable. 421 announces that the
		// server closes it, and any other error leaves it in an unknown state.
		var reply *textproto.Error
		if !errors.As(err, &reply) || reply.Code == 421 {
			_ = s.Close()
		}
		return res, err
	}
	res.ServerResponse = resp
	return res, nil
}

// Close ends the session. A later Send opens a new one.
func (s *sessionSender) Close() error {
	if s.client == nil {
		return nil
	}
	err := s.client.Close()
	s.client = nil
	return err
}

// messageError is a failure to build the message.
type messageError struct{ error }

func (e *messageError) Unwrap() error { return e.error }

// ClassifySendError tells what a failed Send means for the message.
func ClassifySendError(err error) send.Verdict {
	var (
		setup   *SetupError
		invalid *messageError
		reply   *textproto.Error
	)
	verdict := func(d send.Disposition) send.Verdict { return send.Verdict{Disposition: d} }
	inSetup := errors.As(err, &setup)
	switch {
	case errors.Is(err, context.Canceled): // stopped by the caller
		return verdict(send.Temporary)
	case errors.As(err, &invalid), errors.Is(err, errEnvelope):
		return verdict(send.Permanent)
	case errors.As(err, &reply) && reply.Code >= 400 && reply.Code < 500:
		if inSetup || overloaded(reply) {
			return verdict(send.Overloaded)
		}
		return verdict(send.Deferred)
	case inSetup && reply != nil: // for example a refused login
		return verdict(send.Refused)
	case inSetup:
		if isNetworkError(err) {
			return verdict(send.Unreachable)
		}
		return verdict(send.Setup)
	case reply != nil && reply.Code >= 500 && reply.Code < 600:
		return verdict(send.Permanent)
	}
	return verdict(send.Temporary)
}

// overloaded reports whether a 4xx reply concerns the server rather than the
// message: 421 (closing), 4.3.x (mail system status) and a plain 452
// (insufficient storage), which some servers also use for too many recipients.
func overloaded(reply *textproto.Error) bool {
	if reply.Code == 421 || strings.HasPrefix(reply.Msg, "4.3.") {
		return true
	}
	return reply.Code == 452 && !strings.HasPrefix(reply.Msg, "4.") && !strings.Contains(strings.ToLower(reply.Msg), "recipient")
}

// isNetworkError reports whether err is about the connection itself, and not
// about its name, its certificate or the login.
func isNetworkError(err error) bool {
	kind, _ := errclass.Classify(err)
	return kind == errclass.Network || kind == errclass.Unknown && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed))
}

// Route names the server and account that config sends through: "host:port",
// after "user@" if there is a user name, with the address of an --address
// override appended, or "mx:domain:port". Queued
// messages are delivered only by a worker with the same route.
func Route(config *Config) string {
	port := config.Port
	if config.SMTPS && !config.PortExplicit && port == 587 {
		port = 465
	}
	route := net.JoinHostPort(strings.ToLower(config.Host), strconv.Itoa(port))
	if config.Username != "" {
		route = strings.ToLower(config.Username) + "@" + route
	}
	if config.UseMX {
		return "mx:" + route
	}
	if config.ConnectAddress != "" {
		route += "@" + strings.ToLower(config.ConnectAddress)
	}
	return route
}
